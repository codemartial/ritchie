package monolith

import (
	"bytes"
	"context"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"ritchie.dev/rlr/mesh"
)

// locator returns the Locator of a test unit.
func locator(name string) mesh.Locator {
	return mesh.Locator{Publication: "test", Module: "test", Unit: name}
}

// host returns a runtime over a monolith hosting the handlers under cfg.
func host(cfg Config, handlers map[string]mesh.Handler) *mesh.Runtime {
	var specs []mesh.UnitSpec
	for name, h := range handlers {
		specs = append(specs, mesh.UnitSpec{Locator: locator(name), Handler: h})
	}
	return mesh.New(specs, func(units []mesh.Hosted) mesh.Realization { return Start(cfg, units) }, &defects)
}

var defects bytes.Buffer

// bytesArg returns the argument list holding one byte sequence.
func bytesArg(v []byte) []any { return []any{slices.Clone(v)} }

// bytesOf returns the byte sequence a response carries.
func bytesOf(r mesh.Response) []byte { return r.AppResponse.Results[0].([]byte) }

// echo returns a handler that returns the byte sequence it received.
func echo(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
	return mesh.AppResponse{Results: []any{req.Args[0].([]byte)}}
}

// captureDefects routes defect reports into a buffer.
func captureDefects(t *testing.T) *bytes.Buffer {
	t.Helper()
	defects.Reset()
	t.Cleanup(defects.Reset)
	return &defects
}

func TestUnitCapacityDefaultsTo256(t *testing.T) {
	target := Start(Config{Units: map[mesh.Locator]UnitConfig{locator("b"): {Capacity: 3}}},
		[]mesh.Hosted{{Locator: locator("a")}, {Locator: locator("b")}})
	if got := target.units[locator("a")].capacity; got != 256 {
		t.Errorf("default capacity = %d, want 256", got)
	}
	if got := target.units[locator("b")].capacity; got != 3 {
		t.Errorf("configured capacity = %d, want 3", got)
	}
}

func TestIdleUnitHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := host(Config{}, map[string]mesh.Handler{"echo": echo})
		client := rt.Client(time.Second)
		synctest.Wait()
		contexts := runtime.NumGoroutine()
		for range 100 {
			if r := <-client.Dispatch(locator("echo"), "run", false, bytesArg([]byte("x"))); !r.Done || !r.Clean {
				t.Fatalf("response = %+v", r)
			}
		}
		synctest.Wait()
		u, _ := rt.Realization().Locate(locator("echo"))
		unit := u.(*unit)
		unit.mu.Lock()
		workers, queued := unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 0 || queued != 0 {
			t.Errorf("idle unit holds %d workers and %d queued requests", workers, queued)
		}
		if got := runtime.NumGoroutine(); got != contexts {
			t.Errorf("execution contexts went from %d to %d", contexts, got)
		}
	})
}

func TestWorkersStayWithinCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		entered := make(chan struct{}, 20)
		rt := host(Config{Capacity: 3}, map[string]mesh.Handler{"busy": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
			entered <- struct{}{}
			<-gate
			return mesh.AppResponse{}
		}})
		rt.Attempts = 1
		client := rt.Client(time.Minute)
		var admitted []mesh.Pending
		for range 3 {
			admitted = append(admitted, client.Dispatch(locator("busy"), "run", false, nil))
			<-entered
		}
		for range 3 {
			admitted = append(admitted, client.Dispatch(locator("busy"), "run", false, nil))
		}
		synctest.Wait()
		select {
		case <-entered:
			t.Fatal("more than three handlers entered")
		default:
		}
		u, _ := rt.Realization().Locate(locator("busy"))
		unit := u.(*unit)
		unit.mu.Lock()
		workers, queued := unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 3 || queued != 3 {
			t.Errorf("unit holds %d workers and %d queued requests, want 3 and 3", workers, queued)
		}
		contexts := runtime.NumGoroutine()
		startedAt := time.Now()
		var declined []mesh.Pending
		for range 14 {
			declined = append(declined, client.Dispatch(locator("busy"), "run", false, nil))
		}
		synctest.Wait()
		if elapsed := time.Since(startedAt); elapsed != 0 {
			t.Errorf("full-queue declines took %v, want no clock advance", elapsed)
		}
		for _, p := range declined {
			select {
			case r := <-p:
				if r.Done || !r.Clean {
					t.Errorf("full-queue response = %+v, want not done and clean", r)
				}
			default:
				t.Error("full queue left a request waiting")
			}
		}
		synctest.Wait()
		if got := runtime.NumGoroutine(); got != contexts {
			t.Errorf("declined requests changed execution contexts from %d to %d", contexts, got)
		}
		unit.mu.Lock()
		workers, queued = unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 3 || queued != 3 {
			t.Errorf("declines left %d workers and %d queued requests, want 3 and 3", workers, queued)
		}
		close(gate)
		for _, p := range admitted {
			if r := <-p; !r.Done {
				t.Fatalf("response = %+v", r)
			}
		}
	})
}

func TestCallCycleOnOneSlotIsDeclinedByBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		handlers := map[string]mesh.Handler{}
		handlers["a"] = func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
			depth := req.Args[0].([]byte)
			if len(depth) >= 2 {
				return mesh.AppResponse{Results: bytesArg(depth)}
			}
			return inv.Obtain(inv.Dispatch(locator("b"), "run", false, bytesArg(append(depth, 'a')))).AppResponse
		}
		handlers["b"] = func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
			depth := req.Args[0].([]byte)
			r := inv.Obtain(inv.Dispatch(locator("a"), "run", false, bytesArg(append(depth, 'b'))))
			if !r.Done {
				return mesh.AppResponse{Results: bytesArg([]byte("inner declined"))}
			}
			return r.AppResponse
		}
		rt := host(Config{Capacity: 1}, handlers)
		client := rt.Client(time.Minute)
		p := client.Dispatch(locator("a"), "run", false, bytesArg(nil))
		time.Sleep(59 * time.Second)
		synctest.Wait()
		select {
		case r := <-p:
			t.Fatalf("the cycle completed with %+v before the inner budget ended", r)
		default:
		}
		time.Sleep(2 * time.Second)
		r := <-p
		if got := string(bytesOf(r)); !r.Done || got != "inner declined" {
			t.Errorf("response = %+v with %q, want the caller of the declined invocation to report it", r, got)
		}
	})
}

func TestCallCycleCompletesWithAFreeSlot(t *testing.T) {
	handlers := map[string]mesh.Handler{}
	handlers["a"] = func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		depth := req.Args[0].([]byte)
		if len(depth) >= 2 {
			return mesh.AppResponse{Results: bytesArg(depth)}
		}
		return inv.Obtain(inv.Dispatch(locator("b"), "run", false, bytesArg(append(depth, 'a')))).AppResponse
	}
	handlers["b"] = func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		depth := req.Args[0].([]byte)
		return inv.Obtain(inv.Dispatch(locator("a"), "run", false, bytesArg(append(depth, 'b')))).AppResponse
	}
	rt := host(Config{Capacity: 2}, handlers)
	client := rt.Client(time.Minute)
	r := <-client.Dispatch(locator("a"), "run", false, bytesArg(nil))
	if got := string(bytesOf(r)); !r.Done || !r.Clean || got != "ab" {
		t.Errorf("response = %+v with %q, want done, clean, ab", r, got)
	}
}

func TestCallerMutationDoesNotReachTheCallee(t *testing.T) {
	reading := make(chan struct{})
	done := make(chan struct{})
	handlers := map[string]mesh.Handler{"reader": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		got := req.Args[0].([]byte)
		close(reading)
		sum := 0
		for range 1000 {
			for _, b := range got {
				sum += int(b)
			}
		}
		<-done
		return mesh.AppResponse{Results: []any{[]byte{byte(sum / (1000 * len(got)))}}}
	}}
	rt := host(Config{}, handlers)
	client := rt.Client(time.Minute)
	value := bytes.Repeat([]byte{7}, 4096)
	p := client.Dispatch(locator("reader"), "run", false, bytesArg(value))
	<-reading
	for i := range value {
		value[i] = 9
	}
	close(done)
	if got := bytesOf(<-p); got[0] != 7 {
		t.Errorf("the callee read %d; the caller's later writes reached it", got[0])
	}
}

func TestExpiredRequestLeavesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		started := make(chan struct{}, 100)
		rt := host(Config{Capacity: 1, HopLoss: time.Nanosecond}, map[string]mesh.Handler{"slow": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
			started <- struct{}{}
			<-gate
			return mesh.AppResponse{}
		}})
		client := rt.Client(time.Minute)
		first := client.Dispatch(locator("slow"), "run", false, bytesArg(nil))
		<-started
		synctest.Wait()
		contexts := runtime.NumGoroutine()
		waiting := rt.Client(6*time.Millisecond).Dispatch(locator("slow"), "run", false, bytesArg(nil))
		synctest.Wait()
		u, _ := rt.Realization().Locate(locator("slow"))
		unit := u.(*unit)
		unit.mu.Lock()
		workers, queued := unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 1 || queued != 1 {
			t.Errorf("unit holds %d workers and %d queued requests, want 1 and 1", workers, queued)
		}
		if r := <-rt.Client(time.Millisecond).Dispatch(locator("slow"), "run", false, bytesArg(nil)); r.Done || !r.Clean {
			t.Errorf("an arrival whose budget ends in the queue got %+v, want not done and clean", r)
		}
		time.Sleep(4 * time.Millisecond)
		synctest.Wait()
		select {
		case r := <-waiting:
			t.Errorf("a waiting request got %+v before its budget ended", r)
		default:
		}
		time.Sleep(time.Millisecond)
		if r := <-waiting; r.Done || !r.Clean {
			t.Fatalf("response = %+v, want not done and clean", r)
		}
		synctest.Wait()
		if got := runtime.NumGoroutine(); got != contexts {
			t.Errorf("declined requests left execution contexts: %d, was %d", got, contexts)
		}
		unit.mu.Lock()
		workers, queued = unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 1 || queued != 1 {
			t.Errorf("after expiry unit holds %d workers and %d queued requests, want 1 and 1", workers, queued)
		}
		close(gate)
		if r := <-first; !r.Done {
			t.Errorf("the running invocation got %+v", r)
		}
		synctest.Wait()
		unit.mu.Lock()
		workers, queued = unit.active, unit.waiting.len()
		unit.mu.Unlock()
		if workers != 0 || queued != 0 {
			t.Errorf("idle unit holds %d workers and %d queued requests", workers, queued)
		}
		select {
		case <-started:
			t.Error("a declined request started its handler")
		default:
		}
	})
}

// gatedSink holds each response-produced record until the test releases it.
type gatedSink struct {
	recording chan struct{}
	release   chan struct{}
}

func (s gatedSink) Record(rec mesh.Record) {
	if rec.Kind == mesh.ResponseProduced {
		s.recording <- struct{}{}
		<-s.release
	}
}

func TestResponseRecordedBeforeDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := gatedSink{recording: make(chan struct{}), release: make(chan struct{})}
		rt := host(Config{Sink: sink}, map[string]mesh.Handler{"echo": echo})
		p := rt.Client(time.Minute).Dispatch(locator("echo"), "run", false, bytesArg([]byte("x")))
		<-sink.recording
		synctest.Wait()
		var r mesh.Response
		select {
		case r = <-p:
			t.Error("the caller received its response while the response-produced record was still being written")
		default:
		}
		close(sink.release)
		if !r.Done {
			r = <-p
		}
		if !r.Done || !r.Clean {
			t.Errorf("response = %+v, want done and clean", r)
		}
	})
}

func TestFaultedWorkerKeepsServing(t *testing.T) {
	defects := captureDefects(t)
	calls := 0
	entered := make(chan struct{})
	rt := host(Config{Capacity: 1}, map[string]mesh.Handler{"flaky": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		calls++
		if calls == 1 {
			close(entered)
			panic("first call faults")
		}
		return echo(inv, req)
	}})
	client := rt.Client(time.Minute)
	first := client.Dispatch(locator("flaky"), "run", false, bytesArg(nil))
	<-entered
	second := client.Dispatch(locator("flaky"), "run", false, bytesArg([]byte("ok")))
	if r := <-first; !r.Done || !r.Clean || !r.AppResponse.Rejected {
		t.Errorf("faulted invocation got %+v, want done, clean, rejected", r)
	}
	if r := <-second; !r.Done || r.AppResponse.Rejected || string(bytesOf(r)) != "ok" {
		t.Errorf("the invocation after the fault got %+v", r)
	}
	if got := bytes.Count(defects.Bytes(), []byte("internal defect: first call faults")); got != 1 {
		t.Errorf("%d defect reports, want 1:\n%s", got, defects)
	}
}

func TestAllocationComesFromConfigurationThenEnvironment(t *testing.T) {
	t.Setenv(mesh.EntryBudgetEnv, "")
	t.Setenv(mesh.HopLossEnv, "")
	if got, want := Start(Config{}, nil).Allocate(mesh.Envelope{}), (mesh.Allocation{Entry: mesh.DefaultBudget, HopLoss: mesh.DefaultHopLoss}); got != want {
		t.Errorf("allocation without configuration = %+v, want %+v", got, want)
	}
	t.Setenv(mesh.EntryBudgetEnv, "750")
	t.Setenv(mesh.HopLossEnv, "3")
	if got, want := Start(Config{}, nil).Allocate(mesh.Envelope{}), (mesh.Allocation{Entry: 750 * time.Millisecond, HopLoss: 3 * time.Millisecond}); got != want {
		t.Errorf("allocation under the environment = %+v, want %+v", got, want)
	}
	cfg := Config{Budget: time.Second, HopLoss: time.Millisecond}
	if got, want := Start(cfg, nil).Allocate(mesh.Envelope{}), (mesh.Allocation{Entry: time.Second, HopLoss: time.Millisecond}); got != want {
		t.Errorf("allocation under a configuration = %+v, want %+v", got, want)
	}
}

func TestHandlerStopsAtItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const budget = time.Second
		var settled time.Duration
		var inner mesh.Response
		rt := host(Config{HopLoss: 10 * time.Millisecond}, map[string]mesh.Handler{
			"slow": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
				<-inv.Context().Done()
				panic(mesh.Halt{})
			},
			"outer": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
				began := time.Now()
				inner, _ = inv.Start(locator("slow"), "run", false, nil).Settle(context.Background())
				settled = time.Since(began)
				return mesh.AppResponse{}
			},
		})
		began := time.Now()
		r, _ := rt.Client(budget).Start(locator("outer"), "run", false, nil).Settle(context.Background())
		if took := time.Since(began); !r.Done || took >= budget {
			t.Errorf("the entry got %+v after %v, want a completed call inside %v", r, took, budget)
		}
		if want := budget - 2*10*time.Millisecond; !inner.Expired || !inner.Clean || settled != want {
			t.Errorf("the call got %+v after %v, want an expired clean response after %v", inner, settled, want)
		}
	})
}

func TestStoppedHandlerReportsItsCompletedWrites(t *testing.T) {
	for _, tt := range []struct {
		name   string
		writes bool
	}{
		{"stopped before a write", false},
		{"stopped after a completed write", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rt := host(Config{HopLoss: 10 * time.Millisecond}, map[string]mesh.Handler{
					"store": func(*mesh.Invocation, mesh.Request) mesh.AppResponse { return mesh.AppResponse{} },
					"outer": func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
						if tt.writes {
							inv.Start(locator("store"), "write", true, nil).Settle(context.Background())
						}
						<-inv.Context().Done()
						panic(mesh.Halt{})
					},
				})
				r, _ := rt.Client(time.Second).Start(locator("outer"), "run", true, nil).Settle(context.Background())
				if r.Done || r.Clean == tt.writes || r.Expired == tt.writes {
					t.Errorf("got %+v, want an unfinished response with Clean and Expired %t", r, !tt.writes)
				}
			})
		})
	}
}

// gated returns a handler that reports the number it received and then waits for the test.
func gated(entered chan<- byte, gate <-chan struct{}) mesh.Handler {
	return func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		entered <- req.Args[0].([]byte)[0]
		<-gate
		return mesh.AppResponse{}
	}
}

func TestWaitingCallsStartInArrivalOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		entered, gate := make(chan byte, 1), make(chan struct{})
		rt := host(Config{Capacity: 3}, map[string]mesh.Handler{"busy": gated(entered, gate)})
		client := rt.Client(time.Minute)
		var pending []mesh.Pending
		send := func(n byte) {
			pending = append(pending, client.Dispatch(locator("busy"), "run", false, bytesArg([]byte{n})))
			synctest.Wait()
		}
		for n := range byte(3) {
			send(n)
			<-entered
		}
		for n := byte(3); n < 6; n++ {
			send(n)
		}
		for want := byte(3); want < 12; want++ {
			gate <- struct{}{}
			if got := <-entered; got != want {
				t.Fatalf("call %d started, want call %d", got, want)
			}
			if want < 9 {
				send(want + 3)
			}
		}
		close(gate)
		for _, p := range pending {
			if r := <-p; !r.Done {
				t.Errorf("response = %+v, want done", r)
			}
		}
	})
}

func TestStoppedWaitingCallPassesTheSlotOn(t *testing.T) {
	for _, tt := range []struct {
		name string
		stop func(*mesh.Call)
	}{
		{"expired", func(*mesh.Call) { time.Sleep(2 * time.Second) }},
		{"cancelled", (*mesh.Call).Abandon},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				entered, gate := make(chan byte, 1), make(chan struct{})
				rt := host(Config{Capacity: 2}, map[string]mesh.Handler{"busy": gated(entered, gate)})
				client := rt.Client(time.Minute)
				var pending []mesh.Pending
				for n := range byte(2) {
					pending = append(pending, client.Dispatch(locator("busy"), "run", false, bytesArg([]byte{n})))
					<-entered
				}
				stopped := rt.Client(time.Second).Start(locator("busy"), "run", false, bytesArg([]byte{2}))
				synctest.Wait()
				pending = append(pending, client.Dispatch(locator("busy"), "run", false, bytesArg([]byte{3})))
				synctest.Wait()
				tt.stop(stopped)
				if r, _ := stopped.Settle(context.Background()); r.Done || !r.Expired {
					t.Errorf("the stopped call got %+v, want not done and expired", r)
				}
				synctest.Wait()
				gate <- struct{}{}
				if got := <-entered; got != 3 {
					t.Errorf("call %d started, want call 3", got)
				}
				close(gate)
				for _, p := range pending {
					if r := <-p; !r.Done {
						t.Errorf("response = %+v, want done", r)
					}
				}
				synctest.Wait()
				located, _ := rt.Realization().Locate(locator("busy"))
				u := located.(*unit)
				if u.active != 0 || u.waiting.len() != 0 || len(u.jobs) != 0 {
					t.Errorf("idle unit holds %d slots, %d waiting calls, and %d jobs", u.active, u.waiting.len(), len(u.jobs))
				}
			})
		})
	}
}

func TestContendedExpiryLosesNoSlot(t *testing.T) {
	const capacity = 4
	var running, most atomic.Int32
	rt := host(Config{Capacity: capacity, HopLoss: time.Nanosecond}, map[string]mesh.Handler{"busy": func(*mesh.Invocation, mesh.Request) mesh.AppResponse {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(50 * time.Microsecond)
		running.Add(-1)
		return mesh.AppResponse{}
	}})
	located, _ := rt.Realization().Locate(locator("busy"))
	u := located.(*unit)
	var calls sync.WaitGroup
	for i := range 8 {
		calls.Go(func() {
			for k := range 500 {
				attempt := uint64(i*500 + k + 1)
				env := mesh.Envelope{Attempt: attempt, Budget: time.Duration(20+k%200) * time.Microsecond}
				if k%3 == 0 {
					calls.Go(func() { u.Cancel(env) })
				}
				u.Invoke(mesh.Request{Envelope: env})
			}
		})
	}
	calls.Wait()
	if got := most.Load(); got > capacity {
		t.Errorf("%d handlers ran at once, want at most %d", got, capacity)
	}
	if u.active != 0 || u.waiting.len() != 0 || len(u.jobs) != 0 {
		t.Errorf("idle unit holds %d slots, %d waiting calls, and %d jobs", u.active, u.waiting.len(), len(u.jobs))
	}
}

func TestRingKeepsOrderAcrossTheWrap(t *testing.T) {
	var r ring
	jobs := make([]job, 1000)
	next := 0
	for i := range jobs {
		if !r.push(&jobs[i], maxWaiting) {
			t.Fatalf("job %d found no room among %d", i, r.len())
		}
		if r.len() < maxWaiting {
			continue
		}
		if r.push(&job{}, maxWaiting) {
			t.Fatal("a full ring took a job")
		}
		for range 100 {
			if r.pop() != &jobs[next] {
				t.Fatalf("job %d left out of order", next)
			}
			next++
		}
	}
	for ; next < len(jobs); next++ {
		if r.pop() != &jobs[next] {
			t.Fatalf("job %d left out of order", next)
		}
	}
	if r.pop() != nil || r.push(&job{}, 0) {
		t.Error("an empty ring gave a job, or a limit of zero admitted one")
	}
}

func TestContextTellsCancellationFromDeadline(t *testing.T) {
	for _, tt := range []struct {
		name   string
		cancel bool
		want   error
	}{
		{"the caller cancels", true, context.Canceled},
		{"the budget ends", false, context.DeadlineExceeded},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var got error
				rt := host(Config{}, map[string]mesh.Handler{"slow": func(inv *mesh.Invocation, _ mesh.Request) mesh.AppResponse {
					if err := inv.Context().Err(); err != nil {
						t.Errorf("context ended before the handler started: %v", err)
					}
					<-inv.Context().Done()
					got = inv.Context().Err()
					return mesh.AppResponse{}
				}})
				c := rt.Client(time.Second).Start(locator("slow"), "run", false, nil)
				synctest.Wait()
				if tt.cancel {
					c.Abandon()
				} else {
					time.Sleep(time.Second)
				}
				synctest.Wait()
				if got != tt.want {
					t.Errorf("context ended with %v, want %v", got, tt.want)
				}
			})
		})
	}
}

func TestWaitingCallsAreLimited(t *testing.T) {
	for _, tt := range []struct{ configured, want int }{{0, 256 + 255}, {3, 3 + 3}, {1000, 1000 + 255}} {
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			rt := host(Config{Capacity: tt.configured}, map[string]mesh.Handler{"held": func(*mesh.Invocation, mesh.Request) mesh.AppResponse {
				<-release
				return mesh.AppResponse{}
			}})
			u, _ := rt.Realization().Locate(locator("held"))
			var served, declined atomic.Int32
			for i := range tt.want + 10 {
				go func() {
					r := u.Invoke(mesh.Request{Envelope: mesh.Envelope{Attempt: uint64(i + 1), Budget: time.Second}})
					switch {
					case r.Done:
						served.Add(1)
					case r.Clean && !r.Expired:
						declined.Add(1)
					}
				}()
			}
			synctest.Wait()
			if got := declined.Load(); got != 10 {
				t.Errorf("capacity %d declined %d calls at once, want 10", tt.configured, got)
			}
			close(release)
			synctest.Wait()
			if got := served.Load(); int(got) != tt.want {
				t.Errorf("capacity %d served %d calls, want %d", tt.configured, got, tt.want)
			}
		})
	}
}

func TestFaultReleasesTheSlot(t *testing.T) {
	captureDefects(t)
	for name, fault := range map[string]any{"a panic": "fault", "a halt": mesh.Halt{}} {
		rt := host(Config{Capacity: 1}, map[string]mesh.Handler{"faulty": func(*mesh.Invocation, mesh.Request) mesh.AppResponse { panic(fault) }})
		<-rt.Client(time.Second).Dispatch(locator("faulty"), "run", true, nil)
		located, _ := rt.Realization().Locate(locator("faulty"))
		if u := located.(*unit); u.active != 0 || len(u.jobs) != 0 {
			t.Errorf("after %s the unit holds %d slots and %d jobs", name, u.active, len(u.jobs))
		}
	}
}
