// This file tests the event log and its consumers over a store in a temporary file.
package stream

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// file returns the path of a new database file, or an empty path for a runtime that has no database.
func file(t *testing.T) string {
	if rlr.Ephemeral {
		return ""
	}
	return filepath.Join(t.TempDir(), "program.db")
}

// reopened returns the path of a new database file for a test that opens it twice, and skips the test without a database.
func reopened(t *testing.T) string {
	t.Helper()
	if rlr.Ephemeral {
		t.Skip("reads the data of an earlier store")
	}
	return file(t)
}

// open opens the store at a path and its event log.
func open(t *testing.T, path string) (*store.Store, *Log) {
	t.Helper()
	st, err := store.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	l, err := Open(st)
	if err != nil {
		t.Fatal(err)
	}
	l.Pause = time.Millisecond
	go l.dispatch()
	return st, l
}

// publish accepts one event whose payload is a number, with one ordering key for every event.
func publish(t *testing.T, l *Log, stream, event string, n int) {
	t.Helper()
	payload, _ := json.Marshal(n)
	if err := l.Publish(context.Background(), store.Publication{Stream: stream, Event: event, Key: "k", Keyed: true, Payload: payload}); err != nil {
		t.Fatal(err)
	}
}

// seen records the payloads that a consumer was activated with.
type seen struct {
	mu       sync.Mutex
	payloads []string
}

func (s *seen) record(e store.Event) {
	s.mu.Lock()
	s.payloads = append(s.payloads, e.Event+e.Payload)
	s.mu.Unlock()
}

func (s *seen) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.payloads...)
}

func TestConsumerGetsEventsOnceInOrder(t *testing.T) {
	_, l := open(t, file(t))
	var all, placed seen
	if err := l.Consume("all", "orders", "", func(e store.Event) (string, bool) { all.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	if err := l.Consume("placed", "orders", "Placed", func(e store.Event) (string, bool) { placed.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	var publishers sync.WaitGroup
	for range 4 {
		publishers.Go(func() {
			for i := range 25 {
				publish(t, l, "other", "Placed", i)
			}
		})
	}
	for i := range 20 {
		publish(t, l, "orders", "Placed", i)
		publish(t, l, "orders", "Paid", i)
	}
	publishers.Wait()
	l.Settle()
	var wantAll, wantPlaced []string
	for i := range 20 {
		n, _ := json.Marshal(i)
		wantAll = append(wantAll, "Placed"+string(n), "Paid"+string(n))
		wantPlaced = append(wantPlaced, "Placed"+string(n))
	}
	if got := all.list(); !slices.Equal(got, wantAll) {
		t.Errorf("the consumer of the stream received %v, want %v", got, wantAll)
	}
	if got := placed.list(); !slices.Equal(got, wantPlaced) {
		t.Errorf("the consumer of one event received %v, want %v", got, wantPlaced)
	}
}

func TestConsumerRestartResumesNewStartsAtEnd(t *testing.T) {
	path := reopened(t)
	st, l := open(t, path)
	var first seen
	if err := l.Consume("old", "orders", "", func(e store.Event) (string, bool) { first.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	publish(t, l, "orders", "Placed", 1)
	l.Settle()
	st.Close()

	st, l = open(t, path)
	publish(t, l, "orders", "Placed", 2)
	var resumed, added seen
	if err := l.Consume("old", "orders", "", func(e store.Event) (string, bool) { resumed.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	if err := l.Consume("new", "orders", "", func(e store.Event) (string, bool) { added.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	publish(t, l, "orders", "Placed", 3)
	l.Settle()
	if got, want := first.list(), []string{"Placed1"}; !slices.Equal(got, want) {
		t.Errorf("the first run received %v, want %v", got, want)
	}
	if got, want := resumed.list(), []string{"Placed2", "Placed3"}; !slices.Equal(got, want) {
		t.Errorf("the restarted consumer received %v, want %v", got, want)
	}
	if got, want := added.list(), []string{"Placed3"}; !slices.Equal(got, want) {
		t.Errorf("the new consumer received %v, want %v", got, want)
	}
	if progress, found, err := st.Position(context.Background(), "old"); err != nil || !found || progress.Position != 3 {
		t.Errorf("the stored position is %d, %t, %v, want 3", progress.Position, found, err)
	}
}

func TestRejectAbandonSettleAndAdvance(t *testing.T) {
	st, l := open(t, file(t))
	var good seen
	attempted := map[int64]int{}
	var mu sync.Mutex
	failing := func(e store.Event) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		attempted[e.Position]++
		switch e.Payload {
		case "1":
			return "Bad!", false
		case "2":
			return "Unavailable!", true
		}
		return "", false
	}
	if err := l.Consume("failing", "orders", "", failing); err != nil {
		t.Fatal(err)
	}
	if err := l.Consume("good", "orders", "", func(e store.Event) (string, bool) { good.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		publish(t, l, "orders", "Placed", i)
	}
	l.Settle()
	if got, want := good.list(), []string{"Placed1", "Placed2", "Placed3", "Placed4"}; !slices.Equal(got, want) {
		t.Errorf("the other consumer received %v, want %v", got, want)
	}
	if attempted[1] != 1 || attempted[2] != 1 || attempted[3] != 1 || attempted[4] != 1 {
		t.Errorf("the executions per position are %v, want one for each event", attempted)
	}
	positions, failures, err := st.Quarantined(context.Background(), "failing")
	if err != nil || !slices.Equal(positions, []int64{1, 2}) || failures[0] != "Bad!" || failures[1] != "abandoned: Unavailable!" {
		t.Errorf("the quarantine holds %v with %v, %v, want the rejected and the abandoned event", positions, failures, err)
	}
	if progress, _, _ := st.Position(context.Background(), "failing"); progress.Position != 4 {
		t.Errorf("the stored position is %d, want 4", progress.Position)
	}
}

// keyed accepts one event with an ordering key whose payload is a number.
func keyed(t *testing.T, l *Log, key string, n int) {
	t.Helper()
	payload, _ := json.Marshal(n)
	if err := l.Publish(context.Background(), store.Publication{Stream: "orders", Event: "Placed", Key: key, Keyed: true, Payload: payload}); err != nil {
		t.Error(err)
	}
}

func TestKeyEventsActivateInOrderOneByOne(t *testing.T) {
	_, l := open(t, file(t))
	l.Window = 16
	const each = 30
	keys := []string{"", "k1", "k2", "k3", "k4", "k5"}
	var mu sync.Mutex
	active := map[string]bool{}
	got := map[string][]string{}
	overlap := false
	random := rand.New(rand.NewPCG(1, 2))
	activate := func(e store.Event) (string, bool) {
		mu.Lock()
		if active[e.Key] {
			t.Errorf("two activations of the key %q execute at the same time", e.Key)
		}
		active[e.Key] = true
		overlap = overlap || len(active) > 1
		fail := random.IntN(4) == 0
		reject := !fail && random.IntN(10) == 0
		pause := time.Duration(random.IntN(2000)) * time.Microsecond
		mu.Unlock()
		time.Sleep(pause)
		mu.Lock()
		defer mu.Unlock()
		delete(active, e.Key)
		got[e.Key] = append(got[e.Key], e.Payload)
		switch {
		case fail:
			return "Unavailable!", true
		case reject:
			return "Bad!", false
		}
		return "", false
	}
	if err := l.Consume("c", "orders", "", activate); err != nil {
		t.Fatal(err)
	}
	var publishers sync.WaitGroup
	for _, key := range keys {
		publishers.Go(func() {
			for i := range each {
				keyed(t, l, key, i)
			}
		})
	}
	publishers.Wait()
	l.Settle()
	for _, key := range keys {
		var want []string
		for i := range each {
			want = append(want, fmt.Sprint(i))
		}
		if !slices.Equal(got[key], want) {
			t.Errorf("the key %q was settled in the order %v", key, got[key])
		}
	}
	if !overlap {
		t.Error("no two keys had activations at the same time")
	}
	if progress, _, _ := l.st.Position(context.Background(), "c"); progress.Position != int64(len(keys)*each) || len(progress.Settled) != 0 {
		t.Errorf("the stored progress is %+v, want the position %d without settled positions above it", progress, len(keys)*each)
	}
}

func TestFullQuarantineDropsEvent(t *testing.T) {
	st, l := open(t, file(t))
	l.Quarantine = 2
	if err := l.Consume("c", "orders", "", func(store.Event) (string, bool) { return "Bad!", false }); err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		keyed(t, l, "a", i)
	}
	l.Settle()
	positions, _, err := st.Quarantined(context.Background(), "c")
	if err != nil || !slices.Equal(positions, []int64{1, 2}) {
		t.Errorf("the quarantine holds %v, %v, want the first two events", positions, err)
	}
	if progress, _, _ := st.Position(context.Background(), "c"); progress.Position != 5 {
		t.Errorf("the stored position is %d, want 5", progress.Position)
	}
}

func TestInterruptedActivationIsAbandonedAfterRestart(t *testing.T) {
	st, l := open(t, file(t))
	began, settled, hold := make(chan struct{}), make(chan struct{}), make(chan struct{})
	if err := l.Consume("c", "orders", "", func(e store.Event) (string, bool) {
		if e.Key == "a" {
			close(began)
			<-hold
		}
		close(settled)
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	keyed(t, l, "a", 0)
	keyed(t, l, "b", 1)
	keyed(t, l, "a", 2)
	<-began
	<-settled
	ctx := context.Background()
	for {
		progress, _, err := st.Position(ctx, "c")
		if err != nil {
			t.Fatal(err)
		}
		if slices.Equal(progress.Settled, []int64{2}) && progress.Position == 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	restarted, err := Open(st)
	if err != nil {
		t.Fatal(err)
	}
	var again seen
	if err := restarted.Consume("c", "orders", "", func(e store.Event) (string, bool) { again.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	restarted.Settle()
	if got, want := again.list(), []string{"Placed2"}; !slices.Equal(got, want) {
		t.Errorf("the restarted consumer received %v, want %v, because the first event had started and the second was settled", got, want)
	}
	positions, failures, err := st.Quarantined(ctx, "c")
	if err != nil || !slices.Equal(positions, []int64{1}) || failures[0] != "abandoned: "+interrupted {
		t.Errorf("the quarantine holds %v with %v, %v, want the interrupted event at position 1", positions, failures, err)
	}
	if started, err := st.Interrupted(ctx, "c"); err != nil || len(started) != 0 {
		t.Errorf("the store holds the started activations %v, %v, want none after the restart", started, err)
	}
}

func TestRewindReactivatesRetainedEvents(t *testing.T) {
	_, l := open(t, file(t))
	ctx := context.Background()
	var got seen
	release := make(chan struct{})
	if err := l.Consume("c", "orders", "", func(e store.Event) (string, bool) { <-release; got.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		keyed(t, l, "a", i)
	}
	if lag, err := l.Lag(ctx, "c"); err != nil || lag != 3 {
		t.Errorf("the lag is %d, %v, want 3", lag, err)
	}
	close(release)
	l.Settle()
	if lag, err := l.Lag(ctx, "c"); err != nil || lag != 0 {
		t.Errorf("the lag after settlement is %d, %v, want 0", lag, err)
	}
	if err := l.Rewind(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	l.Settle()
	if got, want := got.list(), []string{"Placed0", "Placed1", "Placed2", "Placed0", "Placed1", "Placed2"}; !slices.Equal(got, want) {
		t.Errorf("the consumer received %v, want %v", got, want)
	}
}

func TestRetentionTrimsAndReportsGap(t *testing.T) {
	_, l := open(t, file(t))
	l.Retention, l.Window = 2, 1
	var got seen
	started, release := make(chan struct{}, 8), make(chan struct{})
	if err := l.Consume("c", "orders", "", func(e store.Event) (string, bool) {
		started <- struct{}{}
		<-release
		got.record(e)
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	keyed(t, l, "a", 0)
	<-started
	for i := 1; i < 6; i++ {
		keyed(t, l, "a", i)
	}
	for l.Gaps("c") != 3 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	l.Settle()
	if got, want := got.list(), []string{"Placed0", "Placed4", "Placed5"}; !slices.Equal(got, want) {
		t.Errorf("the consumer received %v, want %v", got, want)
	}
	if err := l.Rewind(context.Background(), "c"); err != nil {
		t.Fatal(err)
	}
	l.Settle()
	if got, want := got.list()[3:], []string{"Placed4", "Placed5"}; !slices.Equal(got, want) {
		t.Errorf("the rewound consumer received %v, want the retained events %v", got, want)
	}
}

func TestRetentionKeepsReadEvents(t *testing.T) {
	st, l := open(t, file(t))
	hold := make(chan struct{})
	t.Cleanup(func() { close(hold) })
	if err := l.Consume("c", "orders", "", func(store.Event) (string, bool) { <-hold; return "", false }); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		keyed(t, l, "a", i)
	}
	await := func(reached func() bool) {
		for {
			l.mu.Lock()
			done := reached()
			l.mu.Unlock()
			if done {
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	await(func() bool { return l.find("c").cursor == 10 })
	l.mu.Lock()
	l.Retention = 3
	l.mu.Unlock()
	keyed(t, l, "a", 10)
	await(func() bool { return l.cut["orders"] == 8 })
	restarted, err := Open(st)
	if err != nil {
		t.Fatal(err)
	}
	var again seen
	if err := restarted.Consume("c", "orders", "", func(e store.Event) (string, bool) { again.record(e); return "", false }); err != nil {
		t.Fatal(err)
	}
	restarted.Settle()
	want := []string{"Placed1", "Placed2", "Placed3", "Placed4", "Placed5", "Placed6", "Placed7", "Placed8", "Placed9", "Placed10"}
	if got := again.list(); !slices.Equal(got, want) {
		t.Errorf("the restarted consumer received %v, want %v, because the first consumer had read them and settled none", got, want)
	}
	if gaps := l.Gaps("c") + restarted.Gaps("c"); gaps != 0 {
		t.Errorf("the consumer has %d retention gaps, want 0", gaps)
	}
}

func TestActivationHostFaultAdvances(t *testing.T) {
	st, l := open(t, file(t))
	var got seen
	if err := l.Consume("c", "orders", "", func(e store.Event) (string, bool) {
		if e.Key == "bad" {
			panic("a host fault in a consumer")
		}
		got.record(e)
		return "", false
	}); err != nil {
		t.Fatal(err)
	}
	keyed(t, l, "bad", 0)
	keyed(t, l, "good", 1)
	l.Settle()
	if got, want := got.list(), []string{"Placed1"}; !slices.Equal(got, want) {
		t.Errorf("the consumer completed %v, want %v", got, want)
	}
	_, failures, err := st.Quarantined(context.Background(), "c")
	if err != nil || !slices.Equal(failures, []string{"abandoned: internal defect"}) {
		t.Errorf("the quarantine holds %v, %v, want the abandoned event", failures, err)
	}
}

// virtual is a clock that a test sets.
type virtual struct {
	mu sync.Mutex
	at time.Time
}

func (v *virtual) now() time.Time {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.at
}

func (v *virtual) set(at time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.at = at
}

var testClock = &virtual{}

// init installs the virtual clock once, before any dispatcher reads the clock of the runtime.
func init() { rlr.Install(testClock.now, rand.Uint64) }

// install sets the virtual clock of the test binary to a fixed instant for one test.
func install(t *testing.T) *virtual {
	t.Helper()
	testClock.set(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))
	return testClock
}

// later schedules one event whose payload is a number after a delay, with an ordering key.
func later(t *testing.T, l *Log, n int, key string, after time.Duration) {
	t.Helper()
	payload, _ := json.Marshal(n)
	e := store.Publication{Stream: "s", Event: "Due", Key: key, Keyed: true, Payload: payload, After: int64(after)}
	if err := l.Publish(context.Background(), e); err != nil {
		t.Fatal(err)
	}
}

// accepted returns the payloads of the events of the stream s in the order of their positions.
func accepted(t *testing.T, st *store.Store) []string {
	t.Helper()
	events, err := st.Events(context.Background(), 0, "s", "", 10000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range events {
		out = append(out, e.Payload)
	}
	return out
}

func TestTimerFiresOnceWhenDue(t *testing.T) {
	clock := install(t)
	st, l := open(t, file(t))
	later(t, l, 1, "a", time.Hour)
	l.Settle()
	if got := accepted(t, st); len(got) != 0 {
		t.Fatalf("events before the due time: %v", got)
	}
	clock.set(clock.now().Add(time.Hour))
	l.Settle()
	l.Settle()
	clock.set(clock.now().Add(2 * time.Hour))
	l.Settle()
	if got := accepted(t, st); !slices.Equal(got, []string{"1"}) {
		t.Fatalf("events after the due time: %v, want one event", got)
	}
}

func TestTimerDueWhileClosedFiresOnOpen(t *testing.T) {
	clock := install(t)
	path := reopened(t)
	st, err := store.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Open(st)
	if err != nil {
		t.Fatal(err)
	}
	later(t, l, 7, "a", time.Hour)
	st.Close()
	clock.set(clock.now().Add(3 * time.Hour))
	st, l = open(t, path)
	l.Settle()
	if got := accepted(t, st); !slices.Equal(got, []string{"7"}) {
		t.Fatalf("events after the store opened again: %v, want the one due event", got)
	}
}

func TestCancelWithdrawsKeyTimers(t *testing.T) {
	clock := install(t)
	st, l := open(t, file(t))
	later(t, l, 1, "a", time.Hour)
	later(t, l, 2, "b", time.Hour)
	later(t, l, 3, "a", 2*time.Hour)
	if err := l.Publish(context.Background(), store.Publication{Stream: "s", Event: "Due", Key: "a", Cancel: true}); err != nil {
		t.Fatal(err)
	}
	later(t, l, 4, "a", time.Hour)
	clock.set(clock.now().Add(5 * time.Hour))
	l.Settle()
	if got := accepted(t, st); !slices.Equal(got, []string{"2", "4"}) {
		t.Fatalf("events = %v, want the timer of the other key and the timer scheduled after the cancellation", got)
	}
}

func TestSimultaneousTimersFireInOrder(t *testing.T) {
	clock := install(t)
	st, l := open(t, file(t))
	var want []string
	for n := range 300 {
		later(t, l, n, fmt.Sprint(n%7), time.Minute)
		want = append(want, fmt.Sprint(n))
	}
	clock.set(clock.now().Add(time.Minute))
	l.Settle()
	if got := accepted(t, st); !slices.Equal(got, want) {
		t.Fatalf("%d events, want %d in the order of scheduling: %v", len(got), len(want), got)
	}
}

func TestCancelVersusFireOneWins(t *testing.T) {
	clock := install(t)
	st, l := open(t, file(t))
	const timers = 200
	for n := range timers {
		later(t, l, n, fmt.Sprint(n), time.Minute)
	}
	clock.set(clock.now().Add(time.Minute))
	var wg sync.WaitGroup
	for n := range timers {
		wg.Go(func() {
			if err := l.Publish(context.Background(), store.Publication{Stream: "s", Event: "Due", Key: fmt.Sprint(n), Cancel: true}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	l.Settle()
	fired := accepted(t, st)
	slices.Sort(fired)
	if len(slices.Compact(slices.Clone(fired))) != len(fired) {
		t.Fatalf("a timer fired twice: %v", fired)
	}
	pending, err := st.Due(context.Background(), clock.now().Add(time.Hour).UnixNano(), timers)
	if err != nil || len(pending) != 0 {
		t.Fatalf("pending timers after the cancellations and the firing: %v, %v", pending, err)
	}
	t.Logf("%d of %d timers fired before their cancellation", len(fired), timers)
}

// recurring schedules one event whose payload is a number once per period, with an ordering key.
func recurring(t *testing.T, l *Log, n int, key string, every time.Duration) {
	t.Helper()
	payload, _ := json.Marshal(n)
	e := store.Publication{Stream: "s", Event: "Due", Key: key, Keyed: true, Payload: payload, Every: int64(every)}
	if err := l.Publish(context.Background(), e); err != nil {
		t.Fatal(err)
	}
}

func TestRecurringTimerFiresPerPeriod(t *testing.T) {
	clock := install(t)
	st, l := open(t, file(t))
	recurring(t, l, 7, "a", time.Hour)
	l.Settle()
	if got := accepted(t, st); len(got) != 0 {
		t.Fatalf("events before the first period ended: %v", got)
	}
	for range 3 {
		clock.set(clock.now().Add(time.Hour))
		l.Settle()
		l.Settle()
	}
	if got := accepted(t, st); !slices.Equal(got, []string{"7", "7", "7"}) {
		t.Fatalf("events after three periods: %v, want three events", got)
	}
	if err := l.Publish(context.Background(), store.Publication{Stream: "s", Event: "Due", Key: "a", Cancel: true}); err != nil {
		t.Fatal(err)
	}
	clock.set(clock.now().Add(5 * time.Hour))
	l.Settle()
	if got := accepted(t, st); len(got) != 3 {
		t.Fatalf("events after the cancellation: %v, want three events", got)
	}
}

func TestClosedPeriodsProduceOneEvent(t *testing.T) {
	clock := install(t)
	path := reopened(t)
	st, err := store.Open(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := Open(st)
	if err != nil {
		t.Fatal(err)
	}
	recurring(t, l, 7, "a", time.Hour)
	start := clock.now()
	st.Close()
	clock.set(start.Add(5*time.Hour + 30*time.Minute))
	st, l = open(t, path)
	l.Settle()
	if got := accepted(t, st); !slices.Equal(got, []string{"7"}) {
		t.Fatalf("events after five periods with the store closed: %v, want one event", got)
	}
	clock.set(start.Add(5*time.Hour + 59*time.Minute))
	l.Settle()
	if got := accepted(t, st); len(got) != 1 {
		t.Fatalf("events before the sixth period ended: %v, want one event", got)
	}
	clock.set(start.Add(6 * time.Hour))
	l.Settle()
	if got := accepted(t, st); len(got) != 2 {
		t.Fatalf("events after the sixth period ended: %v, want two events", got)
	}
}

func TestUnknownOutcomeLosesNoEvent(t *testing.T) {
	st, l := open(t, file(t))
	got := make(chan string, 4)
	if err := l.Consume("all", "orders", "", func(e store.Event) (string, bool) { got <- e.Payload; return "", false }); err != nil {
		t.Fatal(err)
	}
	next := func(want string) {
		t.Helper()
		select {
		case payload := <-got:
			if payload != want {
				t.Fatalf("got the event %s, want %s", payload, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the event %s did not reach the consumer", want)
		}
	}
	l.Unknown()
	publish(t, l, "orders", "Placed", 1)
	next("1")
	err := st.Commit(context.Background(), func(tx *store.Tx) error {
		_, err := l.Append(tx, store.Publication{Stream: "orders", Event: "Placed", Payload: []byte("2")})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	l.Unknown()
	next("2")
}
