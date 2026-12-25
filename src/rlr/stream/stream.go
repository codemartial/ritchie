// Package stream implements the event log of a program and the consumers of its
// streams: publication into the store, one pump and one dispatcher per consumer, and
// the one activation of each event with its stored start and settlement.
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
	DeadlineEnv   = "RITCHIE_ACTIVATION_DEADLINE_MS"
	WorkersEnv    = "RITCHIE_ACTIVATION_WORKERS"
	WindowEnv     = "RITCHIE_ACTIVATION_WINDOW"
	QuarantineEnv = "RITCHIE_QUARANTINE_CAPACITY"
	RetentionEnv  = "RITCHIE_STREAM_RETENTION"
)

const (
	DefaultDeadline   = 30 * time.Second
	DefaultWorkers    = 8
	DefaultWindow     = 256
	DefaultQuarantine = 100
)

// Log is the event log of an open store with the consumers of the process and the limits of activation.
type Log struct {
	Pause      time.Duration
	Deadline   time.Duration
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
	cut       map[string]int64
	trimming  bool
	consumed  map[string]bool
	firing    sync.Mutex
	settling  atomic.Bool
	unsure    atomic.Bool
}

// Consumed reports whether a consumer of the program consumes a stream, which Bind records before the program starts.
func (l *Log) Consumed(stream string) bool { return l.consumed[stream] }

// configure sets the limits of the log from the environment.
func (l *Log) configure() error {
	deadline := int(l.Deadline / time.Millisecond)
	for _, v := range []struct {
		name  string
		least int
		into  *int
	}{{DeadlineEnv, 1, &deadline}, {WorkersEnv, 1, &l.Workers}, {WindowEnv, 1, &l.Window}, {QuarantineEnv, 0, &l.Quarantine}, {RetentionEnv, 0, &l.Retention}} {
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

// Key returns the ordering key of an event from the member of its payload that a field holds.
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
	settled
)

// entry is one event in the window of a consumer with the state of its activation.
type entry struct {
	e     store.Event
	state int
}

// consumer is the progress of one consumer under the mutex of its log.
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

// Open creates the tables of the event log in a store that has none and returns the log.
func Open(st *store.Store) (*Log, error) {
	if err := st.DefineLog(); err != nil {
		return nil, err
	}
	end, err := st.End(context.Background())
	if err != nil {
		return nil, err
	}
	l := &Log{Pause: 50 * time.Millisecond, Deadline: DefaultDeadline, Workers: DefaultWorkers, Window: DefaultWindow, Quarantine: DefaultQuarantine, st: st, end: end, dirty: map[string]bool{}, cut: map[string]int64{}, consumed: map[string]bool{}}
	l.cond = sync.NewCond(&l.mu)
	go l.retain()
	return l, nil
}

// Append adds an event to the log inside a write transaction.
func (l *Log) Append(tx *store.Tx, e store.Publication) (int64, error) {
	switch {
	case e.Cancel:
		return 0, tx.Withdraw(e.Stream, e.Event, e.Key)
	case e.After > 0 || e.Every > 0:
		due := clock() + max(e.After, e.Every)
		if due < 0 {
			due = math.MaxInt64
		}
		return 0, tx.Schedule(store.Timer{Due: due, Stream: e.Stream, Event: e.Event, Key: e.Key, Keyed: e.Keyed, Payload: string(e.Payload), Period: e.Every})
	}
	return tx.Accept(store.Event{Stream: e.Stream, Event: e.Event, Key: e.Key, Keyed: e.Keyed, Payload: string(e.Payload), Accepted: time.Now().UnixNano()})
}

// Accepted reports that the transaction which appended events to the streams up to a position has committed.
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

// Unknown reports a transaction with an unknown outcome, after which the log reads its end from the store.
func (l *Log) Unknown() { l.unsure.Store(true) }

// learn reads the end of the log from the store after an unknown outcome, because a refused position is assigned again.
func (l *Log) learn() {
	if !l.unsure.Swap(false) {
		return
	}
	end, err := l.st.End(context.Background())
	if err != nil {
		l.unsure.Store(true)
		return
	}
	l.Accepted(end)
}

// Publish accepts one event in its own transaction and returns when the event is durable.
func (l *Log) Publish(ctx context.Context, e store.Publication) error {
	var position int64
	err := l.st.Commit(ctx, func(tx *store.Tx) (err error) {
		position, err = l.Append(tx, e)
		return err
	})
	switch {
	case errors.Is(err, store.ErrUnknown):
		l.Unknown()
	case err == nil && position > 0:
		l.Accepted(position, e.Stream)
	}
	return err
}

// clock returns the reading of the clock of the runtime in nanoseconds of the Unix epoch.
func clock() int64 { return rlr.Instant() }

const Tick = 25 * time.Millisecond

// dispatch fires the due timers of the store after each pause of one Tick until the store is closed.
func (l *Log) dispatch() {
	for {
		time.Sleep(Tick)
		l.learn()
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

// fire accepts the event of every timer that is due at a time.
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
				var pending bool
				var err error
				if t.Period > 0 {
					pending, err = tx.Recur(t.ID, next(t, now))
				} else {
					pending, err = tx.Fire(t.ID)
				}
				if err != nil || !pending {
					return err
				}
				position, err = tx.Accept(store.Event{Stream: t.Stream, Event: t.Event, Key: t.Key, Keyed: t.Keyed, Payload: t.Payload, Accepted: time.Now().UnixNano()})
				return err
			})
			if err != nil {
				if errors.Is(err, store.ErrUnknown) {
					l.Unknown()
				}
				return fired, err
			}
			if position > 0 {
				fired++
				l.Accepted(position, t.Stream)
			}
		}
	}
}

// next returns the first due time of a recurring timer after a time.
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

// trim removes the events of a stream before its last keep events, except read and unsettled ones, and reports gaps.
func (l *Log) trim(stream string, keep int) error {
	if keep <= 0 {
		return nil
	}
	l.reading.Lock()
	defer l.reading.Unlock()
	type behind struct {
		c           *consumer
		low, cursor int64
		lost        int64
	}
	var readers []*behind
	var holds []store.Hold
	l.mu.Lock()
	for _, c := range l.consumers {
		if c.stream == stream {
			r := &behind{c: c, low: c.low(), cursor: c.cursor}
			readers = append(readers, r)
			if r.low < r.cursor {
				holds = append(holds, store.Hold{After: r.low, UpTo: r.cursor, Event: c.event})
			}
		}
	}
	l.mu.Unlock()
	cut, err := l.st.Trim(context.Background(), stream, keep, holds, func(tx *store.Tx, cut int64) (err error) {
		for _, r := range readers {
			if r.lost, err = tx.Unread(r.cursor, cut, stream, r.c.event, holds); err != nil {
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
	l.cut[stream] = max(l.cut[stream], cut)
	for _, r := range readers {
		if r.low < cut && r.c.low() > r.low {
			l.dirty[stream] = true
		}
		if r.lost > 0 {
			r.c.gaps += r.lost
			report("retention gap: retention removed " + positionText(r.lost) + " of the events of " + stream + " before the consumer " + r.c.name + " read them")
		}
	}
	return nil
}

// Activation executes a consumer on one event and returns the name of the error of the outcome.
type Activation func(e store.Event) (failure string, technical bool)

// Consume starts a consumer under a name that is stable across runs.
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
	} else if progress, err = l.abandon(ctx, name, stream, progress); err != nil {
		return err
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

const interrupted = "interrupted by the end of the process"

// abandon settles as abandoned each event whose activation an earlier process began and did not settle.
func (l *Log) abandon(ctx context.Context, name, stream string, progress store.Progress) (store.Progress, error) {
	events, err := l.st.Interrupted(ctx, name)
	if err != nil || len(events) == 0 {
		return progress, err
	}
	for _, e := range events {
		e.Stream = stream
		m := store.Settlement{Consumer: name, Generation: progress.Generation, Event: e, Low: progress.Position, Failure: "abandoned: " + interrupted, At: time.Now().UnixNano(), Capacity: l.Quarantine}
		dropped, err := l.st.Settle(ctx, m)
		if err != nil {
			return progress, err
		}
		outcome := "the consumer " + name + " abandons the event at position " + positionText(e.Position) + " of " + stream + ": " + interrupted
		if dropped {
			report(outcome + ", and its quarantine is full, so the event is not kept")
		} else {
			report(outcome + ", and the event is in its quarantine")
		}
	}
	progress, _, err = l.st.Position(ctx, name)
	return progress, err
}

// pump reads the events of a stream into the window of a consumer while the window is below its limit.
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

// schedule starts the activation of each waiting event of the window whose ordering key has none in progress.
func (l *Log) schedule(c *consumer) {
	if c.draining > 0 {
		return
	}
	for _, ent := range c.window {
		if c.running >= l.Workers {
			return
		}
		if ent.state != waiting || ent.e.Keyed && c.busy[ent.e.Key] {
			continue
		}
		if ent.e.Keyed {
			c.busy[ent.e.Key] = true
		}
		ent.state = running
		c.running++
		go l.run(c, ent, c.generation)
	}
}

// run stores the start of the activation of an event, executes it once, and stores its settlement.
func (l *Log) run(c *consumer, ent *entry, generation int64) {
	var failure string
	var technical bool
	if l.begin(c, ent.e.Position, generation) {
		failure, technical = l.execute(c, ent.e)
	}
	key, keyed := ent.e.Key, ent.e.Keyed
	l.mu.Lock()
	if c.generation != generation {
		c.draining--
		l.schedule(c)
		l.cond.Broadcast()
		l.mu.Unlock()
		return
	}
	ent.state = settled
	c.unsettled--
	c.advance()
	m := store.Settlement{Consumer: c.name, Generation: generation, Event: ent.e, Low: c.low(), Failure: failure, Capacity: l.Quarantine}
	l.mu.Unlock()
	outcome := ""
	if technical {
		outcome = "the consumer " + c.name + " abandons the event at position " + positionText(ent.e.Position) + " of " + c.stream + ": " + failure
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
	if ent.e.Position <= l.cut[c.stream] {
		l.dirty[c.stream] = true
	}
	if c.generation != generation {
		c.draining--
	} else {
		c.running--
		if keyed {
			delete(c.busy, key)
		}
	}
	l.schedule(c)
	l.cond.Broadcast()
	l.mu.Unlock()
}

// begin stores the start of an activation and reports whether the consumer is still at the generation.
func (l *Log) begin(c *consumer, position, generation int64) bool {
	for pause := l.Pause; ; pause *= 2 {
		current, err := l.st.Start(context.Background(), c.name, generation, position)
		if err == nil {
			return current
		}
		report("cannot store the start of an activation of the consumer " + c.name + ": " + err.Error())
		time.Sleep(pause)
	}
}

// execute executes the activation of an event once and converts a host fault into a technical failure.
func (l *Log) execute(c *consumer, e store.Event) (failure string, technical bool) {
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

// Rewind sets a consumer before the first event that its stream retains.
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

// Settle returns when every timer that is due at the time of the call has fired.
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

// Stop ends the firing of timers and returns when no timer is being fired.
func (l *Log) Stop() {
	l.settling.Store(true)
	l.firing.Lock()
	defer l.firing.Unlock()
}

// idle reports whether no consumer has an event to read or an unsettled activation, and no removal is due.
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

// Dispatch arranges that the application starts the firing of due timers after it has started its consumers.
func (l *Log) Dispatch(app *rlr.Application) {
	before := app.Started
	app.Started = func(activate rlr.Activate) {
		if before != nil {
			before(activate)
		}
		go l.dispatch()
	}
}

// delay returns the nanoseconds of the Duration argument of a delayed or recurring publication.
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
