package entity

import (
	"slices"
	"testing"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

func TestCreationKeepsIdentifierAfterConflict(t *testing.T) {
	typ := counters(t)
	source, err := typ.create(nil, &counter{Name: "source"})
	if err != nil {
		t.Fatal(err)
	}
	add := func(states []State) ([]any, error) {
		states[0].(*counter).Count++
		states[0].Head().Dirty.Set(0)
		return nil, nil
	}
	made := &Transaction{}
	var ids []rlr.UUId
	out, err := typ.Establish(nil, made, []rlr.UUId{source}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		seen := states[0].(*counter).Count
		id := made.Create(&counter{Name: "copy", Count: seen})
		ids = append(ids, id)
		if len(ids) == 1 {
			if _, err := typ.Transact(nil, []rlr.UUId{source}, counted, rlr.Fields{}, add); err != nil {
				t.Fatal(err)
			}
		}
		return []any{id}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 || ids[0] != ids[1] || out[0] != ids[0] {
		t.Errorf("the executions minted %v and the method returned %v, want one identifier from two executions", ids, out)
	}
	if got := count(t, typ, ids[0]); got != 1 {
		t.Errorf("the created instance holds the count %d, want 1 from the second execution", got)
	}
}

func TestRefusedCreationInMethodStoresNothing(t *testing.T) {
	typ := counters(t)
	if _, err := typ.create(nil, &counter{Name: "taken"}); err != nil {
		t.Fatal(err)
	}
	rows := []struct {
		fact  string
		state *counter
		want  rlr.ErrorTypeID
	}{
		{"a unique value that is taken", &counter{Name: "taken"}, rlr.Duplicate.TypeID()},
		{"a state that breaks the invariant", &counter{Name: "negative", Count: -1}, rlr.Rejected.TypeID()},
	}
	for _, row := range rows {
		made := &Transaction{}
		var id rlr.UUId
		_, err := typ.Establish(nil, made, nil, rlr.Fields{}, rlr.Fields{}, func([]State) ([]any, error) {
			id = made.Create(row.state)
			return nil, nil
		})
		if !raised(err, row.want) {
			t.Errorf("%s: got %v", row.fact, err)
		}
		if _, err := typ.Read(nil, []rlr.UUId{id}, func([]State) ([]any, error) { return nil, nil }); !raised(err, rlr.NotFound.TypeID()) {
			t.Errorf("%s: a read of the instance gave %v, want NotFound!", row.fact, err)
		}
	}
}

// bump commits one more count of a counter as another invocation does.
func bump(t *testing.T, typ *Type, id rlr.UUId) {
	t.Helper()
	_, err := typ.Transact(nil, []rlr.UUId{id}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		states[0].(*counter).Count++
		states[0].Head().Dirty.Set(0)
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLookupAfterForeignCommitExecutesAgain(t *testing.T) {
	typ := counters(t)
	var ids []rlr.UUId
	for _, name := range []string{"a", "b"} {
		id, err := typ.create(nil, &counter{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	x, runs := &Transaction{}, 0
	out, err := typ.Establish(nil, x, ids[:1], counted, rlr.Fields{}, func(states []State) ([]any, error) {
		runs++
		if runs == 1 {
			bump(t, typ, ids[0])
			bump(t, typ, ids[1])
		}
		b, err := x.GetBy("name", "b")
		if err != nil {
			return nil, err
		}
		return []any{states[0].(*counter).Count, x.At(b).(*counter).Count}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if runs != 2 || out[0] != int64(1) || out[1] != int64(1) {
		t.Errorf("%d executions observed the counts %v, want 2 executions and the counts of one moment", runs, out)
	}
}

func TestKeyTakenAfterMissedLookupExecutesAgain(t *testing.T) {
	typ := counters(t)
	source, err := typ.create(nil, &counter{Name: "source"})
	if err != nil {
		t.Fatal(err)
	}
	x, runs := &Transaction{}, 0
	_, err = typ.Establish(nil, x, []rlr.UUId{source}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		runs++
		if _, found := x.FindBy("name", "rival"); !found {
			states[0].(*counter).Count = 7
			states[0].Head().Dirty.Set(0)
		}
		if runs == 1 {
			if _, err := typ.create(nil, &counter{Name: "rival"}); err != nil {
				t.Fatal(err)
			}
		}
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := count(t, typ, source); runs != 2 || got != 0 {
		t.Errorf("%d executions left the count %d, want 2 executions and no change after the key was taken", runs, got)
	}
}

func TestReferenceWithoutInstanceEndsMethod(t *testing.T) {
	typ := counters(t)
	x := &Transaction{}
	_, err := typ.Establish(nil, x, nil, rlr.Fields{}, rlr.Fields{}, func([]State) ([]any, error) {
		x.Create(&counter{Name: "unstored"})
		x.At(rlr.NewUUId())
		t.Error("the body continued after a use of a missing instance")
		return nil, nil
	})
	if !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("got %v, want NotFound!", err)
	}
	if _, err := typ.find(nil, "name", "unstored"); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("the ended method stored its new instance: %v", err)
	}
}

func TestEventsOfTransactionKeepPublicationOrder(t *testing.T) {
	a, b := &change{id: rlr.NewUUId()}, &change{id: rlr.NewUUId()}
	a.events = []store.Publication{{Event: "1", Turn: 1}, {Event: "3", Turn: 3, Key: "k", Keyed: true}}
	b.events = []store.Publication{{Event: "2", Turn: 2, Key: "k", Keyed: true}, {Event: "4", Turn: 4}}
	all := []*change{a, b}
	keyed(all)
	ordered(all)
	var got []string
	for _, c := range all {
		for _, e := range c.events {
			got = append(got, e.Event+" "+e.Key)
		}
	}
	want := []string{"1 " + a.id.String(), "2 k", "3 k", "4 " + b.id.String()}
	if !slices.Equal(got, want) {
		t.Errorf("the events and their keys are %q, want %q", got, want)
	}
}

func TestLookupFindsInstanceThatMethodRekeyed(t *testing.T) {
	typ := counters(t)
	source, err := typ.create(nil, &counter{Name: "old"})
	if err != nil {
		t.Fatal(err)
	}
	x := &Transaction{}
	out, err := typ.Establish(nil, x, []rlr.UUId{source}, rlr.Fields{}, rlr.Fields{}, func(states []State) ([]any, error) {
		states[0].(*counter).Name = "new"
		states[0].Head().Dirty.Set(2)
		id, found := x.FindBy("name", "new")
		return []any{id, found}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if out[0] != source || out[1] != true {
		t.Errorf("the first lookup of the new name gave %v, want the instance that the method renamed", out)
	}
}

// archive archives a counter as another invocation does.
func archive(t *testing.T, typ *Type, id rlr.UUId) {
	t.Helper()
	_, err := typ.Transact(nil, []rlr.UUId{id}, rlr.Fields{}, rlr.Fields{}, func(states []State) ([]any, error) {
		states[0].Head().Life = archived
		states[0].Head().Dirty.Set(1)
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMissAfterForeignCommitExecutesAgain(t *testing.T) {
	rows := []struct {
		fact string
		miss func(x *Transaction, id rlr.UUId, name string) error
	}{
		{"a use of an archived instance", func(x *Transaction, id rlr.UUId, _ string) error { x.At(id); return nil }},
		{"a lookup of a released name", func(x *Transaction, _ rlr.UUId, name string) error { _, err := x.GetBy("name", name); return err }},
	}
	for _, row := range rows {
		typ := counters(t)
		var ids []rlr.UUId
		for _, name := range []string{"source", "first", "second"} {
			id, err := typ.create(nil, &counter{Name: name})
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		x, runs := &Transaction{}, 0
		_, err := typ.Establish(nil, x, ids[:1], counted, rlr.Fields{}, func(states []State) ([]any, error) {
			runs++
			target, name := ids[1], "first"
			if states[0].(*counter).Count > 0 {
				target, name = ids[2], "second"
			}
			if runs == 1 {
				bump(t, typ, ids[0])
				archive(t, typ, ids[1])
			}
			return nil, row.miss(x, target, name)
		})
		if err != nil || runs != 2 {
			t.Errorf("%s: %d executions ended with %v, want 2 executions and no error", row.fact, runs, err)
		}
	}
}

// recorder is an event log that keeps the events that transactions append.
type recorder struct {
	quiet
	events []store.Publication
}

func (r *recorder) Append(_ *store.Tx, e store.Publication) (int64, error) {
	r.events = append(r.events, e)
	return 0, nil
}

func TestEventWithoutInstanceNeedsDeclaredKey(t *testing.T) {
	rows := []struct {
		fact  string
		event string
		want  int
	}{
		{"an event with a declared key", `{"stream":"s","event":"e","key":"k","keyed":true,"payload":null}`, 1},
		{"an event without a key", `{"stream":"s","event":"e","payload":null}`, 0},
	}
	for _, row := range rows {
		typ, log := counters(t), &recorder{}
		typ.log = log
		x := &Transaction{}
		_, err := typ.Establish(nil, x, nil, rlr.Fields{}, rlr.Fields{}, func([]State) ([]any, error) {
			x.FindBy("name", "absent")
			x.Publish(row.event)
			return nil, nil
		})
		if (err == nil) != (row.want == 1) || len(log.events) != row.want {
			t.Errorf("%s: the method ended with %v and %d accepted events, want %d", row.fact, err, len(log.events), row.want)
		}
		if row.want == 0 && !raised(err, rlr.Rejected.TypeID()) {
			t.Errorf("%s: got %v, want Rejected!", row.fact, err)
		}
	}
}
