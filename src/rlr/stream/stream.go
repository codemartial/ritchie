// Package stream implements the event log of a program and the consumers of its
// streams: publication into the store, one pump and one dispatcher per consumer, and
// the settlement of each activation with a stored position.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/mesh"
	"ritchie.dev/rlr/store"
)

const (
	AttemptsEnv   = "RITCHIE_ACTIVATION_ATTEMPTS"
	DeadlineEnv   = "RITCHIE_ACTIVATION_DEADLINE_MS"
	WorkersEnv    = "RITCHIE_ACTIVATION_WORKERS"
	WindowEnv     = "RITCHIE_ACTIVATION_WINDOW"
	QuarantineEnv = "RITCHIE_QUARANTINE_CAPACITY"
	RetentionEnv  = "RITCHIE_STREAM_RETENTION"
)

// Log is the event log of an open store with the consumers of the process and the limits of activation, which a caller changes before it starts a consumer, where consumed holds the streams that a reactor of the program consumes, end is the position of the last accepted event that a commit has reported, dirty holds the streams that received an event since the last removal by retention, every change of end, of dirty, or of a consumer's progress is broadcast on cond, and reading is held shared by a consumer that reads events and exclusively by a removal, so that a removal counts the events that a consumer has not read.
type Log struct {
	Pause      time.Duration
	Deadline   time.Duration
	Attempts   int
	Workers    int
	Window     int
	Quarantine int
	Retention  int

	st        *store.Store
	reading   sync.RWMutex
	mu        sync.Mutex
	cond      *sync.Cond
	end       int64
	consumers []*consumer
	dirty     map[string]bool
	trimming  bool
	consumed  map[string]bool
	firing    sync.Mutex
	settling  atomic.Bool
}

// Consumed reports whether a reactor of the program consumes a stream, which Bind records before the program starts.
func (l *Log) Consumed(stream string) bool { return l.consumed[stream] }

// configure sets the limits of the log from the environment, which are the count of attempts of one activation, the deadline of one attempt in milliseconds, the count of activations of one consumer that execute at the same time, the count of events that one consumer holds in memory, the count of events that the quarantine of one consumer holds, and the count of events that a stream retains, where 0 retains every event, and returns an error for a value that is not a whole number in its range.
func (l *Log) configure() error {
	deadline := int(l.Deadline / time.Millisecond)
	for _, v := range []struct {
		name  string
		least int
		into  *int
	}{{AttemptsEnv, 1, &l.Attempts}, {DeadlineEnv, 1, &deadline}, {WorkersEnv, 1, &l.Workers}, {WindowEnv, 1, &l.Window}, {QuarantineEnv, 0, &l.Quarantine}, {RetentionEnv, 0, &l.Retention}} {
		text := os.Getenv(v.name)
		if text == "" {
			continue
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < v.least {
			return errors.New(v.name + " is " + strconv.Quote(text) + ", and it takes a whole number that is " + strconv.Itoa(v.least) + " or more")
		}
		*v.into = n
	}
	l.Deadline = time.Duration(deadline) * time.Millisecond
	return nil
}

// Key returns the ordering key of an event from the member of its payload that a field holds, as the text of a string member and as the JSON text of any other, and returns no key for an empty field.
func Key(payload []byte, field string) (string, error) {
	if field == "" {
		return "", nil
	}
	var members map[string]json.RawMessage
	if err := json.Unmarshal(payload, &members); err != nil {
		return "", err
	}
	raw, found := members[field]
	if !found {
		return "", errors.New("the payload has no member " + field + " for the ordering key")
	}
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text, nil
	}
	return string(raw), nil
}

const (
	waiting = iota
	running
	pausing
	settled
)

// entry is one event in the window of a consumer with the state of its activation and the count of its attempts.
type entry struct {
	e        store.Event
	state    int
	attempts int
}

// consumer is the progress of one consumer under the mutex of its log, where cursor is the position up to which it has read the log, window holds in order of position the events that it has read and whose predecessors are not all settled, skip holds the positions above the stored position that an earlier run settled, unsettled counts the events of the window whose activation is not settled, busy holds the ordering keys that have an activation in progress or between two attempts, running counts the activations in progress, draining counts the activations in progress that a rewind left behind, and gaps counts the events that retention removed before the consumer read them.
type consumer struct {
	name, stream, event string
	activate            Activation
	generation          int64
	cursor              int64
	window              []*entry
	skip                map[int64]bool
	busy                map[string]bool
	unsettled           int
	running, draining   int
	gaps                int64
}

// low returns the position up to which every event of the consumer is settled.
func (c *consumer) low() int64 {
	if len(c.window) > 0 {
		return c.window[0].e.Position - 1
	}
	return c.cursor
}

// advance removes the settled events at the start of the window.
func (c *consumer) advance() {
	n := 0
	for n < len(c.window) && c.window[n].state == settled {
		n++
	}
	c.window = c.window[n:]
}

// Open creates the tables of the event log in a store that has none and returns the log at the position of the last accepted event, with the default limits of activation.
func Open(st *store.Store) (*Log, error) {
	if err := st.DefineLog(); err != nil {
		return nil, err
	}
	end, err := st.End(context.Background())
	if err != nil {
		return nil, err
	}
	l := &Log{Pause: 50 * time.Millisecond, Deadline: 30 * time.Second, Attempts: 5, Workers: 8, Window: 256, Quarantine: 100, st: st, end: end, dirty: map[string]bool{}, consumed: map[string]bool{}}
	l.cond = sync.NewCond(&l.mu)
	go l.retain()
	go l.dispatch()
	return l, nil
}

// Append adds an event to the log inside a write transaction, unless the log holds an event with its identity, and returns its position, which the caller reports with Accepted after the transaction has committed, where a delayed or recurring event becomes a pending timer, whose due time is the latest one when the delay is beyond the range of the clock, and a cancellation withdraws pending timers, both with the position zero.
func (l *Log) Append(tx *store.Tx, e store.Publication) (int64, error) {
	identity := e.Identity
	if identity == "" {
		identity = rlr.NewUUId().String()
	}
	switch {
	case e.Cancel:
		return 0, tx.Withdraw(e.Stream, e.Event, e.Key)
	case e.After > 0 || e.Every > 0:
		due := clock() + max(e.After, e.Every)
		if due < 0 {
			due = math.MaxInt64
		}
		return 0, tx.Schedule(store.Timer{Due: due, Stream: e.Stream, Event: e.Event, Key: e.Key, Identity: identity, Payload: string(e.Payload), Period: e.Every})
	}
	return tx.Accept(store.Event{Stream: e.Stream, Event: e.Event, Key: e.Key, Identity: identity, Payload: string(e.Payload), Accepted: time.Now().UnixNano()})
}

// Accepted reports that the transaction which appended events to the streams up to a position has committed, after which the consumers read the events up to that position and retention removes the events beyond the limit of those streams.
func (l *Log) Accepted(position int64, streams ...string) {
	l.mu.Lock()
	if position > l.end {
		l.end = position
	}
	if l.Retention > 0 {
		for _, s := range streams {
			l.dirty[s] = true
		}
	}
	l.cond.Broadcast()
	l.mu.Unlock()
}

// Publish accepts one event in its own transaction and returns when the event is durable.
func (l *Log) Publish(ctx context.Context, e store.Publication) error {
	var position int64
	err := l.st.Commit(ctx, func(tx *store.Tx) (err error) {
		position, err = l.Append(tx, e)
		return err
	})
	if err == nil && position > 0 {
		l.Accepted(position, e.Stream)
	}
	return err
}

// clock returns the reading of the clock of the runtime in nanoseconds of the Unix epoch.
func clock() int64 { return rlr.Instant() }

const Tick = 25 * time.Millisecond

// dispatch fires the due timers of the store after each pause of one Tick until the store is closed, and fires none while Settle runs, so that a recurring timer with a period below the time of its activation does not keep a run from ending.
func (l *Log) dispatch() {
	for {
		time.Sleep(Tick)
		if l.settling.Load() {
			continue
		}
		if _, err := l.fire(clock()); err != nil {
			if strings.Contains(err.Error(), "closed") {
				return
			}
			report("cannot fire the due timers: " + err.Error())
		}
	}
}

// fire accepts the event of every timer that is due at a time, each in one transaction that marks the timer as fired or sets the next due time of a recurring timer, so that a timer which a cancellation withdrew first accepts nothing, and returns the count of the timers it fired.
func (l *Log) fire(now int64) (int, error) {
	l.firing.Lock()
	defer l.firing.Unlock()
	fired := 0
	for {
		due, err := l.st.Due(context.Background(), now, 64)
		if err != nil || len(due) == 0 {
			return fired, err
		}
		for _, t := range due {
			var position int64
			err := l.st.Commit(context.Background(), func(tx *store.Tx) error {
				position = 0
				identity := t.Identity
				var pending bool
				var err error
				if t.Period > 0 {
					identity += "@" + strconv.FormatInt(t.Due, 10)
					pending, err = tx.Recur(t.ID, next(t, now))
				} else {
					pending, err = tx.Fire(t.ID)
				}
				if err != nil || !pending {
					return err
				}
				position, err = tx.Accept(store.Event{Stream: t.Stream, Event: t.Event, Key: t.Key, Identity: identity, Payload: t.Payload, Accepted: time.Now().UnixNano()})
				return err
			})
			if err != nil {
				return fired, err
			}
			if position > 0 {
				fired++
				l.Accepted(position, t.Stream)
			}
		}
	}
}

// next returns the first due time of a recurring timer after a time, which is a whole count of periods after its present due time, so that the periods that ended while no dispatcher ran produce one event together, and which is the latest time when the sum is beyond the range of the clock.
func next(t store.Timer, now int64) int64 {
	missed := (now - t.Due) / t.Period
	if due := t.Due + (missed+1)*t.Period; due > t.Due {
		return due
	}
	return math.MaxInt64
}

// retain removes, after each acceptance, the events of the streams that received one beyond the retention limit.
func (l *Log) retain() {
	for {
		l.mu.Lock()
		for len(l.dirty) == 0 {
			l.cond.Wait()
		}
		streams := slices.Sorted(maps.Keys(l.dirty))
		clear(l.dirty)
		keep := l.Retention
		l.trimming = true
		l.mu.Unlock()
		for _, s := range streams {
			if err := l.trim(s, keep); err != nil {
				report("cannot remove the events of " + s + " beyond its retention: " + err.Error())
			}
		}
		l.mu.Lock()
		l.trimming = false
		l.cond.Broadcast()
		l.mu.Unlock()
	}
}

// trim removes the events of a stream before its last keep events and reports a retention gap for each consumer that had not read one of them.
func (l *Log) trim(stream string, keep int) error {
	if keep <= 0 {
		return nil
	}
	l.reading.Lock()
	defer l.reading.Unlock()
	type behind struct {
		c      *consumer
		cursor int64
		lost   int64
	}
	var readers []*behind
	l.mu.Lock()
	for _, c := range l.consumers {
		if c.stream == stream {
			readers = append(readers, &behind{c: c, cursor: c.cursor})
		}
	}
	l.mu.Unlock()
	_, err := l.st.Trim(context.Background(), stream, keep, func(tx *store.Tx, cut int64) (err error) {
		for _, r := range readers {
			if r.lost, err = tx.Unread(r.cursor, cut, stream, r.c.event); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range readers {
		if r.lost > 0 {
			r.c.gaps += r.lost
			report("retention gap: retention removed " + positionText(r.lost) + " of the events of " + stream + " before the consumer " + r.c.name + " read them")
		}
	}
	return nil
}

// Activation executes a consumer on one event and returns the name of the error of the outcome, which is empty when the consumer completed, and whether the outcome is a technical failure, which the log attempts again.
type Activation func(e store.Event) (failure string, technical bool)

// Consume starts a consumer under a name that is stable across runs: a consumer without a stored position starts after the last accepted event, and a consumer with one resumes after it without the events that it settled above it, where events with one ordering key are activated one at a time and in acceptance order, and events with different keys or without a key are activated at the same time, up to the limit of workers.
func (l *Log) Consume(name, stream, event string, activate Activation) error {
	ctx := context.Background()
	progress, found, err := l.st.Position(ctx, name)
	if err != nil {
		return err
	}
	l.mu.Lock()
	if !found {
		progress.Position = l.end
	}
	l.mu.Unlock()
	if !found {
		if err := l.st.Begin(ctx, name, progress.Position); err != nil {
			return err
		}
	}
	c := &consumer{name: name, stream: stream, event: event, activate: activate, generation: progress.Generation, cursor: progress.Position, skip: map[int64]bool{}, busy: map[string]bool{}}
	for _, p := range progress.Settled {
		c.skip[p] = true
	}
	l.mu.Lock()
	l.consumers = append(l.consumers, c)
	l.mu.Unlock()
	go l.pump(c)
	return nil
}

// pump reads into the window of a consumer the events of its stream between its cursor and the end of the log while the window holds fewer unsettled events than its limit, so that an event between two attempts does not stop the reading of the events of other keys, and waits for an acceptance or a settlement otherwise.
func (l *Log) pump(c *consumer) {
	ctx := context.Background()
	for {
		l.mu.Lock()
		for c.cursor >= l.end || c.unsettled >= l.Window {
			l.cond.Wait()
		}
		end, cursor, generation, room := l.end, c.cursor, c.generation, l.Window-c.unsettled
		l.mu.Unlock()
		l.reading.RLock()
		events, err := l.st.Events(ctx, cursor, c.stream, c.event, room)
		if err != nil {
			l.reading.RUnlock()
			report("cannot read the events of " + c.stream + ": " + err.Error())
			time.Sleep(l.Pause)
			continue
		}
		l.mu.Lock()
		if c.generation == generation {
			for _, e := range events {
				c.cursor = e.Position
				if c.skip[e.Position] {
					delete(c.skip, e.Position)
					continue
				}
				c.window = append(c.window, &entry{e: e})
				c.unsettled++
			}
			if len(events) < room {
				c.cursor = max(c.cursor, end)
			}
			l.schedule(c)
			l.cond.Broadcast()
		}
		l.mu.Unlock()
		l.reading.RUnlock()
	}
}

// schedule starts, under the mutex, the activation of each waiting event of the window whose ordering key has no activation in progress, in order of position and up to the limit of workers, and starts none while activations that a rewind left behind are in progress.
func (l *Log) schedule(c *consumer) {
	if c.draining > 0 {
		return
	}
	for _, ent := range c.window {
		if c.running >= l.Workers {
			return
		}
		if ent.state != waiting || ent.e.Key != "" && c.busy[ent.e.Key] {
			continue
		}
		if ent.e.Key != "" {
			c.busy[ent.e.Key] = true
		}
		ent.state = running
		c.running++
		go l.run(c, ent, c.generation)
	}
}

// run executes one attempt of an activation, where a technical failure below the limit of attempts leaves the event and its ordering key held for a pause that doubles with each attempt, after which the event waits again, and every other outcome settles the activation, for which the settlement is stored with the position of the consumer, an event whose activation ended in an error, or was abandoned at the limit, goes to the quarantine of the consumer, and the ordering key is released after the settlement is stored.
func (l *Log) run(c *consumer, ent *entry, generation int64) {
	ent.e.Generation = generation
	failure, technical := l.attempt(c, ent.e)
	key := ent.e.Key
	l.mu.Lock()
	if c.generation != generation {
		c.draining--
		l.schedule(c)
		l.cond.Broadcast()
		l.mu.Unlock()
		return
	}
	ent.attempts++
	if technical && ent.attempts < l.Attempts {
		ent.state = pausing
		c.running--
		pause := l.Pause << (ent.attempts - 1)
		l.schedule(c)
		l.mu.Unlock()
		time.AfterFunc(pause, func() {
			l.mu.Lock()
			defer l.mu.Unlock()
			if c.generation != generation {
				return
			}
			ent.state = waiting
			if key != "" {
				delete(c.busy, key)
			}
			l.schedule(c)
		})
		return
	}
	ent.state = settled
	c.unsettled--
	c.advance()
	m := store.Settlement{Consumer: c.name, Generation: generation, Event: ent.e, Low: c.low(), Failure: failure, Capacity: l.Quarantine}
	attempts := ent.attempts
	l.mu.Unlock()
	outcome := ""
	if technical {
		outcome = "the consumer " + c.name + " abandons the event at position " + positionText(ent.e.Position) + " of " + c.stream + " after " + positionText(int64(attempts)) + " attempts: " + failure
		m.Failure = "abandoned: " + failure
	} else if failure != "" {
		outcome = "the consumer " + c.name + " rejected the event at position " + positionText(ent.e.Position) + " of " + c.stream + " with " + failure
	}
	for pause := l.Pause; ; pause *= 2 {
		m.At = time.Now().UnixNano()
		dropped, err := l.st.Settle(context.Background(), m)
		if err == nil {
			switch {
			case outcome != "" && dropped:
				report(outcome + ", and its quarantine is full, so the event is not kept")
			case outcome != "":
				report(outcome + ", and the event is in its quarantine")
			}
			break
		}
		report("cannot store the position of the consumer " + c.name + ": " + err.Error())
		time.Sleep(pause)
	}
	l.mu.Lock()
	if c.generation != generation {
		c.draining--
	} else {
		c.running--
		if key != "" {
			delete(c.busy, key)
		}
	}
	l.schedule(c)
	l.cond.Broadcast()
	l.mu.Unlock()
}

// attempt executes one attempt of an activation and converts a host fault outside the invocation of the reactor into a technical failure, so that the fault does not end the process.
func (l *Log) attempt(c *consumer, e store.Event) (failure string, technical bool) {
	defer func() {
		if !mesh.Contains() {
			return
		}
		if fault := recover(); fault != nil {
			mesh.Defect(os.Stderr, fault)
			failure, technical = "internal defect", true
		}
	}()
	return c.activate(e)
}

// find returns the consumer of a name, under the mutex.
func (l *Log) find(name string) *consumer {
	for _, c := range l.consumers {
		if c.name == name {
			return c
		}
	}
	return nil
}

// Rewind sets a consumer before the first event that its stream retains, so that each retained event starts a new activation, where the activations in progress end without a settlement, and the consumer starts no activation before they have ended.
func (l *Log) Rewind(ctx context.Context, name string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := l.find(name)
	if c == nil {
		return errors.New("the process has no consumer " + name)
	}
	generation, err := l.st.Rewind(ctx, name)
	if err != nil {
		return err
	}
	c.generation = generation
	c.draining += c.running
	c.running, c.unsettled, c.cursor, c.window = 0, 0, 0, nil
	clear(c.busy)
	clear(c.skip)
	l.cond.Broadcast()
	return nil
}

// Lag returns the count of the retained events of the stream of a consumer whose activation is not settled.
func (l *Log) Lag(ctx context.Context, name string) (int64, error) {
	l.mu.Lock()
	c := l.find(name)
	if c == nil {
		l.mu.Unlock()
		return 0, errors.New("the process has no consumer " + name)
	}
	low := c.low()
	l.mu.Unlock()
	return l.st.Behind(ctx, name, low, c.stream, c.event)
}

// Gaps returns the count of the events that retention removed before a consumer read them.
func (l *Log) Gaps(name string) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	if c := l.find(name); c != nil {
		return c.gaps
	}
	return 0
}

// Settle returns when every timer that is due at the time of the call has fired, where a recurring timer fires once, every consumer has read the log to its end and has settled every event it read, and retention has removed the events beyond its limit.
func (l *Log) Settle() {
	l.settling.Store(true)
	defer l.settling.Store(false)
	now := clock()
	for {
		fired, err := l.fire(now)
		if err != nil {
			report("cannot fire the due timers: " + err.Error())
		}
		l.mu.Lock()
		for !l.idle() {
			l.cond.Wait()
		}
		l.mu.Unlock()
		if fired == 0 {
			return
		}
	}
}

// Stop ends the firing of timers and returns when no timer is being fired, after which the caller may close the store of the log without a failure of the dispatcher.
func (l *Log) Stop() {
	l.settling.Store(true)
	l.firing.Lock()
	defer l.firing.Unlock()
}

// idle reports, under the mutex, whether no consumer has an event to read or an activation that is not settled, and no removal by retention is due.
func (l *Log) idle() bool {
	if len(l.dirty) > 0 || l.trimming {
		return false
	}
	for _, c := range l.consumers {
		if c.cursor < l.end || len(c.window) > 0 || c.running > 0 || c.draining > 0 {
			return false
		}
	}
	return true
}

func positionText(n int64) string { return strconv.FormatInt(n, 10) }

// report writes a fault of the event log on the diagnostic output.
func report(message string) {
	os.Stderr.WriteString("ritchie runtime: " + message + "\n")
}

// Bind opens the event log of a store and arranges that the application settles the log before it ends.
func Bind(st *store.Store, app *rlr.Application) (*Log, error) {
	l, err := Open(st)
	if err != nil {
		return nil, err
	}
	if err := l.configure(); err != nil {
		return nil, err
	}
	app.Settle = l.Settle
	return l, nil
}

// delay returns the nanoseconds of the Duration argument of a delayed or recurring publication, where a span beyond the range of the count is the longest one.
func delay(arg any) int64 {
	d, ok := arg.(rlr.Duration)
	switch {
	case !ok:
		return 0
	case !d.Coarse():
		return d.Payload()
	case d.Payload() > math.MaxInt64/int64(time.Millisecond):
		return math.MaxInt64 / 2
	case d.Payload() < 0:
		return 0
	}
	return d.Payload() * int64(time.Millisecond)
}

// unavailable reports a fault of the event log on the diagnostic output and returns Unavailable!.
func unavailable(err error) error {
	report("the event log failed: " + err.Error())
	return rlr.NewError(rlr.Unavailable.TypeID(), nil)
}
