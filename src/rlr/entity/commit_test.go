package entity

import (
	"context"
	"errors"
	"fmt"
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

// held returns a store in memory with the table of accounts and the empty copy in memory of that table.
func held(t *testing.T) (*store.Store, *instances) {
	t.Helper()
	st := open(t)
	return st, newInstances(st, accounts)
}

// insert stores an account with a state and returns its identifier.
func insert(t *testing.T, st *store.Store, state string) rlr.UUId {
	t.Helper()
	id := rlr.NewUUId()
	err := st.Commit(context.Background(), func(tx *store.Tx) error {
		return tx.Insert(accounts, id.String(), []string{store.State}, []any{state})
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// stored returns the version and the state of an account, and whether it exists.
func stored(t *testing.T, st *store.Store, id rlr.UUId) (int64, string, bool) {
	t.Helper()
	version, values, found, err := st.Load(context.Background(), accounts, id.String(), []string{store.State})
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		return 0, "", false
	}
	return version, values[0].(string), true
}

// attempt commits one transaction over the given changes through the copy in memory of the accounts and returns the error of the commit and the number of events it accepted.
func attempt(in *instances, reads, invariant []string, changes ...*change) (int, error) {
	accepted := 0
	err := in.commit(context.Background(), changes, nil, reads, invariant, nil, func(_ *store.Tx, c *change) error {
		accepted += len(c.events)
		return nil
	})
	return accepted, err
}

// changed returns the change of an account from a loaded and a final state.
func changed(t *testing.T, id rlr.UUId, version int64, loaded, final string) *change {
	t.Helper()
	c, err := newChange(id, version, loaded, final)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDisjointFieldsBothCommit(t *testing.T) {
	st, in := held(t)
	loaded := `{"email":"a","points":0,"visits":0}`
	id := insert(t, st, loaded)
	if _, err := attempt(in, []string{"visits"}, nil, changed(t, id, 1, loaded, `{"email":"a","points":0,"visits":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(in, []string{"points"}, nil, changed(t, id, 1, loaded, `{"email":"a","points":1,"visits":0}`)); err != nil {
		t.Fatalf("the second transaction read no field that the first changed and got %v", err)
	}
	version, state, _ := stored(t, st, id)
	if want := `{"email":"a","points":1,"visits":1}`; version != 3 || state != want {
		t.Fatalf("stored version %d state %s, want version 3 state %s", version, state, want)
	}
}

func TestReadFieldChangeConflicts(t *testing.T) {
	cases := map[string]struct {
		reads, invariant []string
		final            string
	}{
		"the changed field is in the read set":          {[]string{"points"}, nil, `{"email":"a","points":5,"visits":0,"events_":["{}"]}`},
		"the read set is every field":                   {[]string{every}, nil, `{"email":"a","points":0,"visits":7}`},
		"the invariant reads it and a field it changes": {[]string{"visits"}, []string{"points", "visits"}, `{"email":"a","points":0,"visits":7}`},
		"the invariant reads every field":               {[]string{"visits"}, []string{every}, `{"email":"a","points":0,"visits":7}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			st, in := held(t)
			loaded := `{"email":"a","points":0,"visits":0}`
			id := insert(t, st, loaded)
			first := `{"email":"a","points":1,"visits":0}`
			if _, err := attempt(in, []string{"points"}, nil, changed(t, id, 1, loaded, first)); err != nil {
				t.Fatal(err)
			}
			_, err := attempt(in, tc.reads, tc.invariant, changed(t, id, 1, loaded, tc.final))
			if !errors.Is(err, store.ErrConflict) {
				t.Fatalf("got %v, want a conflict", err)
			}
			if version, state, _ := stored(t, st, id); version != 2 || state != first {
				t.Fatalf("the conflicting transaction changed the store to version %d state %s", version, state)
			}
		})
	}
}

func TestInvariantChangeNoConflict(t *testing.T) {
	st, in := held(t)
	loaded := `{"balance":10,"limit":0,"visits":0}`
	id := insert(t, st, loaded)
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"balance":10,"limit":5,"visits":0}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(in, []string{"visits"}, []string{"balance", "limit"}, changed(t, id, 1, loaded, `{"balance":10,"limit":0,"visits":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, state, _ := stored(t, st, id); state != `{"balance":10,"limit":5,"visits":1}` {
		t.Fatalf("stored %s", state)
	}
}

func TestReadOnlyInstanceNotWrittenConflicts(t *testing.T) {
	st, in := held(t)
	from, to := `{"balance":10,"open":true}`, `{"balance":0,"open":true}`
	a, b := insert(t, st, from), insert(t, st, to)
	accepted, err := attempt(in, []string{"balance", "open"}, nil,
		changed(t, a, 1, from, `{"balance":4,"open":true,"events_":["{}"]}`), changed(t, b, 1, to, to))
	if err != nil || accepted != 1 {
		t.Fatalf("got %v with %d events, want one event and no error", err, accepted)
	}
	if version, _, _ := stored(t, st, b); version != 1 {
		t.Fatalf("the instance that was only read has version %d, want 1", version)
	}
	if _, err := attempt(in, []string{"open"}, nil, changed(t, b, 1, to, `{"balance":0,"open":false}`)); err != nil {
		t.Fatal(err)
	}
	_, err = attempt(in, []string{"balance", "open"}, nil,
		changed(t, a, 2, `{"balance":4,"open":true}`, `{"balance":1,"open":true}`), changed(t, b, 1, to, to))
	if !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
	if _, state, _ := stored(t, st, a); state != `{"balance":4,"open":true}` {
		t.Fatalf("the conflicting transaction stored %s in the other instance", state)
	}
}

func TestFrozenRefusesChangeAcceptsArchival(t *testing.T) {
	st, in := held(t)
	loaded := `{"balance":10,"life_":1}`
	id := insert(t, st, loaded)
	if _, err := newChange(id, 1, loaded, `{"balance":11,"life_":1,"events_":[]}`); !errors.Is(err, errFrozen) {
		t.Fatalf("got %v, want the refusal of a frozen instance", err)
	}
	if c := changed(t, id, 1, loaded, `{"balance":10,"life_":1,"events_":[]}`); len(c.differs) != 0 {
		t.Fatalf("a body that changes nothing differs in %v", c.differs)
	}
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"balance":10,"life_":2}`)); err != nil {
		t.Fatal(err)
	}
	if _, _, found := stored(t, st, id); found {
		t.Fatal("an archived instance is still stored")
	}
}

func TestFreezeAfterLoadConflicts(t *testing.T) {
	st, in := held(t)
	loaded := `{"balance":10,"visits":0}`
	id := insert(t, st, loaded)
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"balance":10,"visits":0,"life_":1}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(in, []string{"visits"}, nil, changed(t, id, 1, loaded, `{"balance":10,"visits":1,"life_":0}`)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
}

func TestTwoTextsOfOneValueAreTheSameField(t *testing.T) {
	c := changed(t, rlr.NewUUId(), 1, `{"tags":{"a":1,"b":2},"note":"x<y","n":10000000000000001}`, `{"n":10000000000000001,"note":"x<y","tags":{"b":2,"a":1}}`)
	if len(c.differs) != 0 {
		t.Fatalf("equal values differ in %v", c.differs)
	}
	if c := changed(t, rlr.NewUUId(), 1, `{"n":10000000000000001}`, `{"n":10000000000000002}`); len(c.differs) != 1 {
		t.Fatal("two integers beyond the exact range of a float are taken as equal")
	}
}

func TestConcurrentIncrementsMatchSerial(t *testing.T) {
	st, in := held(t)
	id := insert(t, st, `{"balance":0,"points":0,"visits":0}`)
	fields := []string{"balance", "points", "visits"}
	const workers, rounds = 4, 25
	var wg sync.WaitGroup
	failed := make(chan error, len(fields)*workers)
	for _, field := range fields {
		for range workers {
			wg.Go(func() {
				for range rounds {
					for {
						snap, _, err := in.get(context.Background(), id)
						if err != nil {
							failed <- err
							return
						}
						version, loaded := snap.version, snap.text
						m, err := parse(loaded)
						if err != nil {
							failed <- err
							return
						}
						var n int
						fmt.Sscan(string(m[field]), &n)
						m[field] = []byte(fmt.Sprint(n + 1))
						c, err := newChange(id, version, loaded, m.text())
						if err != nil {
							failed <- err
							return
						}
						_, err = attempt(in, []string{field}, nil, c)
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
	version, state, _ := stored(t, st, id)
	want := fmt.Sprintf(`{"balance":%d,"points":%[1]d,"visits":%[1]d}`, workers*rounds)
	if state != want || version != int64(1+len(fields)*workers*rounds) {
		t.Fatalf("stored version %d state %s, want version %d state %s", version, state, 1+len(fields)*workers*rounds, want)
	}
}

func TestFailedCommitVerifiedNotDurable(t *testing.T) {
	st, in := held(t)
	ctx := context.Background()
	loaded := `{"points":0}`
	id := insert(t, st, loaded)
	c := changed(t, id, 1, loaded, `{"points":1}`)
	failed := errors.New("the transaction is discarded")
	err := in.commit(ctx, []*change{c}, nil, nil, nil, nil, func(*store.Tx, *change) error { return failed })
	if !errors.Is(err, failed) || c.base != 1 {
		t.Fatalf("got %v with base %d, want the discarded transaction with base 1", err, c.base)
	}
	if !uncommitted(ctx, st, accounts, []*change{c}) {
		t.Fatal("an instance at the version it was written over is not verified as unchanged")
	}
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"points":1}`)); err != nil {
		t.Fatal(err)
	}
	if uncommitted(ctx, st, accounts, []*change{c}) {
		t.Fatal("an instance at a later version is verified as unchanged")
	}
	if uncommitted(ctx, st, accounts, []*change{changed(t, id, 2, `{"points":1}`, `{"points":1}`)}) {
		t.Fatal("a transaction that wrote no instance is verified as not durable")
	}
}

func TestCommitReplacesWrittenCopies(t *testing.T) {
	st, in := held(t)
	ctx := context.Background()
	loaded := `{"points":0}`
	a, b := insert(t, st, loaded), insert(t, st, loaded)
	for _, id := range []rlr.UUId{a, b} {
		if s, found, err := in.get(ctx, id); err != nil || !found || s != (snapshot{1, loaded}) {
			t.Fatalf("got %v %v %v, want version 1 of the stored state", s, found, err)
		}
	}
	if _, err := attempt(in, []string{"points"}, nil, changed(t, a, 1, loaded, `{"points":1}`), changed(t, b, 1, loaded, `{"points":2}`)); err != nil {
		t.Fatal(err)
	}
	err := st.Commit(ctx, func(tx *store.Tx) error {
		return tx.Update(accounts, a.String(), 2, []string{store.State}, []any{`{"points":9}`})
	})
	if err != nil {
		t.Fatal(err)
	}
	snaps, found, err := in.all(ctx, []rlr.UUId{a, b})
	if err != nil || !found {
		t.Fatal(found, err)
	}
	if snaps[0] != (snapshot{2, `{"points":1}`}) || snaps[1] != (snapshot{2, `{"points":2}`}) {
		t.Fatalf("the copies are %v, want version 2 of the committed states", snaps)
	}
}

func TestArchivedHasNoCopyAbsentNotFound(t *testing.T) {
	st, in := held(t)
	ctx := context.Background()
	loaded := `{"points":0}`
	id := insert(t, st, loaded)
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"points":0,"life_":2}`)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := in.get(ctx, id); err != nil || found {
		t.Fatalf("an archived instance is found: %v %v", found, err)
	}
	if _, found, err := in.all(ctx, []rlr.UUId{id}); err != nil || found {
		t.Fatalf("an archived instance is found among several: %v %v", found, err)
	}
	if _, err := attempt(in, nil, nil, changed(t, id, 1, loaded, `{"points":1}`)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict for a change of an absent instance", err)
	}
}

func TestNoFieldChangePublishesEvents(t *testing.T) {
	st, in := held(t)
	loaded := `{"points":0}`
	id := insert(t, st, loaded)
	if _, err := attempt(in, []string{"points"}, nil, changed(t, id, 1, loaded, `{"points":1}`)); err != nil {
		t.Fatal(err)
	}
	accepted, err := attempt(in, []string{"points"}, nil, changed(t, id, 1, loaded, `{"points":0,"events_":["{}"]}`))
	if err != nil || accepted != 1 {
		t.Fatalf("got %v with %d events, want one event and no error", err, accepted)
	}
	if version, _, _ := stored(t, st, id); version != 2 {
		t.Fatalf("an invocation that changed no field left version %d, want 2", version)
	}
}

func TestStaleCopyConflictsThenReadsStore(t *testing.T) {
	st, in := held(t)
	ctx := context.Background()
	loaded := `{"points":0}`
	id := insert(t, st, loaded)
	if _, _, err := in.get(ctx, id); err != nil {
		t.Fatal(err)
	}
	err := st.Commit(ctx, func(tx *store.Tx) error {
		return tx.Update(accounts, id.String(), 1, []string{store.State}, []any{`{"points":5}`})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := attempt(in, []string{"points"}, nil, changed(t, id, 1, loaded, `{"points":1}`)); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v, want a conflict", err)
	}
	if s, _, err := in.get(ctx, id); err != nil || s != (snapshot{2, `{"points":5}`}) {
		t.Fatalf("got %v %v, want version 2 of the stored state", s, err)
	}
}

func TestFailedCommitRemovesWrittenCopies(t *testing.T) {
	st, in := held(t)
	loaded := `{"points":0}`
	id := insert(t, st, loaded)
	if _, _, err := in.get(context.Background(), id); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := changed(t, id, 1, loaded, `{"points":1}`)
	err := in.commit(ctx, []*change{c}, nil, nil, nil, nil, func(*store.Tx, *change) error {
		cancel()
		return nil
	})
	if !errors.Is(err, store.ErrUnknown) {
		t.Fatalf("got %v, want the unknown outcome of a failed commit statement", err)
	}
	in.mu.RLock()
	_, kept := in.held[id]
	in.mu.RUnlock()
	if kept {
		t.Fatal("the copy of a written instance is kept after an unknown outcome")
	}
	if !uncommitted(context.Background(), st, accounts, []*change{c}) {
		t.Fatal("the discarded transaction is not verified as not durable")
	}
	if s, _, err := in.get(context.Background(), id); err != nil || s != (snapshot{1, loaded}) {
		t.Fatalf("got %v %v, want version 1 of the stored state", s, err)
	}
}

func TestPublishedDecodesOnlyAMemberWithEvents(t *testing.T) {
	for _, c := range []struct {
		text string
		want int
	}{
		{`{"points":1,"life_":0}`, 0},
		{`{"points":1,"events_":[]}`, 0},
		{`{"events_":[],"points":1}`, 0},
		{`{"points":1,"events_":["{\"stream\":\"s\",\"event\":\"E\",\"payload\":null}"]}`, 1},
	} {
		events, err := published(c.text)
		if err != nil || len(events) != c.want {
			t.Errorf("published(%s) = %d events, %v; want %d events and no error", c.text, len(events), err, c.want)
		}
	}
}
