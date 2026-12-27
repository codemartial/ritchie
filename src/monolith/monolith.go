// Package monolith is the target that realizes every unit of an application in one
// process.
package monolith

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"ritchie.dev/rlr/mesh"
)

const DefaultCapacity = 256

// UnitConfig is the configuration of one unit, at which up to Capacity calls, but at most 255, wait for a slot.
type UnitConfig struct {
	Capacity int
	Sink     mesh.Sink
}

// Config is the configuration of a target.
type Config struct {
	Capacity int
	Budget   time.Duration
	HopLoss  time.Duration
	Sink     mesh.Sink
	Units    map[mesh.Locator]UnitConfig
}

// New is the target under the production configuration.
func New(units []mesh.Hosted) mesh.Realization { return Start(Config{}, units) }

// Target hosts the units of one application.
type Target struct {
	units      map[mesh.Locator]*unit
	sink       mesh.Sink
	allocation mesh.Allocation
}

// Start constructs every unit and takes a budget or a hop loss that cfg omits from the environment.
func Start(cfg Config, units []mesh.Hosted) *Target {
	if cfg.Capacity <= 0 {
		cfg.Capacity = DefaultCapacity
	}
	if cfg.Sink == nil {
		cfg.Sink = discard{}
	}
	for _, p := range []struct {
		value    *time.Duration
		env      string
		fallback time.Duration
	}{{&cfg.Budget, mesh.EntryBudgetEnv, mesh.DefaultBudget}, {&cfg.HopLoss, mesh.HopLossEnv, mesh.DefaultHopLoss}} {
		if *p.value > 0 {
			continue
		}
		*p.value = p.fallback
		if d, set, err := mesh.Milliseconds(p.env); set && err == nil {
			*p.value = d
		}
	}
	t := &Target{units: make(map[mesh.Locator]*unit, len(units)), sink: cfg.Sink, allocation: mesh.Allocation{Entry: cfg.Budget, HopLoss: cfg.HopLoss}}
	for _, h := range units {
		u := &unit{locator: h.Locator, serve: h.Serve, capacity: cfg.Capacity, sink: cfg.Sink}
		if own := cfg.Units[h.Locator]; own.Capacity > 0 {
			u.capacity = own.Capacity
		}
		if own := cfg.Units[h.Locator]; own.Sink != nil {
			u.sink = own.Sink
		}
		u.jobs = map[uint64]*job{}
		t.units[h.Locator] = u
		u.sink.Record(mesh.Record{Kind: mesh.UnitConstructed, Envelope: mesh.Envelope{Link: mesh.NewLink(mesh.Locator{}, h.Locator)}})
	}
	return t
}

// Locate resolves a Locator to its unit.
func (t *Target) Locate(l mesh.Locator) (mesh.Unit, bool) {
	u, found := t.units[l]
	return u, found
}

// Telemetry is the sink of records that belong to no unit.
func (t *Target) Telemetry() mesh.Sink { return t.sink }

// Allocate returns the configured budget parameters for every invocation.
func (t *Target) Allocate(mesh.Envelope) mesh.Allocation { return t.allocation }

// unit is one hosted unit, whose handlers run on the goroutines that call Invoke.
type unit struct {
	locator  mesh.Locator
	serve    func(context.Context, mesh.Request) mesh.Response
	capacity int
	sink     mesh.Sink

	mu      sync.Mutex
	active  int
	waiting ring
	jobs    map[uint64]*job
}

const (
	jobQueued uint32 = iota
	jobStarted
	jobExpired
)

type job struct {
	req     mesh.Request
	ctx     context.Context
	cancel  context.CancelFunc
	arrived time.Time
	state   atomic.Uint32
	start   chan struct{}
}

const maxWaiting = 1<<8 - 1

// ring holds the live and ended jobs that no slot has reached, where equal uint8 indices mean that it is empty.
type ring struct {
	jobs       [maxWaiting + 1]*job
	head, tail uint8
}

// len returns the number of jobs in the ring.
func (r *ring) len() int { return int(r.tail - r.head) }

// push adds a job at the end and reports whether the ring held fewer than limit.
func (r *ring) push(j *job, limit int) bool {
	if r.len() >= min(limit, maxWaiting) {
		return false
	}
	r.jobs[r.tail] = j
	r.tail++
	return true
}

// pop removes the first job, or returns nil when the ring is empty.
func (r *ring) pop() *job {
	if r.head == r.tail {
		return nil
	}
	j := r.jobs[r.head]
	r.jobs[r.head] = nil
	r.head++
	return j
}

func (u *unit) Telemetry() mesh.Sink { return u.sink }

// Invoke serves the request on the calling goroutine once a slot is free.
func (u *unit) Invoke(req mesh.Request) mesh.Response {
	usable := req.Envelope.Budget
	if usable <= 0 {
		return u.produced(req, mesh.Expired())
	}
	arrived := time.Now()
	ctx, cancel := context.WithDeadline(context.Background(), arrived.Add(usable))
	defer cancel()
	j := &job{req: req, ctx: ctx, cancel: cancel, arrived: arrived}
	if !u.admit(j) {
		return u.produced(req, mesh.Declined())
	}
	if j.start != nil && !j.wait() {
		u.forget(j)
		if j.lapsed() {
			return u.produced(req, mesh.Expired())
		}
		return u.produced(req, mesh.Declined())
	}
	r := u.run(j)
	u.release(j)
	if j.lapsed() {
		r.Expired = !r.Done && r.Clean
	}
	return r
}

// admit gives a job a free slot or a place among the waiting jobs, and reports whether there was either.
func (u *unit) admit(j *job) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.active < u.capacity {
		u.active++
	} else {
		j.start = make(chan struct{}, 1)
		if !u.waiting.push(j, u.capacity) {
			return false
		}
	}
	u.jobs[j.req.Envelope.Attempt] = j
	return true
}

// release gives the slot of a job to the first job that still waits, or frees it.
func (u *unit) release(j *job) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.jobs, j.req.Envelope.Attempt)
	for next := u.waiting.pop(); next != nil; next = u.waiting.pop() {
		if next.state.CompareAndSwap(jobQueued, jobStarted) {
			next.start <- struct{}{}
			return
		}
	}
	u.active--
}

// forget removes a job that left without a slot from those that Cancel reaches.
func (u *unit) forget(j *job) {
	u.mu.Lock()
	defer u.mu.Unlock()
	delete(u.jobs, j.req.Envelope.Attempt)
}

// wait blocks until the job receives a slot or is stopped, and reports whether it holds a slot.
func (j *job) wait() bool {
	select {
	case <-j.start:
		return true
	case <-j.ctx.Done():
	}
	if j.state.CompareAndSwap(jobQueued, jobExpired) {
		return false
	}
	<-j.start
	return true
}

// lapsed reports whether the budget of the job ended before its caller cancelled it.
func (j *job) lapsed() bool { return errors.Is(j.ctx.Err(), context.DeadlineExceeded) }

// Cancel delivers the cancel signal of a caller to the invocation that the envelope identifies.
func (u *unit) Cancel(env mesh.Envelope) {
	u.mu.Lock()
	j := u.jobs[env.Attempt]
	u.mu.Unlock()
	if j != nil {
		u.sink.Record(mesh.Record{Kind: mesh.CancelReceived, Envelope: env})
		j.cancel()
	}
}

// run serves one request on the slot the caller holds.
func (u *unit) run(j *job) mesh.Response {
	waited := time.Since(j.arrived)
	if waited >= j.req.Envelope.Budget {
		return u.produced(j.req, mesh.Expired())
	}
	j.req.Envelope.Budget -= waited
	u.sink.Record(mesh.Record{Kind: mesh.HandlerStarted, Envelope: j.req.Envelope})
	resp := u.serve(j.ctx, j.req)
	u.sink.Record(mesh.Record{Kind: mesh.HandlerFinished, Envelope: j.req.Envelope})
	return u.produced(j.req, resp)
}

// produced records the one response of a request before the caller can act on it.
func (u *unit) produced(req mesh.Request, r mesh.Response) mesh.Response {
	u.sink.Record(mesh.Record{Kind: mesh.ResponseProduced, Envelope: req.Envelope, Done: r.Done, Clean: r.Clean})
	return r
}

// discard is the sink of a target without telemetry configuration.
type discard struct{}

func (discard) Record(mesh.Record) {}
