package entity

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"sync"
	"testing"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const accounts = "Account"

// open returns a store in memory with the table of accounts.
func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Define(accounts, []store.Column{{Name: store.State, Type: "TEXT"}}); err != nil {
		t.Fatal(err)
	}
	return st
}

// ledger is a store in memory with the table of accounts, its copy in memory, and the member order.
type ledger struct {
	t   *testing.T
	st  *store.Store
	in  *instances
	lay *layout
}

// held returns the ledger of accounts with the given fields, each of which holds an integer of 64 bits.
func held(t *testing.T, fields ...string) *ledger {
	t.Helper()
	names := append([]string{"life_"}, fields...)
	slices.Sort(names)
	lay := &layout{widths: make([]uint8, len(names)), columns: []string{store.State}}
	for k, name := range names {
		lay.names = append(lay.names, strconv.Quote(name)+":")
		if name == "life_" {
			lay.life = k
		} else {
			lay.widths[k] = 64
		}
	}
	st := open(t)
	return &ledger{t: t, st: st, in: newInstances(st, accounts, lay), lay: lay}
}

// set returns the set of the indexes of the given fields.
func (l *ledger) set(fields ...string) *rlr.Fields {
	var out rlr.Fields
	for _, f := range fields {
		out.Set(slices.Index(l.lay.names, strconv.Quote(f)+":"))
	}
	return &out
}

// insert stores an account with a state and returns its identifier.
func (l *ledger) insert(state string) rlr.UUId {
	l.t.Helper()
	id := rlr.NewUUId()
	err := l.st.Commit(context.Background(), func(tx *store.Tx) error {
		return tx.Insert(accounts, id.String(), []string{store.State}, []any{state})
	})
	if err != nil {
		l.t.Fatal(err)
	}
	return id
}

// stored returns the version and the state of an account, and whether it exists.
func (l *ledger) stored(id rlr.UUId) (int64, string, bool) {
	l.t.Helper()
	version, values, found, err := l.st.Load(context.Background(), accounts, id.String(), []string{store.State})
	if err != nil {
		l.t.Fatal(err)
	}
	if !found {
		return 0, "", false
	}
	return version, values[0].(string), true
}

// record returns the record of a state text.
func (l *ledger) record(text string) record {
	l.t.Helper()
	r, err := l.lay.scan(text)
	if err != nil {
		l.t.Fatal(err)
	}
	return r
}

// changed returns the change of an account between two states, with a count of events and the stores of equal values.
func (l *ledger) changed(id rlr.UUId, version int64, loaded, final string, events int, equal ...string) *change {
	l.t.Helper()
	from, to := l.record(loaded), l.record(final)
	stored := l.set(equal...)
	for k := range l.lay.names {
		if from.value(k) != to.value(k) {
			stored.Set(k)
		}
	}
	c, err := l.lay.newChange(id, version, from, to, *stored, make([]store.Publication, events))
	if err != nil {
		l.t.Fatal(err)
	}
	return c
}

// request returns the request of one transaction over the changes, which counts its events into accepted.
func (l *ledger) request(reads, invariant, deltas *rlr.Fields, accepted *int, changes ...*change) *request {
	return &request{changes: changes, reads: reads, invariant: invariant, deltas: deltas, accept: func(_ *store.Tx, c *change) error {
		*accepted += len(c.events)
		return nil
	}}
}

// attempt commits one transaction over the given changes and returns its count of events and its error.
func (l *ledger) attempt(reads, invariant *rlr.Fields, changes ...*change) (int, error) {
	accepted := 0
	err := l.in.commit(context.Background(), l.request(reads, invariant, &rlr.Fields{}, &accepted, changes...))
	return accepted, err
}

func TestDisjointFieldsBothCommit(t *testing.T) {
	l := held(t, "email", "points", "visits")
	loaded := `{"email":"a","points":0,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set("visits"), l.set(), l.changed(id, 1, loaded, `{"email":"a","points":0,"visits":1}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, `{"email":"a","points":1,"visits":0}`, 0)); err != nil {
		t.Fatalf("the second transaction read no field that the first changed and got %v", err)
	}
	version, state, _ := l.stored(id)
	if want := `{"email":"a","points":1,"visits":1}`; version != 3 || state != want {
		t.Fatalf("stored version %d state %s, want version 3 state %s", version, state, want)
	}
}

func TestReadFieldChangeConflicts(t *testing.T) {
	cases := map[string]struct {
		reads, invariant []string
		final            string
		events           int
	}{
		"the changed field is in the read set":          {[]string{"points"}, nil, `{"email":"a","points":5,"visits":0}`, 1},
		"the read set is every field":                   {[]string{"email", "points", "visits"}, nil, `{"email":"a","points":0,"visits":7}`, 0},
		"the invariant reads it and a field it changes": {[]string{"visits"}, []string{"points", "visits"}, `{"email":"a","points":0,"visits":7}`, 0},
		"it changed no field and published an event":    {[]string{"points"}, nil, `{"email":"a","points":0,"visits":0}`, 1},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := held(t, "email", "points", "visits")
			loaded := `{"email":"a","points":0,"visits":0}`
			id := l.insert(loaded)
			first := `{"email":"a","points":1,"visits":0}`
			if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, first, 0)); err != nil {
				t.Fatal(err)
			}
			accepted, err := l.attempt(l.set(tc.reads...), l.set(tc.invariant...), l.changed(id, 1, loaded, tc.final, tc.events))
			if !errors.Is(err, store.ErrConflict) || accepted != 0 {
				t.Fatalf("got %v with %d events, want a conflict and no event", err, accepted)
			}
			if version, state, _ := l.stored(id); version != 2 || state != first {
				t.Fatalf("the conflicting transaction changed the store to version %d state %s", version, state)
			}
		})
	}
}

func TestInvariantChangeNoConflict(t *testing.T) {
	l := held(t, "balance", "limit", "visits")
	loaded := `{"balance":10,"limit":0,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"balance":10,"limit":5,"visits":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.attempt(l.set("visits"), l.set("balance", "limit"), l.changed(id, 1, loaded, `{"balance":10,"limit":0,"visits":1}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, state, _ := l.stored(id); state != `{"balance":10,"limit":5,"visits":1}` {
		t.Fatalf("stored %s", state)
	}
}

func TestReadOnlyInstanceNotWrittenConflicts(t *testing.T) {
	l := held(t, "balance", "open")
	from, to := `{"balance":10,"open":1}`, `{"balance":0,"open":1}`
	a, b := l.insert(from), l.insert(to)
	reads := l.set("balance", "open")
	accepted, err := l.attempt(reads, l.set(), l.changed(a, 1, from, `{"balance":4,"open":1}`, 1), l.changed(b, 1, to, to, 0))
	if err != nil || accepted != 1 {
		t.Fatalf("got %v with %d events, want one event and no error", err, accepted)
	}
	if version, _, _ := l.stored(b); version != 1 {
		t.Fatalf("the instance that was only read has version %d, want 1", version)
	}
	if _, err := l.attempt(l.set("open"), l.set(), l.changed(b, 1, to, `{"balance":0,"open":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	_, err = l.attempt(reads, l.set(), l.changed(a, 2, `{"balance":4,"open":1}`, `{"balance":1,"open":1}`, 0), l.changed(b, 1, to, to, 0))
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
	if _, state, _ := l.stored(a); state != `{"balance":4,"open":1}` {
		t.Fatalf("the conflicting transaction stored %s in the other instance", state)
	}
}

func TestFrozenRefusesChangeAcceptsArchival(t *testing.T) {
	l := held(t, "balance")
	loaded := `{"balance":10,"life_":1}`
	id := l.insert(loaded)
	if _, err := l.lay.newChange(id, 1, l.record(loaded), l.record(`{"balance":11,"life_":1}`), *l.set("balance"), nil); !errors.Is(err, errFrozen) {
		t.Fatalf("got %v, want the refusal of a frozen instance", err)
	}
	if _, err := l.lay.newChange(id, 1, l.record(loaded), l.record(loaded), *l.set("balance"), nil); !errors.Is(err, errFrozen) {
		t.Fatalf("got %v for a store of an equal value, want the refusal of a frozen instance", err)
	}
	if c := l.changed(id, 1, loaded, loaded, 0); c.changed.Any() {
		t.Fatalf("a body that changes nothing changed the fields %v", c.changed)
	}
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"balance":10,"life_":2}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, _, found := l.stored(id); found {
		t.Fatal("an archived instance is still stored")
	}
}

func TestFreezeAfterLoadConflicts(t *testing.T) {
	l := held(t, "balance", "visits")
	loaded := `{"balance":10,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"balance":10,"life_":1,"visits":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.attempt(l.set("visits"), l.set(), l.changed(id, 1, loaded, `{"balance":10,"visits":1}`, 0)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
}

func TestEqualValueStoreWritesNewVersion(t *testing.T) {
	l := held(t, "points", "visits")
	loaded := `{"points":3,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, loaded, 0)); err != nil {
		t.Fatal(err)
	}
	if version, _, _ := l.stored(id); version != 1 {
		t.Fatalf("a body without a store left version %d, want 1", version)
	}
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, loaded, 0, "points")); err != nil {
		t.Fatal(err)
	}
	if version, state, _ := l.stored(id); version != 2 || state != loaded {
		t.Fatalf("a store of an equal value left version %d state %s, want version 2 state %s", version, state, loaded)
	}
	if _, err := l.attempt(l.set("visits"), l.set(), l.changed(id, 1, loaded, `{"points":3,"visits":1}`, 0)); err != nil {
		t.Fatalf("a store of an equal value caused %v for a reader of another field", err)
	}
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, `{"points":4,"visits":0}`, 0)); err != nil {
		t.Fatalf("a store of an equal value caused %v for a reader of its field", err)
	}
}

func TestDeltaFieldAddsToCommittedNumber(t *testing.T) {
	l := held(t, "title", "views")
	l.lay.widths[slices.Index(l.lay.names, `"views":`)] = 8
	loaded := `{"title":"a","views":100}`
	id := l.insert(loaded)
	add := func(n int, version int64) error {
		accepted := 0
		c := l.changed(id, version, loaded, fmt.Sprintf(`{"title":"a","views":%d}`, 100+n), 0, "views")
		return l.in.commit(context.Background(), l.request(l.set(), l.set(), l.set("views"), &accepted, c))
	}
	for _, n := range []int{5, 7, -2} {
		if err := add(n, 1); err != nil {
			t.Fatalf("adding %d gave %v", n, err)
		}
	}
	if version, state, _ := l.stored(id); version != 4 || state != `{"title":"a","views":110}` {
		t.Fatalf("stored version %d state %s, want version 4 with 110 views", version, state)
	}
	if _, err := l.attempt(l.set("title"), l.set(), l.changed(id, 1, loaded, `{"title":"b","views":100}`, 0)); err != nil {
		t.Fatalf("a change of another field gave %v", err)
	}
	if err := add(20, 1); err != nil {
		t.Fatal(err)
	}
	if _, state, _ := l.stored(id); state != `{"title":"b","views":-126}` {
		t.Fatalf("stored %s, want the title b and the sum 130 in 8 bits, which is -126", state)
	}
	if _, err := l.attempt(l.set("views"), l.set(), l.changed(id, 1, loaded, `{"title":"a","views":0}`, 0)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("a plain store to the field gave %v, want a conflict", err)
	}
	wide := held(t, "views")
	below := `{"views":9223372036854775806}`
	big := wide.insert(below)
	for range 2 {
		accepted := 0
		c := wide.changed(big, 1, below, `{"views":9223372036854775807}`, 0, "views")
		if err := wide.in.commit(context.Background(), wide.request(wide.set(), wide.set(), wide.set("views"), &accepted, c)); err != nil {
			t.Fatal(err)
		}
	}
	if _, state, _ := wide.stored(big); state != `{"views":-9223372036854775808}` {
		t.Fatalf("stored %s, want the least Int, which is the greatest Int plus 1 in 64 bits", state)
	}
}

func TestConcurrentIncrementsMatchSerial(t *testing.T) {
	fields := []string{"balance", "points", "visits"}
	l := held(t, fields...)
	id := l.insert(`{"balance":0,"points":0,"visits":0}`)
	const workers, rounds = 4, 25
	var wg sync.WaitGroup
	failed := make(chan error, len(fields)*workers)
	for _, field := range fields {
		k := slices.Index(l.lay.names, strconv.Quote(field)+":")
		for range workers {
			wg.Go(func() {
				for range rounds {
					for {
						snap, _, err := l.in.get(context.Background(), id)
						if err != nil {
							failed <- err
							return
						}
						loaded, err := l.lay.scan(snap.text)
						if err != nil {
							failed <- err
							return
						}
						n, _ := strconv.Atoi(loaded.value(k))
						final, err := l.lay.scan(l.lay.join(func(m int) string {
							if m == k {
								return strconv.Itoa(n + 1)
							}
							return loaded.value(m)
						}))
						if err != nil {
							failed <- err
							return
						}
						c, err := l.lay.newChange(id, snap.version, loaded, final, *l.set(field), nil)
						if err != nil {
							failed <- err
							return
						}
						_, err = l.attempt(l.set(field), l.set(), c)
						if err == nil {
							break
						}
						if !errors.Is(err, store.ErrConflict) {
							failed <- err
							return
						}
					}
				}
			})
		}
	}
	wg.Wait()
	close(failed)
	for err := range failed {
		t.Fatal(err)
	}
	version, state, _ := l.stored(id)
	want := fmt.Sprintf(`{"balance":%d,"points":%[1]d,"visits":%[1]d}`, workers*rounds)
	if state != want || version != int64(1+len(fields)*workers*rounds) {
		t.Fatalf("stored version %d state %s, want version %d state %s", version, state, 1+len(fields)*workers*rounds, want)
	}
}

func TestFailedRequestVerifiedNotDurable(t *testing.T) {
	l := held(t, "points")
	ctx := context.Background()
	loaded := `{"points":0}`
	id := l.insert(loaded)
	c := l.changed(id, 1, loaded, `{"points":1}`, 0)
	failed := errors.New("the transaction is discarded")
	err := l.in.commit(ctx, &request{changes: []*change{c}, reads: l.set(), invariant: l.set(), deltas: l.set(), accept: func(*store.Tx, *change) error { return failed }})
	if !errors.Is(err, failed) || c.base != 1 {
		t.Fatalf("got %v with base %d, want the discarded transaction with base 1", err, c.base)
	}
	if !uncommitted(ctx, l.st, accounts, []*change{c}) {
		t.Fatal("an instance at the version it was written over is not verified as unchanged")
	}
	if version, state, _ := l.stored(id); version != 1 || state != loaded {
		t.Fatalf("the failed request left version %d state %s", version, state)
	}
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"points":1}`, 0)); err != nil {
		t.Fatal(err)
	}
	if uncommitted(ctx, l.st, accounts, []*change{c}) {
		t.Fatal("an instance at a later version is verified as unchanged")
	}
	if uncommitted(ctx, l.st, accounts, []*change{l.changed(id, 2, `{"points":1}`, `{"points":1}`, 0)}) {
		t.Fatal("a transaction that wrote no instance is verified as not durable")
	}
}

func TestCommitReplacesWrittenCopies(t *testing.T) {
	l := held(t, "points")
	ctx := context.Background()
	loaded := `{"points":0}`
	a, b := l.insert(loaded), l.insert(loaded)
	for _, id := range []rlr.UUId{a, b} {
		if s, found, err := l.in.get(ctx, id); err != nil || !found || s != (snapshot{1, loaded}) {
			t.Fatalf("got %v %v %v, want version 1 of the stored state", s, found, err)
		}
	}
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(a, 1, loaded, `{"points":1}`, 0), l.changed(b, 1, loaded, `{"points":2}`, 0)); err != nil {
		t.Fatal(err)
	}
	err := l.st.Commit(ctx, func(tx *store.Tx) error {
		return tx.Update(accounts, a.String(), 2, []string{store.State}, []any{`{"points":9}`})
	})
	if err != nil {
		t.Fatal(err)
	}
	snaps, _, found, err := l.in.all(ctx, []rlr.UUId{a, b})
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if snaps[0] != (snapshot{2, `{"points":1}`}) || snaps[1] != (snapshot{2, `{"points":2}`}) {
		t.Fatalf("the copies are %v, want version 2 of the committed states", snaps)
	}
}

func TestArchivedHasNoCopyAbsentNotFound(t *testing.T) {
	l := held(t, "points")
	ctx := context.Background()
	loaded := `{"points":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"life_":2,"points":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := l.in.get(ctx, id); err != nil || found {
		t.Fatalf("an archived instance is found: %v %v", found, err)
	}
	if _, _, found, err := l.in.all(ctx, []rlr.UUId{id}); err != nil || found {
		t.Fatalf("an archived instance is found among several: %v %v", found, err)
	}
	if _, err := l.attempt(l.set(), l.set(), l.changed(id, 1, loaded, `{"points":1}`, 0)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict for a change of an absent instance", err)
	}
}

func TestEventsWithoutFieldChangeArePublished(t *testing.T) {
	l := held(t, "points", "visits")
	loaded := `{"points":0,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, `{"points":1,"visits":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	accepted, err := l.attempt(l.set("visits"), l.set(), l.changed(id, 1, loaded, loaded, 1))
	if err != nil || accepted != 1 {
		t.Fatalf("got %v with %d events, want one event and no error", err, accepted)
	}
	if version, _, _ := l.stored(id); version != 2 {
		t.Fatalf("an invocation that changed no field left version %d, want 2", version)
	}
}

func TestStaleCopyConflictsThenReadsStore(t *testing.T) {
	l := held(t, "points")
	ctx := context.Background()
	loaded := `{"points":0}`
	id := l.insert(loaded)
	if _, _, err := l.in.get(ctx, id); err != nil {
		t.Fatal(err)
	}
	err := l.st.Commit(ctx, func(tx *store.Tx) error {
		return tx.Update(accounts, id.String(), 1, []string{store.State}, []any{`{"points":5}`})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, `{"points":1}`, 0)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
	if s, _, err := l.in.get(ctx, id); err != nil || s != (snapshot{2, `{"points":5}`}) {
		t.Fatalf("got %v %v, want version 2 of the stored state", s, err)
	}
}

func TestUnknownOutcomeRemovesWrittenCopies(t *testing.T) {
	l := held(t, "points")
	ctx := context.Background()
	loaded := `{"points":0}`
	id := l.insert(loaded)
	if _, _, err := l.in.get(ctx, id); err != nil {
		t.Fatal(err)
	}
	accepted := 0
	r := l.request(l.set(), l.set(), l.set(), &accepted, l.changed(id, 1, loaded, `{"points":1}`, 0))
	r.in = l.in
	if err := l.st.Submit(ctx, r.do, func(error) { r.after(store.ErrUnknown) }); err != nil {
		t.Fatal(err)
	}
	if _, kept := l.in.held.Load(id); kept {
		t.Fatal("the copy of a written instance is kept after an unknown outcome")
	}
	if len(l.in.pending) != 0 {
		t.Fatalf("the states of the batch are kept after its outcome: %v", l.in.pending)
	}
	if s, _, err := l.in.get(ctx, id); err != nil || s != (snapshot{2, `{"points":1}`}) {
		t.Fatalf("got %v %v, want version 2 of the stored state", s, err)
	}
}

func TestChangeHoldsRecordedStoresAlone(t *testing.T) {
	l := held(t, "points", "visits")
	loaded, final := l.record(`{"points":0,"visits":0}`), l.record(`{"points":1,"visits":2}`)
	c, err := l.lay.newChange(rlr.NewUUId(), 1, loaded, final, *l.set("points"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.changed != *l.set("points") {
		t.Fatalf("the changed fields are %v, want the field points alone", c.changed)
	}
	if got := l.lay.unrecorded(c); got != "visits" {
		t.Fatalf("the field without a recorded store is %q, want visits", got)
	}
	c.changed.Set(slices.Index(l.lay.names, `"visits":`))
	if got := l.lay.unrecorded(c); got != "" {
		t.Fatalf("the field without a recorded store is %q, want none", got)
	}
}

func TestPublishedCopyDecidesConflictBeforeLoop(t *testing.T) {
	l := held(t, "points", "visits")
	ctx := context.Background()
	loaded := `{"points":0,"visits":0}`
	id := l.insert(loaded)
	if _, err := l.attempt(l.set("points"), l.set(), l.changed(id, 1, loaded, `{"points":1,"visits":0}`, 0)); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		reads *rlr.Fields
		c     *change
		want  bool
	}{
		{"the loaded version is the published one", l.set("points"), l.changed(id, 2, `{"points":1,"visits":0}`, `{"points":2,"visits":0}`, 0), false},
		{"a field of the read set differs", l.set("points"), l.changed(id, 1, loaded, `{"points":5,"visits":0}`, 0), true},
		{"no field of the read set differs", l.set("visits"), l.changed(id, 1, loaded, `{"points":0,"visits":1}`, 0), false},
		{"the instance has no copy", l.set("points"), l.changed(rlr.NewUUId(), 1, loaded, `{"points":5,"visits":0}`, 0), false},
	}
	for _, tc := range cases {
		entered := false
		r := &request{changes: []*change{tc.c}, reads: tc.reads, invariant: l.set(), deltas: l.set(), accept: func(*store.Tx, *change) error { return nil }}
		r.in = l.in
		if got := r.stale(); got != tc.want {
			t.Errorf("%s: stale = %t, want %t", tc.name, got, tc.want)
		}
		if !tc.want {
			continue
		}
		r.establish = func(*store.Tx, *change) error {
			entered = true
			return nil
		}
		r.fresh = []*change{tc.c}
		if err := l.in.commit(ctx, r); !errors.Is(err, store.ErrConflict) || entered {
			t.Errorf("%s: the commit gave %v and entered the loop %t, want a conflict outside the loop", tc.name, err, entered)
		}
	}
	if version, state, _ := l.stored(id); version != 2 || state != `{"points":1,"visits":0}` {
		t.Fatalf("the store holds version %d state %s after the conflicts", version, state)
	}
}

func TestExpiredRequestStoresNothing(t *testing.T) {
	l := held(t, "points")
	loaded := `{"points":0}`
	id := l.insert(loaded)
	expired, accepted := errors.New("the budget has ended"), 0
	r := l.request(l.set(), l.set(), l.set(), &accepted, l.changed(id, 1, loaded, `{"points":1}`, 1))
	r.expired = func() error { return expired }
	if err := l.in.commit(context.Background(), r); !errors.Is(err, expired) {
		t.Fatalf("got %v, want the end of the budget", err)
	}
	if version, text, _ := l.stored(id); version != 1 || text != loaded || accepted != 0 {
		t.Fatalf("got version %d %s with %d events, want version 1 of the first state and no event", version, text, accepted)
	}
}

func TestArchivedCreationDoesNotDecideUnknownOutcome(t *testing.T) {
	typ := counters(t)
	var fresh []*change
	for _, life := range []int64{archived, 0} {
		state := &counter{Name: "fresh"}
		state.Life = life
		final, err := typ.encode(state)
		if err != nil {
			t.Fatal(err)
		}
		fresh = append(fresh, &change{id: rlr.NewUUId(), final: final})
	}
	if typ.unstored(context.Background(), typ.st, typ.table, fresh[:1]) {
		t.Error("an instance that the method created and archived shows that the transaction is not durable")
	}
	if !typ.unstored(context.Background(), typ.st, typ.table, fresh) {
		t.Error("the absence of a created instance does not show that the transaction is not durable")
	}
}
