//go:build ephemeral

// This file implements the event log of a store in memory with its consumers and its
// timers.
package store

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
)

// ledger is the events of each stream in order of position, the pending timers, and the consumers.
type ledger struct {
	events    map[string][]Event
	position  int64
	timers    map[int64]Timer
	timer     int64
	consumers map[string]*consumer
}

// consumer is the progress of one consumer with its open activations and its quarantine.
type consumer struct {
	position, generation int64
	settled, started     map[int64]struct{}
	quarantine           map[int64]string
}

// DefineLog has no work, because every store in memory has an event log.
func (s *Store) DefineLog() error { return nil }

// after returns the events of a stream after a position.
func (l *ledger) after(stream string, position int64) []Event {
	events := l.events[stream]
	i, _ := slices.BinarySearchFunc(events, position+1, func(e Event, p int64) int { return cmp.Compare(e.Position, p) })
	return events[i:]
}

// at returns the retained event of a position.
func (l *ledger) at(position int64) (Event, bool) {
	for stream := range l.events {
		if rest := l.after(stream, position-1); len(rest) > 0 && rest[0].Position == position {
			return rest[0], true
		}
	}
	return Event{}, false
}

// keeps reports whether a hold keeps an event.
func keeps(holds []Hold, e Event) bool {
	return slices.ContainsFunc(holds, func(h Hold) bool {
		return e.Position > h.After && e.Position <= h.UpTo && (h.Event == "" || h.Event == e.Event)
	})
}

// Accept adds an event to the event log inside the transaction and returns its position.
func (t *Tx) Accept(e Event) (int64, error) {
	l := &t.s.log
	if !e.Keyed {
		e.Key = ""
	}
	l.position++
	e.Position = l.position
	l.events[e.Stream] = append(l.events[e.Stream], e)
	t.undo = append(t.undo, func() {
		l.events[e.Stream] = l.events[e.Stream][:len(l.events[e.Stream])-1]
		l.position--
	})
	return e.Position, nil
}

// set stores a pending timer, or removes it, inside the transaction.
func (t *Tx) set(id int64, timer Timer, pending bool) {
	timers := t.s.log.timers
	old, held := timers[id]
	if pending {
		timers[id] = timer
	} else {
		delete(timers, id)
	}
	t.undo = append(t.undo, func() {
		if held {
			timers[id] = old
		} else {
			delete(timers, id)
		}
	})
}

// Schedule stores a pending timer inside the transaction.
func (t *Tx) Schedule(timer Timer) error {
	if !timer.Keyed {
		timer.Key = ""
	}
	t.s.log.timer++
	timer.ID = t.s.log.timer
	t.set(timer.ID, timer, true)
	return nil
}

// Withdraw removes every pending timer of an event of a stream with an ordering key.
func (t *Tx) Withdraw(stream, event, key string) error {
	for id, timer := range t.s.log.timers {
		if timer.Stream == stream && timer.Event == event && timer.Keyed && timer.Key == key {
			t.set(id, timer, false)
		}
	}
	return nil
}

// Fire removes a pending timer inside the transaction and reports whether it was pending.
func (t *Tx) Fire(id int64) (bool, error) {
	timer, pending := t.s.log.timers[id]
	if pending {
		t.set(id, timer, false)
	}
	return pending, nil
}

// Recur sets the next due time of a pending recurring timer inside the transaction and reports whether it was pending.
func (t *Tx) Recur(id, due int64) (bool, error) {
	timer, pending := t.s.log.timers[id]
	if pending {
		timer.Due = due
		t.set(id, timer, true)
	}
	return pending, nil
}

// Due returns up to limit pending timers that are due at a time.
func (s *Store) Due(ctx context.Context, now int64, limit int) ([]Timer, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var out []Timer
	for _, timer := range s.log.timers {
		if timer.Due <= now {
			out = append(out, timer)
		}
	}
	slices.SortFunc(out, func(a, b Timer) int { return cmp.Or(cmp.Compare(a.Due, b.Due), cmp.Compare(a.ID, b.ID)) })
	return out[:min(limit, len(out))], nil
}

// End returns the position of the last accepted event that the log retains, or 0 for an empty log.
func (s *Store) End(ctx context.Context) (int64, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	var end int64
	for _, events := range s.log.events {
		if len(events) > 0 {
			end = max(end, events[len(events)-1].Position)
		}
	}
	return end, nil
}

// Events returns up to limit events of a stream after a position in order of position.
func (s *Store) Events(ctx context.Context, after int64, stream, event string, limit int) ([]Event, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	var out []Event
	for _, e := range s.log.after(stream, after) {
		if len(out) == limit {
			break
		}
		if event == "" || e.Event == event {
			out = append(out, e)
		}
	}
	return out, nil
}

// Behind returns the count of the retained events of a stream after a position that a consumer has not settled.
func (s *Store) Behind(ctx context.Context, name string, after int64, stream, event string) (int64, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return 0, err
	}
	defer release()
	var settled map[int64]struct{}
	if c := s.log.consumers[name]; c != nil {
		settled = c.settled
	}
	var n int64
	for _, e := range s.log.after(stream, after) {
		if _, done := settled[e.Position]; !done && (event == "" || e.Event == event) {
			n++
		}
	}
	return n, nil
}

// Trim removes the events of a stream before its last keep events that no hold keeps, and returns the cut position.
func (s *Store) Trim(ctx context.Context, stream string, keep int, holds []Hold, before func(tx *Tx, cut int64) error) (int64, error) {
	var cut int64
	err := s.Commit(ctx, func(tx *Tx) error {
		events := s.log.events[stream]
		if len(events) <= keep {
			return nil
		}
		cut = events[len(events)-1-keep].Position
		if before != nil {
			if err := before(tx, cut); err != nil {
				return err
			}
		}
		rest := make([]Event, 0, keep)
		for _, e := range events {
			if e.Position > cut || keeps(holds, e) {
				rest = append(rest, e)
			}
		}
		s.log.events[stream] = rest
		tx.undo = append(tx.undo, func() { s.log.events[stream] = events })
		return nil
	})
	return cut, err
}

// Unread returns the count of the events of a stream after one position and up to another that no hold keeps.
func (t *Tx) Unread(after, upTo int64, stream, event string, holds []Hold) (int64, error) {
	var n int64
	for _, e := range t.s.log.after(stream, after) {
		if e.Position > upTo {
			break
		}
		if (event == "" || e.Event == event) && !keeps(holds, e) {
			n++
		}
	}
	return n, nil
}

// Position returns the stored progress of a consumer and reports whether the consumer has one.
func (s *Store) Position(ctx context.Context, name string) (Progress, bool, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return Progress{}, false, err
	}
	defer release()
	c := s.log.consumers[name]
	if c == nil {
		return Progress{}, false, nil
	}
	p := Progress{Position: c.position, Generation: c.generation}
	for _, position := range slices.Sorted(maps.Keys(c.settled)) {
		if position > c.position {
			p.Settled = append(p.Settled, position)
		}
	}
	return p, true, nil
}

// changing executes change on a consumer under the write lock, where an absent consumer is nil.
func (s *Store) changing(ctx context.Context, name string, change func(c *consumer) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Commit(context.WithoutCancel(ctx), func(*Tx) error { return change(s.log.consumers[name]) })
}

// Begin stores the first position of a consumer that has none.
func (s *Store) Begin(ctx context.Context, name string, position int64) error {
	return s.changing(ctx, name, func(c *consumer) error {
		if c == nil {
			s.log.consumers[name] = &consumer{position: position, settled: map[int64]struct{}{}, started: map[int64]struct{}{}, quarantine: map[int64]string{}}
		}
		return nil
	})
}

// Start stores that a consumer begins the activation of an event, unless the consumer has left the generation.
func (s *Store) Start(ctx context.Context, name string, generation, position int64) (current bool, err error) {
	err = s.changing(ctx, name, func(c *consumer) error {
		if current = c != nil && c.generation == generation; current {
			c.started[position] = struct{}{}
		}
		return nil
	})
	return current, err
}

// Interrupted returns the events whose activation a consumer began and did not settle, in order of position.
func (s *Store) Interrupted(ctx context.Context, name string) ([]Event, error) {
	release, err := s.reading(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	c := s.log.consumers[name]
	if c == nil {
		return nil, nil
	}
	var out []Event
	for _, position := range slices.Sorted(maps.Keys(c.started)) {
		e, retained := s.log.at(position)
		if !retained {
			e.Position = position
		}
		e.Keyed = false
		out = append(out, e)
	}
	return out, nil
}

// Settle stores the settlement of one activation in one transaction and reports a dropped event.
func (s *Store) Settle(ctx context.Context, m Settlement) (dropped bool, err error) {
	err = s.changing(ctx, m.Consumer, func(c *consumer) error {
		if c == nil || c.generation != m.Generation {
			return nil
		}
		position := m.Event.Position
		delete(c.started, position)
		if m.Failure != "" {
			others := len(c.quarantine)
			if _, held := c.quarantine[position]; held {
				others--
			}
			if dropped = others >= m.Capacity; !dropped {
				c.quarantine[position] = m.Failure
			}
		}
		if position > m.Low {
			c.settled[position] = struct{}{}
		}
		c.position = max(c.position, m.Low)
		maps.DeleteFunc(c.settled, func(p int64, _ struct{}) bool { return p <= c.position })
		return nil
	})
	return dropped, err
}

// Rewind sets the position of a consumer before the first retained event and returns its new generation.
func (s *Store) Rewind(ctx context.Context, name string) (int64, error) {
	var generation int64
	err := s.changing(ctx, name, func(c *consumer) error {
		if c == nil {
			return fmt.Errorf("store: the consumer %s has no stored progress", name)
		}
		clear(c.settled)
		clear(c.started)
		c.position = 0
		c.generation++
		generation = c.generation
		return nil
	})
	return generation, err
}

// Quarantined returns the positions of the events in the quarantine of a consumer with the failure of each.
func (s *Store) Quarantined(ctx context.Context, name string) (positions []int64, failures []string, err error) {
	release, err := s.reading(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	if c := s.log.consumers[name]; c != nil {
		positions = slices.Sorted(maps.Keys(c.quarantine))
		for _, position := range positions {
			failures = append(failures, c.quarantine[position])
		}
	}
	return positions, failures, nil
}
