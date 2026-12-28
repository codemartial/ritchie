package entity

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// rename changes the name of a stored counter without its copy, as a commit unknown to the entity unit does.
func rename(t *testing.T, typ *Type, id rlr.UUId, name string) {
	t.Helper()
	rec, err := typ.encode(&counter{Name: name, Count: 9})
	if err != nil {
		t.Fatal(err)
	}
	values, err := typ.lay.values(rec)
	if err != nil {
		t.Fatal(err)
	}
	err = typ.st.Commit(context.Background(), func(tx *store.Tx) error {
		return tx.Update(typ.table, id.String(), 1, typ.lay.columns, values)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestKeyLookupReplacesOlderCopy(t *testing.T) {
	rows := []struct {
		fact   string
		lookup func(typ *Type) (rlr.UUId, error)
	}{
		{"a lookup", func(typ *Type) (rlr.UUId, error) { return typ.find(nil, "name", "new") }},
		{"a get-or-create", func(typ *Type) (rlr.UUId, error) {
			id, created, err := typ.obtain(nil, "name", &counter{Name: "new"})
			if created {
				err = errors.New("a second instance was created")
			}
			return id, err
		}},
		{"a lookup in a method", func(typ *Type) (id rlr.UUId, err error) {
			x := &Transaction{}
			_, err = typ.Establish(nil, x, nil, counted, rlr.Fields{}, func([]State) ([]any, error) {
				id, err = x.GetBy("name", "new")
				return nil, err
			})
			return id, err
		}},
	}
	for _, row := range rows {
		typ := counters(t)
		id := made(t, typ, "old", 3)
		if got := count(t, typ, id); got != 3 {
			t.Fatalf("%s: the first count is %d, want 3", row.fact, got)
		}
		rename(t, typ, id, "new")
		if got, err := row.lookup(typ); err != nil || got != id {
			t.Errorf("%s by the new name: got %v %v, want %v", row.fact, got, err, id)
		}
		if got := count(t, typ, id); got != 9 {
			t.Errorf("%s left the count %d in the copy, want 9", row.fact, got)
		}
		if _, err := typ.find(nil, "name", "old"); !raised(err, rlr.NotFound.TypeID()) {
			t.Errorf("%s: a lookup by the old name ended with %v, want NotFound!", row.fact, err)
		}
	}
}

// file returns the path of a new database file, or an empty path for a runtime that has no database.
func file(t *testing.T) string {
	if rlr.Ephemeral {
		return ""
	}
	return filepath.Join(t.TempDir(), "program.db")
}

func TestKeyLookupAgreesWithCopyDuringCommits(t *testing.T) {
	st, err := store.Open(file(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	typ := countersOver(t, st)
	id, twin := made(t, typ, "x", 0), made(t, typ, "twin", 0)
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			default:
			}
			_, err := typ.Transact(nil, []rlr.UUId{id, twin}, rlr.FieldsOf(0, 2), rlr.Fields{}, func(states []State) ([]any, error) {
				a, b := states[0].(*counter), states[1].(*counter)
				b.Count = 1 - b.Count
				a.Name = map[int64]string{0: "x", 1: "y"}[b.Count]
				a.Dirty.Set(2)
				b.Dirty.Set(0)
				return nil, nil
			})
			if err != nil {
				stopped <- err
				return
			}
		}
	}()
	ctx := context.Background()
	rounds := 3000
	if rlr.Ephemeral {
		rounds = 200
	}
	for range rounds {
		key, err := rlr.Key(typ.lay.keys[0], `"y"`)
		if err != nil {
			t.Fatal(err)
		}
		_, s, found, err := typ.held.locate(ctx, 0, key)
		if err != nil {
			t.Fatal(err)
		}
		if found {
			state, _, err := typ.decode(s.text)
			if err != nil || state.(*counter).Name != "y" {
				t.Fatalf("a lookup by y gave the state %s", s.text)
			}
		}
		x := &Transaction{}
		_, err = typ.Establish(nil, x, []rlr.UUId{twin}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
			if _, found := x.FindBy("name", "y"); found != (states[0].(*counter).Count == 1) {
				return nil, errors.New("a method observed two commits")
			}
			return nil, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	if err := <-stopped; err != nil {
		t.Fatal(err)
	}
}

func TestMissInMethodWithoutStoresIsConfirmed(t *testing.T) {
	stop := errors.New("the method ends with an error")
	for _, end := range []error{nil, stop} {
		typ := counters(t)
		source := made(t, typ, "source", 0)
		x, runs := &Transaction{}, 0
		var found bool
		_, err := typ.Establish(nil, x, []rlr.UUId{source}, counted, rlr.Fields{}, func([]State) ([]any, error) {
			runs++
			_, found = x.FindBy("name", "rival")
			if runs == 1 {
				made(t, typ, "rival", 0)
			}
			return nil, end
		})
		if !errors.Is(err, end) || runs != 2 || !found {
			t.Errorf("end %v: got %v after %d executions with the key found %v, want the same end after 2 executions with the key found", end, err, runs, found)
		}
	}
}
