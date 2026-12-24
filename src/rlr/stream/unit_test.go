// This file tests the unit of a stream over a store in a temporary file: the
// publication, the delayed and the recurring publication, the cancellation, the
// rewind, and the lag that its operations serve, the text of an event and of a
// cancellation of an entity method, and the activation of the consumers of a
// program.
package stream

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// placed is the unit of a stream with the event Placed.
func placed() *Unit {
	decode := func(in *rlr.Tokens) (any, error) { return rlr.DecodeString(in) }
	return New(Spec{Name: "orders.Orders", Events: []Event{
		{Name: "Placed", Key: "number", Decode: decode, Whole: func(v any) any { return "whole " + v.(string) }},
		{Name: "Paid", Decode: decode, Whole: func(v any) any { return "whole " + v.(string) }},
	}})
}

// operation returns the method of a unit with a name.
func operation(t *testing.T, u *Unit, name string) rlr.Method {
	t.Helper()
	ops := u.Operations()
	i := slices.IndexFunc(ops, func(m rlr.Method) bool { return m.Name == name })
	if i < 0 {
		t.Fatalf("the unit has no operation %s", name)
	}
	return ops[i]
}

func TestEntityEventTextHoldsStreamKeyPayload(t *testing.T) {
	u := placed()
	var e store.Publication
	if err := json.Unmarshal([]byte(u.Encode("Paid", "p")), &e); err != nil {
		t.Fatal(err)
	}
	if e.Stream != "orders.Orders" || e.Event != "Paid" || e.Keyed || string(e.Payload) != `"p"` {
		t.Errorf("the publication is %+v, want the event Paid of orders.Orders with the payload \"p\" and no key", e)
	}
	if _, err := u.envelope("Placed", "p"); err == nil {
		t.Error("a payload without the member of the ordering key has an envelope, want an error")
	}
	if _, err := u.envelope("Shipped", "p"); err == nil || !strings.Contains(err.Error(), "Shipped") {
		t.Errorf("an event that the stream does not declare has the error %v, want one that states the event", err)
	}
}

func TestConsumersGetEventValueAndOwnID(t *testing.T) {
	_, l := open(t, filepath.Join(t.TempDir(), "u.db"))
	u := placed()
	u.Open(l)
	var mu sync.Mutex
	var got []string
	started := false
	app := &rlr.Application{Started: func(rlr.Activate) { started = true }}
	l.React(app, []Consumer{
		{Name: "app.Desk.paid", Locator: rlr.Locator{Unit: "desk"}, Method: "paid", Stream: u, Event: "Paid"},
		{Name: "app.Desk.every", Locator: rlr.Locator{Unit: "desk"}, Method: "every", Mutates: true, Stream: u},
	})
	if !l.Consumed("orders.Orders") {
		t.Error("the log does not record the stream of the consumers as consumed")
	}
	app.Started(func(dst rlr.Locator, method string, mutates bool, args []any, _ time.Duration) (string, rlr.Category) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, dst.Unit+"."+method+" "+args[0].(string))
		if mutates != (method == "every") {
			t.Errorf("the activation of %s can mutate: %t", method, mutates)
		}
		return "", 0
	})
	if !started {
		t.Error("the consumers replace the start function of the application, want it to run before them")
	}
	if _, err := operation(t, u, PublishOperation).Invoke(nil, []any{"Paid", "p"}); err != nil {
		t.Fatal(err)
	}
	l.Settle()
	lag := func(consumer string) int64 {
		out, err := operation(t, u, LagOperation).Invoke(nil, []any{consumer})
		if err != nil {
			t.Fatal(err)
		}
		return out[0].(int64)
	}
	if a, b := lag("app.Desk.paid"), lag("app.Desk.every"); a != 0 || b != 0 {
		t.Errorf("the lags after settlement are %d and %d, want 0 and 0", a, b)
	}
	if _, err := operation(t, u, RewindOperation).Invoke(nil, []any{"app.Desk.paid"}); err != nil {
		t.Fatal(err)
	}
	l.Settle()
	slices.Sort(got)
	if want := []string{"desk.every whole p", "desk.paid p", "desk.paid p"}; !slices.Equal(got, want) {
		t.Errorf("the activations are %q, want %q", got, want)
	}
	if _, err := operation(t, u, PublishOperation).Invoke(nil, []any{"Shipped", "p"}); err == nil {
		t.Error("the publication of an event that the stream does not declare returns no error")
	}
}

func TestTimersFireAfterConsumersStart(t *testing.T) {
	clock := install(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "u.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	app := &rlr.Application{}
	l, err := Bind(st, app)
	if err != nil {
		t.Fatal(err)
	}
	u := placed()
	u.Open(l)
	if err := l.Publish(context.Background(), store.Publication{Stream: "orders.Orders", Event: "Paid", Payload: json.RawMessage(`"p"`), After: int64(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	clock.set(clock.now().Add(2 * time.Hour))
	l.React(app, []Consumer{{Name: "app.Desk.paid", Locator: rlr.Locator{Unit: "desk"}, Method: "paid", Stream: u, Event: "Paid"}})
	l.Dispatch(app)
	time.Sleep(4 * Tick)
	if end, err := st.End(context.Background()); err != nil || end != 0 {
		t.Fatalf("the log ends at %d (%v) before the application starts, want no fired timer", end, err)
	}
	received := make(chan any, 1)
	app.Started(func(_ rlr.Locator, _ string, _ bool, args []any, _ time.Duration) (string, rlr.Category) {
		received <- args[0]
		return "", 0
	})
	select {
	case got := <-received:
		if got != "p" {
			t.Errorf("the consumer received %v, want p", got)
		}
	case <-time.After(10 * time.Second):
		t.Error("a new consumer did not receive the event of a timer that was due before the application started")
	}
	l.Settle()
}

// order returns the value of the event Placed with a number as its ordering key.
func order(number int64) rlr.StructValue {
	return rlr.StructValue{Name: "Placed", Fields: []rlr.Field{{Name: "number", Value: number}}}
}

// span returns the Duration of a count of nanoseconds.
func span(d time.Duration) rlr.Duration { return rlr.DurationFromBits(int64(d) << 1) }

func TestEntityTimerTextsHoldDelayPeriodOrKey(t *testing.T) {
	u := placed()
	rows := []struct {
		fact, text string
		want       store.Publication
	}{
		{"a delayed event", u.EncodeAfter("Placed", order(7), span(time.Hour)), store.Publication{Stream: "orders.Orders", Event: "Placed", Key: "7", Keyed: true, Payload: json.RawMessage(`{"number":7}`), After: int64(time.Hour)}},
		{"a recurring event", u.EncodeEvery("Placed", order(7), span(time.Minute)), store.Publication{Stream: "orders.Orders", Event: "Placed", Key: "7", Keyed: true, Payload: json.RawMessage(`{"number":7}`), Every: int64(time.Minute)}},
		{"a cancellation with an integer key", u.EncodeCancel("Placed", int64(7)), store.Publication{Stream: "orders.Orders", Event: "Placed", Key: "7", Keyed: true, Payload: json.RawMessage("null"), Cancel: true}},
		{"a cancellation with a text key", u.EncodeCancel("Placed", "a\"b"), store.Publication{Stream: "orders.Orders", Event: "Placed", Key: "a\"b", Keyed: true, Payload: json.RawMessage("null"), Cancel: true}},
	}
	for _, r := range rows {
		var got store.Publication
		if err := json.Unmarshal([]byte(r.text), &got); err != nil {
			t.Fatalf("%s: %v", r.fact, err)
		}
		if got.Stream != r.want.Stream || got.Event != r.want.Event || got.Key != r.want.Key || got.Keyed != r.want.Keyed || string(got.Payload) != string(r.want.Payload) || got.After != r.want.After || got.Every != r.want.Every || got.Cancel != r.want.Cancel {
			t.Errorf("%s: the publication is %+v, want %+v", r.fact, got, r.want)
		}
	}
}

func TestStreamOperationsScheduleAndCancel(t *testing.T) {
	clock := install(t)
	st, l := open(t, filepath.Join(t.TempDir(), "u.db"))
	u := placed()
	u.Open(l)
	invoke := func(name string, args ...any) {
		t.Helper()
		if _, err := operation(t, u, name).Invoke(nil, args); err != nil {
			t.Fatal(err)
		}
	}
	numbers := func() []string {
		t.Helper()
		events, err := st.Events(context.Background(), 0, "orders.Orders", "", 100)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range events {
			out = append(out, e.Payload)
		}
		return out
	}
	invoke(AfterOperation, "Placed", order(1), span(time.Hour))
	invoke(AfterOperation, "Placed", order(2), span(time.Hour))
	invoke(EveryOperation, "Placed", order(3), span(time.Hour))
	invoke(EveryOperation, "Placed", order(4), span(time.Hour))
	invoke(CancelOperation, "Placed", int64(2))
	invoke(CancelOperation, "Placed", int64(4))
	l.Settle()
	if got := numbers(); len(got) != 0 {
		t.Fatalf("the events before the due time are %v, want none", got)
	}
	clock.set(clock.now().Add(90 * time.Minute))
	l.Settle()
	clock.set(clock.now().Add(time.Hour))
	l.Settle()
	if got, want := numbers(), []string{`{"number":1}`, `{"number":3}`, `{"number":3}`}; !slices.Equal(got, want) {
		t.Errorf("the events after two periods are %v, want %v", got, want)
	}
}
