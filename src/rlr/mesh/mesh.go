// Package mesh is the target-independent invocation layer beneath a language runtime.
package mesh

import (
	"context"
	"errors"
	"hash/fnv"
	"io"
	"maps"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"uuid"
)

// Locator names a logical unit independently of process.
type Locator struct {
	Publication, Module, Unit string
}

// UnitID identifies a unit by a hash of its names, which is the same in every process.
type UnitID [16]byte

// ID returns the identity of the unit.
func (l Locator) ID() UnitID {
	h := fnv.New128a()
	for _, name := range []string{l.Publication, l.Module, l.Unit} {
		io.WriteString(h, name)
		h.Write([]byte{0})
	}
	return UnitID(h.Sum(nil))
}

// Link is what every invocation from one unit to another has in common, which their envelopes share and no one changes.
type Link struct {
	Source, Destination     Locator
	SourceID, DestinationID UnitID

	entity bool
}

// NewLink returns the link between two units.
func NewLink(src, dst Locator) *Link {
	return &Link{Source: src, Destination: dst, SourceID: src.ID(), DestinationID: dst.ID()}
}

// Envelope identifies one invocation with its budget as a remaining duration.
type Envelope struct {
	*Link
	Origin, RID, Attempt uint64
	Budget               time.Duration
}

// Instance is the identity of an entity instance with its stored state.
type Instance struct {
	ID    uuid.UUID
	State string
}

// CopyRequest is what a caller asks of an entity: copies of the instances, or of those that it may read later.
type CopyRequest struct {
	Wants bool
	Later []uuid.UUID
}

// CopyReply is what an entity gives back: the copies asked for, and the instances whose copies are out of date.
type CopyReply struct {
	Held  []Instance
	Stale []uuid.UUID
}

// Request is one invocation as a unit receives it, where Copies is nil when the caller asks for none.
type Request struct {
	Envelope Envelope
	Method   string
	Args     []any
	Copies   *CopyRequest
}

// AppResponse is the final response of a completed handler, where Copies is nil when it gives none.
type AppResponse struct {
	Rejected bool
	Err      error
	Results  []any
	Copies   *CopyReply
}

// Response is the one response of a started invocation.
type Response struct {
	Done, Clean bool
	Expired     bool
	AppResponse AppResponse
}

// Declined is the response of an invocation whose handler did not start.
func Declined() Response { return Response{Clean: true} }

// Expired is the response of an invocation that its budget ended with relevant state unaltered.
func Expired() Response { return Response{Clean: true, Expired: true} }

// Pending delivers the one response of a started invocation.
type Pending <-chan Response

// Settled is a pending invocation whose response is already r.
func Settled(r Response) Pending {
	ch := make(chan Response, 1)
	ch <- r
	return ch
}

// Handler runs one invocation of a unit and returns its final response.
type Handler func(inv *Invocation, req Request) AppResponse

// Observer is a unit that observes each invocation of it when the caller enqueues the invocation.
type Observer interface {
	Enqueued(Request)
}

// Unit starts invocations on one logical unit and delivers the cancel signal of a caller.
type Unit interface {
	Invoke(Request) Response
	Cancel(Envelope)
	Telemetry() Sink
}

// Realization is what a target supplies as the units of an application behind one interface.
type Realization interface {
	Locate(Locator) (Unit, bool)
	Telemetry() Sink
	Allocate(Envelope) Allocation
}

// Allocation holds the default budget of an entry and the duration deducted from each outgoing budget.
type Allocation struct {
	Entry, HopLoss time.Duration
}

const (
	DefaultBudget  = 2 * time.Second
	DefaultHopLoss = 10 * time.Millisecond
)

const (
	EntryBudgetEnv = "RITCHIE_ENTRY_BUDGET_MS"
	HopLossEnv     = "RITCHIE_HOP_LOSS_MS"
)

// Milliseconds reads the environment variable name as a positive integer of milliseconds and reports whether it is set.
func Milliseconds(name string) (d time.Duration, set bool, err error) {
	text, set := os.LookupEnv(name)
	if !set {
		return 0, false, nil
	}
	ms, perr := strconv.ParseInt(text, 10, 64)
	if perr != nil || ms <= 0 || ms > math.MaxInt64/int64(time.Millisecond) {
		return 0, true, errors.New(name + " is not a positive integer of milliseconds")
	}
	return time.Duration(ms) * time.Millisecond, true, nil
}

// UnitSpec is one unit of the application as the runtime hands it to the mesh.
type UnitSpec struct {
	Locator Locator
	Handler Handler
	Entity  bool
}

// Hosted is one unit as a target receives it.
type Hosted struct {
	Locator Locator
	Serve   func(context.Context, Request) Response
}

// RecordKind classifies a telemetry record.
type RecordKind uint8

const (
	UnitConstructed RecordKind = iota + 1
	EntryStarted
	Dispatched
	HandlerStarted
	HandlerFinished
	ResponseProduced
	Enqueued
	InvocationSettled
	CancelSent
	CancelReceived
)

// Record is one telemetry record.
type Record struct {
	Kind        RecordKind
	Envelope    Envelope
	Parent      uint64
	Done, Clean bool
	Mutates     bool
	Method      string
	Outcome     string
}

// Sink receives telemetry.
type Sink interface {
	Record(Record)
}

const DefaultLimit = 255

// Runtime is the caller runtime of one process, with its limits and its rules for classifying a response.
type Runtime struct {
	Limit       int
	Attempts    int
	Outcome     func(r Response, mutates bool) string
	Alters      func(r Response, entity bool) bool
	realization Realization
	entities    map[Locator]bool
	defects     io.Writer
	contains    bool
	ids         atomic.Uint64
	entry       *Link
	outside     *caller

	mu      sync.Mutex
	callers map[Locator]*caller
}

// caller holds the outgoing invocations of one unit and its links to the units that it has called.
type caller struct {
	rt    *Runtime
	unit  Locator
	lane  lane
	links atomic.Pointer[map[Locator]*Link]
}

// caller returns the outgoing side of a unit.
func (rt *Runtime) caller(unit Locator) *caller {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	c := rt.callers[unit]
	if c == nil {
		c = &caller{rt: rt, unit: unit}
		c.links.Store(&map[Locator]*Link{})
		rt.callers[unit] = c
	}
	return c
}

// to returns the link to a unit, which it makes on the first call.
func (c *caller) to(dst Locator) *Link {
	if l := (*c.links.Load())[dst]; l != nil {
		return l
	}
	c.rt.mu.Lock()
	defer c.rt.mu.Unlock()
	links := *c.links.Load()
	if l := links[dst]; l != nil {
		return l
	}
	l := NewLink(c.unit, dst)
	l.entity = c.rt.entities[dst]
	links = maps.Clone(links)
	links[dst] = l
	c.links.Store(&links)
	return l
}

// lane holds the outgoing invocations of one unit.
type lane struct {
	mu      sync.Mutex
	active  int
	waiting []*Call
}

// New is the caller runtime of a process whose units the realization built by host serves.
func New(units []UnitSpec, host func([]Hosted) Realization, defects io.Writer) *Runtime {
	rt := &Runtime{defects: defects, contains: Contains(), entities: map[Locator]bool{}, callers: map[Locator]*caller{}}
	rt.entry, rt.outside = NewLink(Locator{}, Locator{}), rt.caller(Locator{})
	hosted := make([]Hosted, len(units))
	for i, u := range units {
		hosted[i] = Hosted{Locator: u.Locator, Serve: rt.contained(rt.caller(u.Locator), u.Handler)}
		if u.Entity {
			rt.entities[u.Locator] = true
		}
	}
	rt.realization = host(hosted)
	return rt
}

// Realization is the realization the runtime dispatches through.
func (rt *Runtime) Realization() Realization { return rt.realization }

const (
	ReadAttempts = 3
	readPause    = 5 * time.Millisecond
)

// again reports whether the response of an invocation that cannot mutate carries no verdict and no expiry.
func again(r Response) bool { return !r.Done && !r.Expired }

// retried sends an invocation that cannot mutate again while its response carries no verdict.
func (c *Call) retried(r Response) Response {
	attempts := c.inv.rt.Attempts
	if attempts <= 0 {
		attempts = ReadAttempts
	}
	pause := readPause
	for attempt := 1; !c.mutates && again(r) && attempt < attempts; attempt++ {
		if c.remaining() <= pause || c.state.Load() != callDispatched {
			break
		}
		time.Sleep(pause)
		pause *= 2
		if c.state.Load() != callDispatched {
			break
		}
		c.mu.Lock()
		c.req.Envelope.Attempt = c.inv.rt.ids.Add(1)
		c.req.Envelope.Budget = c.remaining()
		req := c.req
		c.mu.Unlock()
		r = c.unit.Invoke(req)
	}
	return r
}

// alters reports whether the response of a mutating invocation may have altered relevant state.
func (rt *Runtime) alters(r Response, entity bool) bool {
	if rt.Alters != nil {
		return rt.Alters(r, entity)
	}
	return r.Done && !r.AppResponse.Rejected && r.AppResponse.Err == nil
}

// limit returns the bound of the runtime on the outgoing invocations of a unit in flight.
func (rt *Runtime) limit() int {
	if rt.Limit <= 0 {
		return DefaultLimit
	}
	return rt.Limit
}

// Invocation is the record of one invocation in progress, whose calls get its remaining budget less its hop loss.
type Invocation struct {
	Envelope Envelope
	rt       *Runtime
	from     *caller
	unclean  atomic.Bool
	altered  atomic.Bool
	deadline time.Time
	hop      time.Duration
	each     time.Duration
	ctx      context.Context

	mu     sync.Mutex
	placed int
	held   []*Call
}

// Window returns the count of reads that the invocation can have in the queue of its unit or in flight.
func (inv *Invocation) Window() int { return inv.rt.limit() }

// Free reports whether a place under the window of the invocation is free.
func (inv *Invocation) Free() bool {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	return inv.placed < inv.rt.limit()
}

// reserve takes a place under the window of the invocation when one is free and reports whether it took one.
func (inv *Invocation) reserve() bool {
	inv.mu.Lock()
	defer inv.mu.Unlock()
	if inv.placed >= inv.rt.limit() {
		return false
	}
	inv.placed++
	return true
}

// vacate frees the place of a settled read and gives it to the first held read that has not settled.
func (inv *Invocation) vacate(c *Call) {
	inv.mu.Lock()
	if !c.placed {
		inv.mu.Unlock()
		return
	}
	c.placed = false
	var next *Call
	for len(inv.held) > 0 && next == nil {
		h := inv.held[0]
		inv.held[0] = nil
		inv.held = inv.held[1:]
		if h.state.Load() == callWaiting {
			next, h.placed = h, true
		}
	}
	if next == nil {
		inv.placed--
	}
	inv.mu.Unlock()
	if next != nil {
		next.enter()
	}
}

// Context is done when the budget of the invocation has ended or its caller has cancelled it.
func (inv *Invocation) Context() context.Context { return inv.ctx }

// Altered reports whether the invocation may have altered relevant state.
func (inv *Invocation) Altered() bool { return inv.altered.Load() || inv.unclean.Load() }

// Client is the record of a caller outside every unit, each of whose invocations is an entry under the budget.
func (rt *Runtime) Client(budget time.Duration) *Invocation {
	origin := rt.ids.Add(1)
	env := Envelope{Link: rt.entry, Origin: origin, RID: origin, Budget: budget}
	return &Invocation{Envelope: env, rt: rt, from: rt.outside, deadline: time.Now().Add(budget), hop: rt.realization.Allocate(env).HopLoss, ctx: context.Background()}
}

// EntryBudget is the budget that the realization allocates to an entry without one of its own.
func (rt *Runtime) EntryBudget() time.Duration {
	return rt.realization.Allocate(Envelope{}).Entry
}

// Entry is the client of the program's entry run, each of whose invocations is an entry under the allocated budget.
func (rt *Runtime) Entry() *Invocation {
	inv := rt.Client(rt.EntryBudget())
	inv.each = inv.Envelope.Budget
	rt.realization.Telemetry().Record(Record{Kind: EntryStarted, Envelope: inv.Envelope})
	return inv
}

// wait is the time until the caller of the call settles it without a response.
func (c *Call) wait() time.Duration {
	if c.inv.each > 0 {
		return time.Until(c.began.Add(c.inv.each))
	}
	return time.Until(c.inv.deadline)
}

// remaining is the budget of the call when sent now, which ends one hop loss before its caller settles it.
func (c *Call) remaining() time.Duration { return c.wait() - c.inv.hop }

const (
	callWaiting uint32 = iota
	callSent
	callDispatched
	callEnded
)

// Call is one outgoing invocation of a caller, from its dispatch to its local settlement.
type Call struct {
	inv     *Invocation
	began   time.Time
	unit    Unit
	mutates bool
	placed  bool
	lane    *lane
	state   atomic.Uint32
	reply   chan Response

	mu     sync.Mutex
	req    Request
	expiry *time.Timer
	watch  func(Response)
}

// Start dispatches one invocation of method at dst with the arguments and returns without a wait.
func (inv *Invocation) Start(dst Locator, method string, mutates bool, args []any) *Call {
	return inv.start(dst, Request{Method: method, Args: args}, mutates, true, false, nil)
}

// StartRequest dispatches the method and the arguments of a request as Start does.
func (inv *Invocation) StartRequest(dst Locator, mutates bool, req Request) *Call {
	return inv.start(dst, req, mutates, true, false, nil)
}

// StartWatched dispatches a read as Start does, and its settlement calls watch with the response.
func (inv *Invocation) StartWatched(dst Locator, method string, args []any, watch func(Response)) *Call {
	return inv.start(dst, Request{Method: method, Args: args}, false, true, false, watch)
}

// StartAhead dispatches a read as StartWatched does when a place under the window is free, and returns nil if not.
func (inv *Invocation) StartAhead(dst Locator, method string, args []any, watch func(Response)) *Call {
	return inv.start(dst, Request{Method: method, Args: args}, false, true, true, watch)
}

// start dispatches one invocation as Start does, with a caller deadline when bounded.
func (inv *Invocation) start(dst Locator, req Request, mutates bool, bounded, ahead bool, watch func(Response)) *Call {
	c := &Call{inv: inv, began: time.Now(), mutates: mutates, reply: make(chan Response, 1), watch: watch}
	unit, found := inv.rt.realization.Locate(dst)
	if !found {
		c.state.Store(callEnded)
		c.reply <- Declined()
		if watch != nil {
			watch(Declined())
		}
		return c
	}
	if ahead {
		if !inv.reserve() {
			return nil
		}
		c.placed = true
	}
	c.unit = unit
	c.req = req
	c.lane = &inv.from.lane
	c.req.Envelope = Envelope{
		Link:   inv.from.to(dst),
		Origin: inv.Envelope.Origin, RID: inv.rt.ids.Add(1), Attempt: inv.rt.ids.Add(1),
	}
	if o, ok := unit.(Observer); ok {
		o.Enqueued(c.req)
	}
	c.record(Record{Kind: Enqueued})
	if bounded {
		c.mu.Lock()
		c.expiry = time.AfterFunc(c.wait(), c.expire)
		c.mu.Unlock()
	}
	if !mutates && !ahead {
		inv.mu.Lock()
		if inv.placed >= inv.rt.limit() {
			inv.held = append(inv.held, c)
			inv.mu.Unlock()
			return c
		}
		inv.placed++
		c.placed = true
		inv.mu.Unlock()
	}
	c.enter()
	return c
}

// enter puts an invocation at the end of the queue of its unit.
func (c *Call) enter() {
	c.lane.mu.Lock()
	if c.lane.active >= c.inv.rt.limit() {
		c.lane.waiting = append(c.lane.waiting, c)
		c.lane.mu.Unlock()
		return
	}
	c.lane.active++
	c.lane.mu.Unlock()
	if !c.state.CompareAndSwap(callWaiting, callSent) {
		c.release()
		return
	}
	c.send()
}

// record writes a telemetry record of the invocation to the sink of its destination.
func (c *Call) record(r Record) {
	c.mu.Lock()
	r.Envelope, r.Parent, r.Mutates, r.Method = c.req.Envelope, c.inv.Envelope.RID, c.mutates, c.req.Method
	c.mu.Unlock()
	c.unit.Telemetry().Record(r)
}

// end settles the invocation locally and delivers its response to the demand point.
func (c *Call) end(r Response) {
	c.mu.Lock()
	if c.expiry != nil {
		c.expiry.Stop()
	}
	c.mu.Unlock()
	if c.mutates && c.inv.rt.alters(r, c.req.Envelope.entity) {
		c.inv.altered.Store(true)
	}
	var outcome string
	if c.inv.rt.Outcome != nil {
		outcome = c.inv.rt.Outcome(r, c.mutates)
	}
	c.record(Record{Kind: InvocationSettled, Outcome: outcome})
	c.inv.vacate(c)
	c.reply <- r
	if c.watch != nil {
		c.watch(r)
	}
}

// expire settles the invocation at the caller deadline from the evidence of the caller.
func (c *Call) expire() {
	switch {
	case c.state.CompareAndSwap(callWaiting, callEnded):
		c.end(Expired())
	case c.state.CompareAndSwap(callSent, callEnded):
		c.release()
		c.end(Expired())
	case c.state.CompareAndSwap(callDispatched, callEnded):
		c.cancel()
		c.end(c.lost())
	}
}

// lost is the response of a dispatched invocation that the caller settles without a response.
func (c *Call) lost() Response {
	if c.mutates {
		c.inv.unclean.Store(true)
		return Response{}
	}
	return Expired()
}

// send sends an invocation that holds a place with the budget that remains, or settles it unsent.
func (c *Call) send() {
	budget := c.remaining()
	c.mu.Lock()
	c.req.Envelope.Budget = budget
	c.mu.Unlock()
	if budget <= 0 {
		if c.state.CompareAndSwap(callSent, callEnded) {
			c.release()
			c.end(Expired())
		}
		return
	}
	if !c.state.CompareAndSwap(callSent, callDispatched) {
		return
	}
	c.record(Record{Kind: Dispatched})
	go func() {
		r := c.retried(c.unit.Invoke(c.req))
		if c.state.CompareAndSwap(callDispatched, callEnded) {
			c.release()
			c.end(r)
		}
	}()
}

// release gives the place of a settled invocation to the first waiting invocation of its unit.
func (c *Call) release() {
	l := c.lane
	l.mu.Lock()
	for len(l.waiting) > 0 {
		next := l.waiting[0]
		l.waiting = l.waiting[1:]
		if next.state.CompareAndSwap(callWaiting, callSent) {
			l.mu.Unlock()
			next.send()
			return
		}
	}
	l.active--
	l.mu.Unlock()
}

// Abandon settles an invocation whose outcome the caller no longer needs.
func (c *Call) Abandon() {
	switch {
	case c.state.CompareAndSwap(callWaiting, callEnded):
		c.end(Expired())
	case c.state.CompareAndSwap(callSent, callEnded):
		c.release()
		c.end(Expired())
	case c.state.CompareAndSwap(callDispatched, callEnded):
		c.cancel()
		c.end(c.lost())
	}
}

// cancel sends the cancel signal of a sent invocation to its destination and gives up its place.
func (c *Call) cancel() {
	c.record(Record{Kind: CancelSent})
	c.mu.Lock()
	envelope := c.req.Envelope
	c.mu.Unlock()
	c.unit.Cancel(envelope)
	c.release()
}

// Settle is the demand point of an invocation, at which the caller waits for its local settlement or the end of ctx.
func (c *Call) Settle(ctx context.Context) (Response, bool) {
	select {
	case r := <-c.reply:
		return c.inv.received(r), true
	case <-ctx.Done():
	}
	c.Abandon()
	return <-c.reply, false
}

// Await is the demand point of an invocation as Settle is.
func (c *Call) Await(ctx context.Context, wake <-chan struct{}) (Response, bool) {
	select {
	case r := <-c.reply:
		return c.inv.received(r), true
	case <-wake:
		return Response{}, false
	case <-ctx.Done():
	}
	c.Abandon()
	return <-c.reply, true
}

// Dispatch starts one invocation as Start does, without a caller deadline, and returns the delivery of its response.
func (inv *Invocation) Dispatch(dst Locator, method string, mutates bool, args []any) Pending {
	return inv.start(dst, Request{Method: method, Args: args}, mutates, false, false, nil).reply
}

// received notes a response without a verdict and returns the response.
func (inv *Invocation) received(r Response) Response {
	if !r.Clean {
		inv.unclean.Store(true)
	}
	return r
}

// Obtain is the demand point of a dispatched invocation without a caller deadline.
func (inv *Invocation) Obtain(p Pending) Response {
	return inv.received(<-p)
}

const PanicEnv = "RITCHIE_PANIC"

// Contains reports whether the recover sites of the runtime recover a host fault.
func Contains() bool { return os.Getenv(PanicEnv) != "1" }

// Contains reports whether the runtime of the invocation contains host faults.
func (inv *Invocation) Contains() bool { return inv.rt.contains }

// contained wraps a handler, whose unit calls through from, so that a host fault ends only its own invocation.
func (rt *Runtime) contained(from *caller, h Handler) func(context.Context, Request) Response {
	return func(ctx context.Context, req Request) (resp Response) {
		deadline, limited := ctx.Deadline()
		if !limited {
			deadline = time.Now().Add(req.Envelope.Budget)
		}
		inv := &Invocation{Envelope: req.Envelope, rt: rt, from: from, deadline: deadline, hop: rt.realization.Allocate(req.Envelope).HopLoss, ctx: ctx}
		defer func() {
			if !rt.contains {
				return
			}
			fault := recover()
			if fault == nil {
				return
			}
			if _, halted := fault.(Halt); halted {
				resp = Response{Clean: !inv.Altered()}
				return
			}
			clean := !inv.unclean.Load()
			Defect(rt.defects, fault)
			resp = Response{Done: clean, Clean: clean, AppResponse: AppResponse{Rejected: clean}}
		}()
		if h == nil {
			return Response{Done: true, Clean: true, AppResponse: AppResponse{Rejected: true}}
		}
		appResponse := h(inv, req)
		return Response{Done: true, Clean: !inv.unclean.Load(), AppResponse: appResponse}
	}
}

// Halt is the panic value with which the body of a cancelled invocation or task ends at a point where it would wait.
type Halt struct{}

// Defect writes the report of an internal defect.
func Defect(w io.Writer, fault any) {
	var text string
	switch f := fault.(type) {
	case error:
		text = f.Error()
	case string:
		text = f
	default:
		text = "a host fault without a message"
	}
	io.WriteString(w, "ritchie runtime: internal defect: "+text+"\n"+string(debug.Stack()))
}
