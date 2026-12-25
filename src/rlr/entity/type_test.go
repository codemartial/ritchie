package entity

import (
	"slices"
	"sync"
	"testing"
	"time"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// counter is the state of an instance of the entity type of these tests.
type counter struct {
	Header
	Name  string
	Count int64
}

var counted = rlr.FieldsOf(0)

var counterNames = []string{`"count":`, `"life_":`, `"name":`}

// AppendState appends the stored state of a counter.
func (c *counter) AppendState(b []byte, spans []rlr.Span) ([]byte, error) {
	b = append(b, `{"count":`...)
	at := len(b)
	b = rlr.AppendInt(b, c.Count)
	spans[0] = rlr.Span{Start: at, End: len(b)}
	spans[1] = rlr.Span{}
	if c.Life != 0 {
		b = append(b, `,"life_":`...)
		at = len(b)
		b = rlr.AppendInt(b, c.Life)
		spans[1] = rlr.Span{Start: at, End: len(b)}
	}
	b = append(b, `,"name":`...)
	at = len(b)
	b, err := rlr.AppendString(b, c.Name)
	spans[2] = rlr.Span{Start: at, End: len(b)}
	return append(b, '}'), err
}

// ReadState reads the stored state of a counter.
func (c *counter) ReadState(r *rlr.Reader) {
	var seen rlr.Fields
	r.Begin('{')
	for n := 0; r.NextField(n); n++ {
		switch r.Field(counterNames, n, &seen) {
		case 0:
			c.Count = r.Int()
		case 1:
			c.Life = r.Int()
		case 2:
			c.Name = r.String()
		}
	}
	r.Complete(&seen, counterNames, 1)
}

// quiet is an event log that no consumer consumes.
type quiet struct{}

func (quiet) Consumed(string) bool                               { return false }
func (quiet) Append(*store.Tx, store.Publication) (int64, error) { return 0, nil }
func (quiet) Accepted(int64, ...string)                          {}
func (quiet) Unknown()                                           {}

// counters returns the entity type of counters, whose name is unique, over a store in memory.
func counters(t *testing.T) *Type {
	t.Helper()
	st, err := store.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return countersOver(t, st)
}

// countersOver returns the entity type of counters over a store.
func countersOver(t *testing.T, st *store.Store) *Type {
	t.Helper()
	typ := New(Spec{
		Table:     "Counter",
		Unique:    []string{"name"},
		Keys:      []string{"s"},
		Names:     counterNames,
		Widths:    []uint8{64, 0, 0},
		New:       func() State { return &counter{} },
		Holds:     func(_ rlr.Invocation, _ rlr.UUId, state State) (bool, error) { return state.(*counter).Count >= 0, nil },
		Invariant: rlr.FieldsOf(0),
	})
	if err := typ.Open(st, quiet{}); err != nil {
		t.Fatal(err)
	}
	return typ
}

// raised reports whether an error is the catalog error of a type.
func raised(err error, id rlr.ErrorTypeID) bool {
	e, ok := err.(rlr.RitchieError)
	return ok && rlr.TypeIDOf(e) == id
}

// count returns the committed count of a counter.
func count(t *testing.T, typ *Type, id rlr.UUId) int64 {
	t.Helper()
	out, err := typ.Read(nil, []rlr.UUId{id}, func(states []State) ([]any, error) { return []any{states[0].(*counter).Count}, nil })
	if err != nil {
		t.Fatal(err)
	}
	return out[0].(int64)
}

func TestInstanceFoundByIDAndUniqueField(t *testing.T) {
	typ := counters(t)
	id, err := typ.create(nil, &counter{Name: "a", Count: 3})
	if err != nil {
		t.Fatal(err)
	}
	if got := count(t, typ, id); got != 3 {
		t.Errorf("the count of the created instance = %d, want 3", got)
	}
	if found, err := typ.find(nil, "name", "a"); err != nil || found != id {
		t.Errorf("find by the name a = %v, %v, want %v", found, err, id)
	}
	if _, err := typ.find(nil, "name", "b"); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("find by a name that no instance holds = %v, want NotFound!", err)
	}
	if _, err := typ.create(nil, &counter{Name: "a"}); !raised(err, rlr.Duplicate.TypeID()) {
		t.Errorf("a creation with a unique value that an instance holds = %v, want Duplicate!", err)
	}
	if _, err := typ.Read(nil, []rlr.UUId{rlr.NewUUId()}, func([]State) ([]any, error) { return nil, nil }); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("a read of an identifier that no instance has = %v, want NotFound!", err)
	}
}

func TestGetOrCreateCreatesOnce(t *testing.T) {
	typ := counters(t)
	first, created, err := typ.obtain(nil, "name", &counter{Name: "a", Count: 1})
	if err != nil || !created {
		t.Fatalf("the first get-or-create = %v, created %t, %v, want a created instance", first, created, err)
	}
	second, created, err := typ.obtain(nil, "name", &counter{Name: "a", Count: 9})
	if err != nil || created || second != first {
		t.Errorf("the second get-or-create = %v, created %t, %v, want %v and no creation", second, created, err, first)
	}
	if got := count(t, typ, first); got != 1 {
		t.Errorf("the count after the second get-or-create = %d, want 1", got)
	}
}

func TestTransactionCommitsBodyStateOnly(t *testing.T) {
	typ := counters(t)
	id, err := typ.create(nil, &counter{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := typ.Transact(nil, []rlr.UUId{id}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		state := states[0]
		c := state.(*counter)
		c.Count += 2
		c.Dirty.Set(0)
		return []any{c.Count}, nil
	})
	if err != nil || len(out) != 1 || out[0].(int64) != 2 {
		t.Fatalf("the transaction = %v, %v, want the result 2", out, err)
	}
	failed := rlr.NewError(rlr.Rejected.TypeID(), nil)
	_, err = typ.Transact(nil, []rlr.UUId{id}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		state := states[0]
		state.(*counter).Count = 100
		state.Head().Dirty.Set(0)
		return nil, failed
	})
	if !raised(err, rlr.Rejected.TypeID()) {
		t.Errorf("the transaction whose body fails = %v, want the failure of the body", err)
	}
	if got := count(t, typ, id); got != 2 {
		t.Errorf("the count after a body that failed = %d, want 2", got)
	}
}

func TestConcurrentTransactionsCommitOnce(t *testing.T) {
	typ := counters(t)
	id, err := typ.create(nil, &counter{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	const writers, rounds = 8, 25
	var wg sync.WaitGroup
	errs := make(chan error, writers*rounds)
	for range writers {
		wg.Go(func() {
			for range rounds {
				_, err := typ.Transact(nil, []rlr.UUId{id}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
					state := states[0]
					state.(*counter).Count++
					state.Head().Dirty.Set(0)
					return nil, nil
				})
				if err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a concurrent transaction failed: %v", err)
	}
	if got := count(t, typ, id); got != writers*rounds {
		t.Errorf("the count after %d transactions = %d", writers*rounds, got)
	}
}

// made returns the identifier of a new counter with a name and a count.
func made(t *testing.T, typ *Type, name string, n int64) rlr.UUId {
	t.Helper()
	id, err := typ.create(nil, &counter{Name: name, Count: n})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// move takes n from the first counter of a transaction and adds it to the second.
func move(n int64) func(states []State) ([]any, error) {
	return func(states []State) ([]any, error) {
		states[0].(*counter).Count -= n
		states[1].(*counter).Count += n
		states[0].Head().Dirty.Set(0)
		states[1].Head().Dirty.Set(0)
		return nil, nil
	}
}

func TestTwoInstanceCommitIsAtomic(t *testing.T) {
	typ := counters(t)
	a, b := made(t, typ, "a", 5), made(t, typ, "b", 0)
	reads := counted
	if _, err := typ.Transact(nil, []rlr.UUId{a, b}, reads, rlr.Fields{}, move(3)); err != nil {
		t.Fatal(err)
	}
	if x, y := count(t, typ, a), count(t, typ, b); x != 2 || y != 3 {
		t.Errorf("the counts after a move of 3 = %d and %d, want 2 and 3", x, y)
	}
	if _, err := typ.Transact(nil, []rlr.UUId{a, b}, reads, rlr.Fields{}, move(9)); !rlr.Broken(err) {
		t.Errorf("a move that leaves the first counter negative = %v, want the Rejected! of the invariant", err)
	}
	if x, y := count(t, typ, a), count(t, typ, b); x != 2 || y != 3 {
		t.Errorf("the counts after a move that the invariant refused = %d and %d, want 2 and 3", x, y)
	}
	if _, err := typ.Transact(nil, []rlr.UUId{a, rlr.NewUUId()}, reads, rlr.Fields{}, move(1)); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("a move to an identifier that no instance has = %v, want NotFound!", err)
	}
}

func TestRepeatedIDHasOneState(t *testing.T) {
	typ := counters(t)
	a := made(t, typ, "a", 5)
	same := false
	_, err := typ.Transact(nil, []rlr.UUId{a, a}, counted, rlr.Fields{}, func(states []State) ([]any, error) {
		same = states[0] == states[1]
		return move(2)(states)
	})
	if err != nil || !same {
		t.Fatalf("the transaction = %v, one state for both positions %t, want one state and no error", err, same)
	}
	if got := count(t, typ, a); got != 5 {
		t.Errorf("the count after a move from the counter to itself = %d, want 5", got)
	}
}

func TestConcurrentMovesKeepSum(t *testing.T) {
	typ := counters(t)
	a, b := made(t, typ, "a", 1000), made(t, typ, "b", 1000)
	var wg sync.WaitGroup
	errs := make(chan error, 200)
	for i := range 8 {
		wg.Go(func() {
			ids := []rlr.UUId{a, b}
			if i%2 == 1 {
				ids = []rlr.UUId{b, a}
			}
			for range 25 {
				if _, err := typ.Transact(nil, ids, counted, rlr.Fields{}, move(1)); err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("a concurrent move failed: %v", err)
	}
	if x, y := count(t, typ, a), count(t, typ, b); x != 1000 || y != 1000 {
		t.Errorf("the counts after equal moves in both directions = %d and %d, want 1000 and 1000", x, y)
	}
}

func TestFrozenRefusesChangeArchivedHidden(t *testing.T) {
	typ := counters(t)
	a := made(t, typ, "a", 1)
	one := []rlr.UUId{a}
	transition := func(life int64) func(states []State) ([]any, error) {
		return func(states []State) ([]any, error) {
			states[0].(*counter).Life = life
			states[0].Head().Dirty.Set(1)
			return nil, nil
		}
	}
	add := func(states []State) ([]any, error) {
		states[0].(*counter).Count++
		states[0].Head().Dirty.Set(0)
		return nil, nil
	}
	if _, err := typ.Transact(nil, one, rlr.Fields{}, rlr.Fields{}, transition(frozen)); err != nil {
		t.Fatal(err)
	}
	if _, err := typ.Transact(nil, one, counted, rlr.Fields{}, add); !raised(err, rlr.Frozen.TypeID()) {
		t.Errorf("a change of a frozen instance = %v, want Frozen!", err)
	}
	if _, err := typ.Transact(nil, one, rlr.Fields{}, rlr.Fields{}, func([]State) ([]any, error) { return nil, nil }); err != nil {
		t.Errorf("a transaction that changes no field of a frozen instance = %v, want no error", err)
	}
	if got := count(t, typ, a); got != 1 {
		t.Errorf("the count of the frozen instance = %d, want 1", got)
	}
	if _, err := typ.create(nil, &counter{Name: "a"}); !raised(err, rlr.Duplicate.TypeID()) {
		t.Errorf("a creation with the unique value of a frozen instance = %v, want Duplicate!", err)
	}
	if _, err := typ.Transact(nil, one, rlr.Fields{}, rlr.Fields{}, transition(archived)); err != nil {
		t.Fatal(err)
	}
	if _, err := typ.Read(nil, []rlr.UUId{a}, func([]State) ([]any, error) { return nil, nil }); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("a read of an archived instance = %v, want NotFound!", err)
	}
	if _, err := typ.create(nil, &counter{Name: "a"}); err != nil {
		t.Errorf("a creation with the unique value of an archived instance = %v, want no error", err)
	}
}

func TestRefusedCreationStoresNothing(t *testing.T) {
	typ := counters(t)
	if _, err := typ.create(nil, &counter{Name: "a", Count: -1}); !rlr.Broken(err) {
		t.Errorf("a creation with a negative count = %v, want the Rejected! of the invariant", err)
	}
	if _, err := typ.find(nil, "name", "a"); !raised(err, rlr.NotFound.TypeID()) {
		t.Errorf("find after a creation that the invariant refused = %v, want NotFound!", err)
	}
}

func TestDistinctKeepsFirstOccurrence(t *testing.T) {
	a, b := rlr.NewUUId(), rlr.NewUUId()
	ids, at := distinct([]rlr.UUId{a, b, a, b, b})
	if !slices.Equal(ids, []rlr.UUId{a, b}) || !slices.Equal(at, []int{0, 1, 0, 1, 1}) {
		t.Fatalf("distinct = %v %v, want [a b] and [0 1 0 1 1]", ids, at)
	}
}

func TestConflictPauseStaysBelowItsBound(t *testing.T) {
	for conflicts, bound := range []time.Duration{time.Millisecond, 2 * time.Millisecond, 4 * time.Millisecond, 8 * time.Millisecond, 16 * time.Millisecond, 32 * time.Millisecond, lastConflictPause, lastConflictPause, lastConflictPause} {
		for range 100 {
			if p := conflictPause(conflicts); p < 0 || p >= bound {
				t.Fatalf("conflictPause(%d) = %v, want a pause in [0, %v)", conflicts, p, bound)
			}
		}
	}
	if p := conflictPause(1 << 20); p < 0 || p >= lastConflictPause {
		t.Fatalf("conflictPause after many conflicts = %v, want a pause below %v", p, lastConflictPause)
	}
}
