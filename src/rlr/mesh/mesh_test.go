package mesh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// inlineTarget represents a target of one unit that serves each request on the calling goroutine.
type inlineTarget struct {
	unit    Hosted
	entry   time.Duration
	mu      sync.Mutex
	records []Record
}

func (t *inlineTarget) Locate(l Locator) (Unit, bool) { return t, l == t.unit.Locator }
func (t *inlineTarget) Telemetry() Sink               { return t }
func (t *inlineTarget) Allocate(Envelope) Allocation {
	if t.entry > 0 {
		return Allocation{Entry: t.entry, HopLoss: DefaultHopLoss}
	}
	return Allocation{Entry: DefaultBudget, HopLoss: DefaultHopLoss}
}
func (t *inlineTarget) Record(r Record) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.records = append(t.records, r)
}
func (t *inlineTarget) Invoke(req Request) Response {
	ctx, cancel := context.WithTimeout(context.Background(), req.Envelope.Budget)
	defer cancel()
	return t.unit.Serve(ctx, req)
}
func (t *inlineTarget) Cancel(Envelope) {}

// inlineRuntime returns a runtime whose one unit the inline target serves, with defect reports collected in out.
func inlineRuntime(h Handler, out *bytes.Buffer) (*Runtime, *inlineTarget, Locator) {
	l := Locator{Publication: "p", Module: "m", Unit: "@Unit"}
	t := &inlineTarget{}
	rt := New([]UnitSpec{{Locator: l, Handler: h}}, func(units []Hosted) Realization {
		t.unit = units[0]
		return t
	}, out)
	return rt, t, l
}

func TestDispatchMintsIdentities(t *testing.T) {
	var seen []Envelope
	rt, target, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
		seen = append(seen, req.Envelope)
		return AppResponse{}
	}, nil)
	client := rt.Client(time.Second)
	for range 2 {
		<-client.Dispatch(l, "run", false, nil)
	}
	other := rt.Client(time.Second)
	<-other.Dispatch(l, "run", false, nil)
	ids := map[uint64]bool{client.Envelope.RID: true, other.Envelope.RID: true}
	for _, env := range seen {
		if ids[env.RID] || ids[env.Attempt] || env.RID == env.Attempt {
			t.Errorf("envelope %+v reuses an identity", env)
		}
		ids[env.RID], ids[env.Attempt] = true, true
		if env.Destination != l || env.Source != (Locator{}) || env.Budget <= 0 || env.Budget > time.Second {
			t.Errorf("envelope %+v, want destination %+v, no source, and the sent budget", env, l)
		}
	}
	if seen[0].Origin != client.Envelope.Origin || seen[1].Origin != client.Envelope.Origin || seen[2].Origin != other.Envelope.Origin {
		t.Errorf("origins %d %d %d do not follow their clients", seen[0].Origin, seen[1].Origin, seen[2].Origin)
	}
	dispatched := target.records[:0]
	for _, rec := range target.records {
		if rec.Kind == Dispatched {
			dispatched = append(dispatched, rec)
		}
	}
	for i, rec := range dispatched {
		want := Record{Kind: Dispatched, Envelope: seen[i], Parent: client.Envelope.RID, Method: "run"}
		if i == 2 {
			want.Parent = other.Envelope.RID
		}
		if rec != want {
			t.Errorf("record %d = %+v, want %+v", i, rec, want)
		}
	}
}

func TestDispatchToAnUnrealizedUnitIsDeclined(t *testing.T) {
	rt, _, _ := inlineRuntime(func(*Invocation, Request) AppResponse {
		t.Error("a handler ran")
		return AppResponse{}
	}, nil)
	if r := <-rt.Client(time.Second).Dispatch(Locator{Unit: "@Absent"}, "run", false, nil); r.Done || !r.Clean {
		t.Errorf("response = %+v, want not done and clean", r)
	}
}

func TestDispatchReturnsWhileTheTargetRuns(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	rt, _, l := inlineRuntime(func(*Invocation, Request) AppResponse {
		close(entered)
		<-release
		return AppResponse{}
	}, nil)
	pending := rt.Client(time.Second).Dispatch(l, "run", false, nil)
	<-entered
	select {
	case r := <-pending:
		t.Fatalf("response before release = %+v", r)
	default:
	}
	close(release)
	if r := <-pending; !r.Done || !r.Clean {
		t.Errorf("response = %+v, want done and clean", r)
	}
}

func TestContainmentRejectsAFaultOnce(t *testing.T) {
	out := &bytes.Buffer{}
	rt, _, l := inlineRuntime(func(*Invocation, Request) AppResponse { panic("handler fault") }, out)
	r := <-rt.Client(time.Second).Dispatch(l, "run", false, nil)
	if !r.Done || !r.Clean || !r.AppResponse.Rejected {
		t.Errorf("response = %+v, want done, clean, rejected", r)
	}
	if got := strings.Count(out.String(), "ritchie runtime: internal defect: handler fault\n"); got != 1 {
		t.Errorf("%d defect reports, want 1:\n%s", got, out)
	}
	out.Reset()
	rt, _, l = inlineRuntime(nil, out)
	if r := <-rt.Client(time.Second).Dispatch(l, "run", false, nil); !r.Done || !r.Clean || !r.AppResponse.Rejected || out.Len() != 0 {
		t.Errorf("a unit without a handler responded %+v with report %q", r, out)
	}
}

func TestCleanNeedsCleanDirectCalls(t *testing.T) {
	for _, faults := range []bool{false, true} {
		rt, _, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
			inv.Obtain(Settled(Response{Done: true}))
			if faults {
				panic("fault after an unclean call")
			}
			return AppResponse{}
		}, &bytes.Buffer{})
		r := <-rt.Client(time.Second).Dispatch(l, "run", false, nil)
		if r.Done != !faults || r.Clean || r.AppResponse.Rejected || r.AppResponse.Err != nil || r.AppResponse.Results != nil {
			t.Errorf("faults=%v: response = %+v, want done=%v, not clean, and an empty application response", faults, r, !faults)
		}
	}
}

func TestUnansweredCallMarksCallerByMutationMark(t *testing.T) {
	for _, mutates := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var inner Response
			var altered bool
			rt, _, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
				if req.Method == "inner" {
					<-release
					return AppResponse{}
				}
				inner, _ = inv.Start(req.Envelope.Destination, "inner", mutates, nil).Settle(context.Background())
				altered = inv.Altered()
				return AppResponse{}
			}, nil)
			outer := <-rt.Client(time.Second).Dispatch(l, "outer", mutates, nil)
			close(release)
			want := Lapsed
			if mutates {
				want = Unknown
			}
			if got := OutcomeOf(inner, mutates); inner.Clean == mutates || got != want {
				t.Errorf("mutates=%t: the call without a response settled with %+v and the outcome %v, want clean=%t and the outcome %v", mutates, inner, got, !mutates, want)
			}
			if altered != mutates || !outer.Done || outer.Clean == mutates {
				t.Errorf("mutates=%t: the caller reported altered=%t and responded %+v, want altered=%t and a completed response with clean=%t", mutates, altered, outer, mutates, !mutates)
			}
		})
	}
}

func TestMutationResponseMarksCallerByRule(t *testing.T) {
	refused := errors.New("refused")
	onlyServices := func(_ Response, entity bool) bool { return !entity }
	tests := []struct {
		name   string
		entity bool
		rule   func(Response, bool) bool
		err    error
		want   bool
	}{
		{"a result without a rule", false, nil, nil, true},
		{"an error without a rule", false, nil, refused, false},
		{"an error of a service under the rule", false, onlyServices, refused, true},
		{"an error of an entity under the rule", true, onlyServices, refused, false},
	}
	for _, tt := range tests {
		var altered bool
		l := Locator{Publication: "p", Module: "m", Unit: "@Unit"}
		target := &inlineTarget{}
		rt := New([]UnitSpec{{Locator: l, Entity: tt.entity, Handler: func(inv *Invocation, req Request) AppResponse {
			if req.Method == "inner" {
				return AppResponse{Err: tt.err}
			}
			inv.Start(l, "inner", true, nil).Settle(context.Background())
			altered = inv.Altered()
			return AppResponse{}
		}}}, func(units []Hosted) Realization {
			target.unit = units[0]
			return target
		}, nil)
		rt.Alters = tt.rule
		<-rt.Client(time.Second).Dispatch(l, "outer", true, nil)
		if altered != tt.want {
			t.Errorf("%s: the caller reported altered=%t, want %t", tt.name, altered, tt.want)
		}
	}
}

func TestLateStartSettlesOnce(t *testing.T) {
	rt, _, l := inlineRuntime(func(*Invocation, Request) AppResponse { return AppResponse{} }, nil)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2000 {
			c := rt.Client(0).Start(l, "run", false, nil)
			if r, settled := c.Settle(context.Background()); !settled || !r.Expired || r.Done {
				t.Errorf("response = %+v, settled %t, want an expired response that settled", r, settled)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a start after the caller deadline did not settle")
	}
}

func TestHostFaultsContainedUnlessPanic(t *testing.T) {
	for value, want := range map[string]bool{"": true, "0": true, "true": true, "11": true, "1": false} {
		t.Setenv(PanicEnv, value)
		if got := Contains(); got != want {
			t.Errorf("Contains() under %s=%q = %t, want %t", PanicEnv, value, got, want)
		}
	}
}

func TestReadsBeyondWindowAreHeld(t *testing.T) {
	started := make(chan string, 8)
	release := make(chan struct{})
	rt, _, l := inlineRuntime(func(_ *Invocation, req Request) AppResponse {
		started <- req.Method
		<-release
		return AppResponse{}
	}, nil)
	rt.Limit = 2
	first, second := rt.Client(time.Minute), rt.Client(time.Minute)
	var calls []*Call
	for _, method := range []string{"a1", "a2", "a3", "a4"} {
		calls = append(calls, first.Start(l, method, false, nil))
	}
	calls = append(calls, second.Start(l, "b1", false, nil))
	if ahead := first.StartAhead(l, "a5", nil, nil); ahead != nil {
		t.Errorf("a read ahead under a full window was dispatched")
	}
	if first.Free() || !second.Free() {
		t.Errorf("free places = %t and %t, want none for the first invocation and one for the second", first.Free(), second.Free())
	}
	next := func() string {
		select {
		case method := <-started:
			return method
		case <-time.After(10 * time.Second):
			t.Fatal("no further handler started")
			return ""
		}
	}
	if x, y := next(), next(); x == y || (x != "a1" && x != "a2") || (y != "a1" && y != "a2") {
		t.Errorf("the handlers of %s and %s started first, want those of the two reads under the window of the first invocation", x, y)
	}
	release <- struct{}{}
	if third := next(); third != "b1" {
		t.Errorf("the handler of %s started third, want that of the read of the second invocation, which waits behind no read that the first invocation holds", third)
	}
	for range len(calls) - 1 {
		release <- struct{}{}
	}
	for _, c := range calls {
		if r, settled := c.Settle(context.Background()); !settled || !r.Done {
			t.Errorf("response = %+v, settled %t, want a completed response", r, settled)
		}
	}
}

// decliningTarget represents a target of one unit that declines the first requests and serves the later ones.
type decliningTarget struct {
	inlineTarget
	declines int
	received []Envelope
}

func (t *decliningTarget) Locate(l Locator) (Unit, bool) { return t, l == t.unit.Locator }

func (t *decliningTarget) Invoke(req Request) Response {
	t.mu.Lock()
	t.received = append(t.received, req.Envelope)
	decline := len(t.received) <= t.declines
	t.mu.Unlock()
	if decline {
		return Declined()
	}
	ctx, cancel := context.WithTimeout(context.Background(), req.Envelope.Budget)
	defer cancel()
	return t.unit.Serve(ctx, req)
}

func TestNonMutatingInvocationResent(t *testing.T) {
	l := Locator{Publication: "p", Module: "m", Unit: "@Unit"}
	target := &decliningTarget{declines: 2}
	rt := New([]UnitSpec{{Locator: l, Handler: func(*Invocation, Request) AppResponse { return AppResponse{} }}}, func(units []Hosted) Realization {
		target.unit = units[0]
		return target
	}, nil)
	client := rt.Client(time.Second)
	if r, settled := client.Start(l, "read", false, nil).Settle(context.Background()); !settled || !r.Done {
		t.Fatalf("the read ended with %+v, want a completed response on the third attempt", r)
	}
	if len(target.received) != 3 || target.received[0].RID != target.received[2].RID || target.received[0].Attempt == target.received[2].Attempt {
		t.Errorf("the target received %+v, want three attempts of one invocation", target.received)
	}
	target.declines, target.received = 1, nil
	if r, _ := client.Start(l, "write", true, nil).Settle(context.Background()); r.Done || len(target.received) != 1 {
		t.Errorf("the mutation ended with %+v after %d attempts, want one declined attempt", r, len(target.received))
	}
	target.declines, target.received = ReadAttempts, nil
	if r, _ := client.Start(l, "read", false, nil).Settle(context.Background()); r.Done || len(target.received) != ReadAttempts {
		t.Errorf("the read ended with %+v after %d attempts, want a decline after %d", r, len(target.received), ReadAttempts)
	}
}

func TestOutlivedEntryGetsWholeBudget(t *testing.T) {
	var seen []time.Duration
	rt, target, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
		seen = append(seen, req.Envelope.Budget)
		return AppResponse{}
	}, nil)
	const budget = 100 * time.Millisecond
	target.entry = budget
	entry := rt.Entry()
	time.Sleep(2 * budget)
	for range 2 {
		if r, _ := entry.Start(l, "run", false, nil).Settle(context.Background()); !r.Done {
			t.Fatalf("response %+v of a call that an entry issued after its budget had passed, want a completed call", r)
		}
	}
	for _, got := range seen {
		if got <= budget/2 || got > budget {
			t.Errorf("budget %v of a call of the entry, want more than %v and at most %v", got, budget/2, budget)
		}
	}
	bounded := rt.Client(budget)
	time.Sleep(2 * budget)
	if r, _ := bounded.Start(l, "run", false, nil).Settle(context.Background()); r.Done {
		t.Errorf("response %+v of a call that a client issued after its budget had passed, want an expired call", r)
	}
}

func TestOutgoingBudgetLosesElapsedTimeAndHopLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget, work = time.Second, 100 * time.Millisecond
		var outer, inner time.Duration
		var l Locator
		rt, _, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
			if req.Method == "inner" {
				inner = req.Envelope.Budget
				return AppResponse{}
			}
			outer = req.Envelope.Budget
			time.Sleep(work)
			inv.Start(l, "inner", false, nil).Settle(context.Background())
			return AppResponse{}
		}, nil)
		if r, _ := rt.Client(budget).Start(l, "outer", false, nil).Settle(context.Background()); !r.Done {
			t.Fatalf("response %+v of the entry, want a completed call", r)
		}
		if want := budget - DefaultHopLoss; outer != want {
			t.Errorf("budget of the entry = %v, want %v", outer, want)
		}
		if want := budget - work - 2*DefaultHopLoss; inner != want {
			t.Errorf("budget of the outgoing invocation = %v, want %v", inner, want)
		}
	})
}

func TestCallerSettlesUnansweredCallAtItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Second
		var settled time.Duration
		var expired bool
		var l Locator
		release := make(chan struct{})
		rt, _, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
			if req.Method == "inner" {
				<-release
				return AppResponse{}
			}
			began := time.Now()
			r, _ := inv.Start(l, "inner", false, nil).Settle(context.Background())
			settled, expired = time.Since(began), r.Expired
			if late, _ := inv.Start(l, "inner", false, nil).Settle(context.Background()); !late.Expired || !late.Clean {
				t.Errorf("response %+v of a call issued after the deadline, want an expired clean call", late)
			}
			return AppResponse{}
		}, nil)
		began := time.Now()
		r, _ := rt.Client(budget).Start(l, "outer", false, nil).Settle(context.Background())
		if !r.Done {
			t.Errorf("response %+v of the entry, want a completed call inside its budget", r)
		}
		if took := time.Since(began); took >= budget {
			t.Errorf("the entry responded after %v, want less than its budget of %v", took, budget)
		}
		if want := budget - DefaultHopLoss; !expired || settled != want {
			t.Errorf("the outgoing read settled after %v with expired %t, want %v and true", settled, expired, want)
		}
		close(release)
		synctest.Wait()
	})
}

func TestCallsBetweenTwoUnitsShareOneLink(t *testing.T) {
	var out bytes.Buffer
	var seen []Envelope
	rt, _, l := inlineRuntime(func(inv *Invocation, req Request) AppResponse {
		seen = append(seen, req.Envelope)
		if req.Method == "outer" {
			inv.Obtain(inv.Dispatch(req.Envelope.Destination, "inner", false, nil))
		}
		return AppResponse{}
	}, &out)
	for range 2 {
		if r := <-rt.Client(time.Second).Dispatch(l, "outer", false, nil); !r.Done {
			t.Fatalf("response = %+v, want done", r)
		}
	}
	if len(seen) != 4 || seen[0].Link != seen[2].Link || seen[1].Link != seen[3].Link {
		t.Fatalf("envelopes = %+v, want one link for each pair of units", seen)
	}
	if entry, inner := seen[0], seen[1]; entry.Source != (Locator{}) || inner.Source != l || inner.Destination != l {
		t.Errorf("links go from %v and %v to %v, want from the entry and from %v", entry.Source, inner.Source, inner.Destination, l)
	}
	if seen[1].SourceID != l.ID() || seen[1].DestinationID != l.ID() || seen[0].SourceID != (Locator{}).ID() {
		t.Error("the identities of a link differ from those of its units")
	}
}

func TestUnitIDSeparatesNames(t *testing.T) {
	ids := map[UnitID]Locator{}
	for _, l := range []Locator{{}, {Unit: "ab"}, {Module: "a", Unit: "b"}, {Module: "ab"}, {Publication: "a", Module: "b"}, {Publication: "a", Unit: "b"}} {
		if other, found := ids[l.ID()]; found {
			t.Errorf("%+v and %+v have one identity", l, other)
		}
		ids[l.ID()] = l
	}
}

func TestCalleeUsesItsOwnSideOfTheMesh(t *testing.T) {
	outer, ledger := Locator{Module: "m", Unit: "@Outer"}, Locator{Module: "m", Unit: "$Ledger"}
	foreign := New(nil, func([]Hosted) Realization { return &inlineTarget{} }, io.Discard)
	for _, tt := range []struct {
		name string
		link *Link
	}{
		{"a link of another runtime", foreign.caller(Locator{}).to(outer)},
		{"a link built on arrival", NewLink(Locator{}, outer)},
	} {
		var out bytes.Buffer
		var inner Response
		var link *Link
		target, units := &inlineTarget{}, map[Locator]Hosted{}
		target.unit.Locator = ledger
		rt := New([]UnitSpec{
			{Locator: outer, Handler: func(inv *Invocation, _ Request) AppResponse {
				inner, _ = inv.Start(ledger, "write", true, nil).Settle(inv.Context())
				return AppResponse{}
			}},
			{Locator: ledger, Entity: true, Handler: func(_ *Invocation, req Request) AppResponse {
				link = req.Envelope.Link
				return AppResponse{}
			}},
		}, func(hosted []Hosted) Realization {
			for _, h := range hosted {
				units[h.Locator] = h
			}
			target.unit = units[ledger]
			return target
		}, &out)
		var entity bool
		rt.Alters = func(_ Response, e bool) bool { entity = e; return true }
		r := units[outer].Serve(context.Background(), Request{Envelope: Envelope{Link: tt.link, Budget: time.Second}, Method: "run"})
		if !r.Done || r.AppResponse.Rejected || !inner.Done || out.Len() > 0 {
			t.Errorf("%s: outer = %+v, inner = %+v, defects %q; want both done", tt.name, r, inner, out.String())
			continue
		}
		if !entity || link.Source != outer || link.Destination != ledger {
			t.Errorf("%s: the inner call went from %v to %v with entity=%t, want from %v to the entity %v", tt.name, link.Source, link.Destination, entity, outer, ledger)
		}
		if n := foreign.outside.lane.active; n != 0 {
			t.Errorf("%s: the other runtime holds %d places", tt.name, n)
		}
	}
}

func TestConcurrentCallersShareOneLink(t *testing.T) {
	rt, _, l := inlineRuntime(func(*Invocation, Request) AppResponse { return AppResponse{} }, nil)
	links := make([]*Link, 64)
	var calls sync.WaitGroup
	for i := range links {
		calls.Go(func() { links[i] = rt.caller(Locator{}).to(l) })
	}
	calls.Wait()
	for _, link := range links {
		if link != links[0] {
			t.Fatal("concurrent callers received different links for one pair of units")
		}
	}
}
