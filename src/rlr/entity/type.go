// This file implements the stored operations of one entity type over the store of
// the program: load, commit, creation, lookup by a unique field, and get-or-create,
// and the entry points through which generated code reaches them.
package entity

import (
	"context"
	"errors"
	"math/rand/v2"
	"os"
	"slices"
	"time"
	"uuid"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// Type is one entity type of a program over a store.
type Type struct {
	st        *store.Store
	log       Log
	table     string
	changes   string
	held      *instances
	lay       layout
	fresh     func() State
	holds     func(inv rlr.Invocation, id rlr.UUId, state State) error
	invariant rlr.Fields
	unique    []string
	verify    bool
}

// Spec describes an entity type to the runtime.
type Spec struct {
	Table     string
	Changes   string
	Unique    []string
	Keys      []string
	Names     []string
	Widths    []uint8
	New       func() State
	Holds     func(inv rlr.Invocation, id rlr.UUId, state State) (bool, error)
	Invariant rlr.Fields
}

// New returns the entity type of a specification, which serves no operation before Open.
//
//go:noinline
func New(s Spec) *Type {
	t := &Type{
		table: s.Table, changes: s.Changes, unique: s.Unique, fresh: s.New, invariant: s.Invariant,
		lay:   layout{names: s.Names, widths: s.Widths, life: slices.Index(s.Names, lifeName), keys: s.Keys, columns: []string{store.State}},
		holds: func(rlr.Invocation, rlr.UUId, State) error { return nil },
	}
	for _, field := range s.Unique {
		t.lay.unique = append(t.lay.unique, slices.Index(s.Names, `"`+field+`":`))
		t.lay.columns = append(t.lay.columns, keyColumn(field))
	}
	if holds := s.Holds; holds != nil {
		t.holds = func(inv rlr.Invocation, id rlr.UUId, state State) error {
			ok, err := holds(inv, id, state)
			switch {
			case err != nil:
				return err
			case !ok:
				return rlr.InvariantBroken()
			}
			return nil
		}
	}
	return t
}

// Open defines the table of the type in a store, with a unique column for the key of each unique field.
func (t *Type) Open(st *store.Store, log Log) error {
	t.st, t.log = st, log
	t.verify = os.Getenv(VerifyStoresEnv) != ""
	return t.open(t.changes)
}

// open defines the table of the type and keeps the name of its change stream when a consumer consumes it.
func (t *Type) open(changes string) error {
	t.changes = ""
	if t.log.Consumed(changes) {
		t.changes = changes
	}
	t.held = newInstances(t.st, t.table, &t.lay)
	columns := []store.Column{{Name: store.State, Type: "TEXT"}}
	for _, name := range t.lay.columns[1:] {
		columns = append(columns, store.Column{Name: name, Type: "ANY", Unique: true})
	}
	return t.st.Define(t.table, columns)
}

// Operations returns the methods of the unit of the type that create and find instances.
func (t *Type) Operations() []rlr.Method {
	ops := []rlr.Method{
		{Name: "create_", Mutates: true, Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
			id, err := t.create(inv, args[0].(State))
			if err != nil {
				return nil, err
			}
			return []any{id}, nil
		}},
		{Name: "get_", Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
			if err := t.give(inv, args[0].(rlr.UUId)); err != nil {
				return nil, err
			}
			return []any{args[0]}, nil
		}},
		{Name: "find_", Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
			return existing(args[0].(rlr.UUId), t.give(inv, args[0].(rlr.UUId)))
		}},
		{Name: rlr.CopyMethod, Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
			for _, id := range args[0].([]rlr.UUId) {
				if _, err := existing(id, t.give(inv, id)); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}},
	}
	for _, field := range t.unique {
		ops = append(ops,
			rlr.Method{Name: "by_" + field + "_", Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
				id, err := t.find(inv, field, args[0])
				if err != nil {
					return nil, err
				}
				return []any{id}, nil
			}},
			rlr.Method{Name: "find_" + field + "_", Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
				return existing(t.find(inv, field, args[0]))
			}},
			rlr.Method{Name: "obtain_" + field + "_", Mutates: true, Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
				id, created, err := t.obtain(inv, field, args[0].(State))
				if err != nil {
					return nil, err
				}
				return []any{id, created}, nil
			}},
		)
	}
	return ops
}

// existing returns the results of an operation that yields an identifier and whether its instance exists.
func existing(id rlr.UUId, err error) ([]any, error) {
	if e, raised := errors.AsType[rlr.RitchieError](err); raised && rlr.TypeIDOf(e) == rlr.NotFound.TypeID() {
		return []any{rlr.UUId{}, false}, nil
	}
	if err != nil {
		return nil, err
	}
	return []any{id, true}, nil
}

// give loads an instance and adds its copy to the response of the invocation.
func (t *Type) give(inv rlr.Invocation, id rlr.UUId) error {
	_, _, rec, err := t.load(id)
	if err == nil {
		inv.Give(id, rec.text)
	}
	return err
}

// readEach returns the states on which a method that changes no instance executes.
func (t *Type) readEach(inv rlr.Invocation, ids []rlr.UUId) ([]State, error) {
	states := make([]State, len(ids))
	for i, id := range ids {
		held, found, local := inv.Local(id)
		switch {
		case !local:
			all, err := t.loadEach(ids)
			return all.states, err
		case !found:
			return nil, failure(rlr.NotFound.TypeID())
		}
		var err error
		if states[i], _, err = t.decode(held.State); err != nil {
			return nil, unavailable(err)
		}
	}
	return states, nil
}

// Read executes the body of a method that changes no instance on the copies of the scope or on the committed states.
//
//go:noinline
func (t *Type) Read(inv rlr.Invocation, ids []rlr.UUId, body func(states []State) ([]any, error)) ([]any, error) {
	states, err := t.readEach(inv, ids)
	if err != nil {
		return nil, err
	}
	return body(states)
}

// Transact executes the body of a method on the committed states of the instances of its transaction.
//
//go:noinline
func (t *Type) Transact(inv rlr.Invocation, ids []rlr.UUId, reads, deltas rlr.Fields, body func(states []State) ([]any, error)) ([]any, error) {
	return t.Establish(inv, &Transaction{}, ids, reads, deltas, body)
}

// Establish executes the body of a method as Transact does, where the body adds instances to a transaction.
func (t *Type) Establish(inv rlr.Invocation, x *Transaction, ids []rlr.UUId, reads, deltas rlr.Fields, body func(states []State) ([]any, error)) ([]any, error) {
	for conflicts := 0; ; conflicts++ {
		given, err := t.loadEach(ids)
		if err != nil {
			return nil, err
		}
		x.start(t, given)
		values, err := x.execute(body)
		committed := false
		if err == nil {
			committed, err = t.commit(inv, x, &reads, &deltas)
		} else if len(x.absent) > 0 && !errors.Is(err, store.ErrConflict) {
			if fault := t.confirm(inv, x, &reads); fault != nil {
				err = fault
			}
		}
		switch {
		case errors.Is(err, store.ErrConflict):
		case err != nil:
			return values, err
		case committed:
			inv.Stale(x.changed())
			for _, id := range inv.Later() {
				_ = t.give(inv, id)
			}
			return values, nil
		}
		if conflicts > 0 {
			time.Sleep(conflictPause(conflicts - 1))
		}
		if err := inv.Ended(true); err != nil {
			return nil, err
		}
	}
}

// loadEach returns the instances of a list with their committed states at one point between two commits.
func (t *Type) loadEach(given []rlr.UUId) (loads, error) {
	ids, at := distinct(given)
	rows, epoch, found, err := t.held.all(context.Background(), ids)
	switch {
	case err != nil:
		return loads{}, unavailable(err)
	case !found:
		return loads{}, failure(rlr.NotFound.TypeID())
	}
	decoded, records := make([]State, len(rows)), make([]record, len(rows))
	for i, row := range rows {
		if decoded[i], records[i], err = t.decode(row.text); err != nil {
			return loads{}, unavailable(err)
		}
	}
	out := loads{epoch: epoch, ids: given, versions: make([]int64, len(given)), states: make([]State, len(given)), records: make([]record, len(given))}
	for i, j := range at {
		out.versions[i], out.states[i], out.records[i] = rows[j].version, decoded[j], records[j]
	}
	return out, nil
}

const (
	firstConflictPause = time.Millisecond
	lastConflictPause  = 50 * time.Millisecond
)

// conflictPause returns the pause before the execution that follows a number of earlier conflicts of a transaction.
func conflictPause(conflicts int) time.Duration {
	return rand.N(min(firstConflictPause<<min(conflicts, 6), lastConflictPause))
}

// distinct returns the identifiers of a list without repetition, and the position of each given identifier.
func distinct(given []rlr.UUId) (ids []rlr.UUId, at []int) {
	first := make(map[rlr.UUId]int, len(given))
	at = make([]int, len(given))
	for i, id := range given {
		j, seen := first[id]
		if !seen {
			j = len(ids)
			first[id] = j
			ids = append(ids, id)
		}
		at[i] = j
	}
	return ids, at
}

// decode returns the state of a stored text and its record.
func (t *Type) decode(text string) (State, record, error) {
	state := t.fresh()
	rec := record{text: text, spans: make([]rlr.Span, len(t.lay.names))}
	var r rlr.Reader
	r.Reset(text, rec.spans)
	state.ReadState(&r)
	return state, rec, r.Err()
}

// encode returns the record of the stored text of a state.
func (t *Type) encode(state State) (record, error) {
	rec := record{spans: make([]rlr.Span, len(t.lay.names))}
	text, err := state.AppendState(nil, rec.spans)
	rec.text = string(text)
	return rec, err
}

// load returns the committed version, the state, and the stored text of an instance, or NotFound!.
func (t *Type) load(id rlr.UUId) (int64, State, record, error) {
	s, found, err := t.held.get(context.Background(), id)
	switch {
	case err != nil:
		return 0, nil, record{}, unavailable(err)
	case !found:
		return 0, nil, record{}, failure(rlr.NotFound.TypeID())
	}
	state, rec, err := t.decode(s.text)
	if err != nil {
		return 0, nil, record{}, unavailable(err)
	}
	return s.version, state, rec, nil
}

// insert stores a new instance in a write transaction and appends the event of its creation where consumed.
func (t *Type) insert(tx *store.Tx, id rlr.UUId, state record, position *int64) error {
	values, err := t.lay.values(state)
	if err != nil {
		return err
	}
	err = tx.Insert(t.table, id.String(), t.lay.columns, values)
	if err != nil || t.changes == "" {
		return err
	}
	*position, err = t.log.Append(tx, changeEvent(t.changes, id, 1, t.lay.stage(state) == archived, t.lay.plain(state)))
	return err
}

// accepted tells the log the outcome of the transaction of an appended creation event.
func (t *Type) accepted(position int64, err error) {
	switch {
	case errors.Is(err, store.ErrUnknown):
		t.log.Unknown()
	case err == nil && position > 0:
		t.log.Accepted(position, t.changes)
	}
}

// parsed returns the identifier and the version that a search of the store found.
func parsed(text string, version int64, found bool, err error) (rlr.UUId, int64, bool, error) {
	if err != nil || !found {
		return rlr.UUId{}, 0, false, err
	}
	id, err := uuid.Parse(text)
	return id, version, err == nil, err
}

// writeFault returns the error of a write transaction.
func writeFault(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrDuplicate):
		return failure(rlr.Duplicate.TypeID())
	}
	return unavailable(err)
}

// inserted returns the error of the write transaction of a creation.
func (t *Type) inserted(id rlr.UUId, err error) error {
	if !errors.Is(err, store.ErrUnknown) {
		return writeFault(err)
	}
	if _, _, found, fault := t.st.Load(context.Background(), t.table, id.String(), nil); fault == nil && !found {
		return unavailable(err)
	}
	os.Stderr.WriteString("ritchie runtime: the outcome of the commit is unknown: " + err.Error() + "\n")
	return failure(rlr.Unverified.TypeID())
}

// confirm returns ErrConflict when a commit has changed what a method that ended with an error read or did not find.
func (t *Type) confirm(inv rlr.Invocation, x *Transaction, reads *rlr.Fields) error {
	var loaded []*change
	for i, id := range x.loaded.ids {
		rec := x.loaded.records[i]
		c, err := t.lay.newChange(id, x.loaded.versions[i], rec, rec, rlr.Fields{}, nil)
		if err != nil {
			return unavailable(err)
		}
		loaded = append(loaded, c)
	}
	none := &rlr.Fields{}
	err := t.held.commit(context.Background(), &request{changes: loaded, absent: x.absent, reads: reads, invariant: none, deltas: none, accept: func(*store.Tx, *change) error { return nil }, expired: func() error { return inv.Ended(true) }})
	if _, raised := errors.AsType[rlr.RitchieError](err); err == nil || raised || errors.Is(err, store.ErrConflict) {
		return err
	}
	return unavailable(err)
}

// commit stores the states that the body of a method left for the instances of its transaction.
func (t *Type) commit(inv rlr.Invocation, x *Transaction, reads, deltas *rlr.Fields) (bool, error) {
	ctx := context.Background()
	var changes []*change
	seen := map[rlr.UUId]bool{}
	for i, id := range x.loaded.ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		final, err := t.encode(x.loaded.states[i])
		if err != nil {
			return false, unavailable(err)
		}
		head := x.loaded.states[i].Head()
		events, err := publications(head.Events)
		if err != nil {
			return false, unavailable(err)
		}
		c, err := t.lay.newChange(id, x.loaded.versions[i], x.loaded.records[i], final, head.Dirty, events)
		if errors.Is(err, errFrozen) {
			return false, failure(rlr.Frozen.TypeID())
		}
		if field := t.lay.unrecorded(c); t.verify && field != "" {
			return false, unavailable(errors.New("the field " + field + " of " + t.table + " changed without a recorded store"))
		}
		if c.changed.Any() && head.Life != archived {
			if err := t.holds(inv, id, x.loaded.states[i]); err != nil {
				return false, err
			}
		}
		changes = append(changes, c)
	}
	fresh, err := x.creations(inv)
	if err != nil {
		return false, err
	}
	loose, err := x.attribute(fresh, changes)
	if err != nil {
		return false, err
	}
	all := append(slices.Clone(changes), fresh...)
	keyed(all)
	ordered(all)
	var last int64
	var streams []string
	establish := func(tx *store.Tx, c *change) error {
		if t.lay.stage(c.final) == archived {
			return nil
		}
		var position int64
		if err := t.insert(tx, c.id, c.final, &position); err != nil {
			return err
		}
		if position > 0 {
			last, streams = position, append(streams, t.changes)
		}
		return nil
	}
	accept := func(tx *store.Tx, c *change) error {
		events := c.events
		if t.changes != "" && c.base != 0 {
			events = append(slices.Clone(events), changeEvent(t.changes, c.id, c.base+1, t.lay.stage(c.next) == archived, t.lay.plain(c.next)))
		}
		for _, e := range events {
			position, err := t.log.Append(tx, e)
			if err != nil {
				return err
			}
			if position > 0 {
				last = position
				streams = append(streams, e.Stream)
			}
		}
		return nil
	}
	err = t.held.commit(ctx, &request{changes: changes, fresh: fresh, loose: loose, absent: x.absent, reads: reads, invariant: &t.invariant, deltas: deltas, establish: establish, accept: accept, expired: func() error { return inv.Ended(true) }})
	if e, raised := errors.AsType[rlr.RitchieError](err); raised {
		return false, e
	}
	if errors.Is(err, store.ErrConflict) {
		return false, nil
	}
	if errors.Is(err, store.ErrUnknown) {
		t.log.Unknown()
	}
	if errors.Is(err, store.ErrUnknown) && !uncommitted(ctx, t.st, t.table, changes) && !t.unstored(ctx, t.st, t.table, fresh) {
		os.Stderr.WriteString("ritchie runtime: the outcome of the commit is unknown: " + err.Error() + "\n")
		return false, failure(rlr.Unverified.TypeID())
	}
	if err == nil && last > 0 {
		t.log.Accepted(last, streams...)
	}
	return true, writeFault(err)
}

// create stores a new instance with a state and returns its identifier.
func (t *Type) create(inv rlr.Invocation, state State) (rlr.UUId, error) {
	text, err := t.encode(state)
	if err != nil {
		return rlr.UUId{}, unavailable(err)
	}
	id := rlr.NewUUId()
	if err := t.holds(inv, id, state); err != nil {
		return rlr.UUId{}, err
	}
	var position int64
	err = t.st.Submit(context.Background(), func(tx *store.Tx) error {
		position = 0
		return t.insert(tx, id, text, &position)
	}, nil)
	t.accepted(position, err)
	if err == nil {
		inv.Give(id, text.text)
	}
	return id, t.inserted(id, err)
}

// find returns the identifier of the instance that holds a key in a unique field and gives its copy.
func (t *Type) find(inv rlr.Invocation, field string, key any) (rlr.UUId, error) {
	u := slices.Index(t.unique, field)
	text, err := rlr.JSON(key)
	if err != nil {
		return rlr.UUId{}, unavailable(err)
	}
	k, err := rlr.Key(t.lay.keys[u], string(text))
	if err != nil {
		return rlr.UUId{}, unavailable(err)
	}
	if k == nil {
		return rlr.UUId{}, failure(rlr.NotFound.TypeID())
	}
	id, s, found, err := t.held.locate(context.Background(), u, k)
	switch {
	case err != nil:
		return rlr.UUId{}, unavailable(err)
	case !found:
		return rlr.UUId{}, failure(rlr.NotFound.TypeID())
	}
	inv.Give(id, s.text)
	return id, nil
}

// obtain returns the identifier of the instance with a unique field value, and creates the instance when absent.
func (t *Type) obtain(inv rlr.Invocation, field string, state State) (rlr.UUId, bool, error) {
	ctx := context.Background()
	text, err := t.encode(state)
	if err != nil {
		return rlr.UUId{}, false, unavailable(err)
	}
	u := slices.Index(t.unique, field)
	k, err := t.lay.key(u, text)
	if err != nil {
		return rlr.UUId{}, false, unavailable(err)
	}
	fresh := rlr.NewUUId()
	if err := t.holds(inv, fresh, state); err != nil {
		return rlr.UUId{}, false, err
	}
	var id rlr.UUId
	created := false
	var position int64
	r := &request{in: t.held}
	err = t.st.Submit(ctx, func(tx *store.Tx) error {
		position = 0
		found := false
		if k != nil {
			id, r.got, found, err = r.search(tx, t.lay.columns[1+u], k)
		}
		if err != nil {
			return err
		}
		if !found {
			id, err = fresh, t.insert(tx, fresh, text, &position)
			created = err == nil
		}
		return err
	}, r.after)
	t.accepted(position, err)
	if err := t.inserted(fresh, err); err != nil {
		return id, created, err
	}
	if created {
		inv.Give(id, text.text)
	} else {
		inv.Give(id, r.got.text)
	}
	return id, created, nil
}
