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
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/mesh"
	"ritchie.dev/rlr/store"
)

// Type is one entity type of a program over a store, where form returns the value whose JSON text is the state of an instance, decode returns the state of a stored text, holds checks the invariant of a state, invariant lists the fields that the invariant reads, changes is the name of the change stream when a reactor consumes it and empty otherwise, and running holds the identity of each execution of a mutating method that has not ended.
type Type struct {
	st        *store.Store
	log       Log
	table     string
	changes   string
	held      *instances
	form      func(state any) any
	decode    func(text string) (any, error)
	holds     func(inv rlr.Invocation, id rlr.UUId, state any) error
	invariant []string
	unique    []string
	running   sync.Map
}

// Spec describes an entity type to the runtime, where Changes is the name under which the event log holds the change stream of the type, Form returns the value whose JSON text is the state of an instance, with the lifecycle state in the member life_, Decode reads a state from that text, in which an active instance has no such member, Holds evaluates the invariant of the type on the state of an instance and is nil for a type without an invariant, and Invariant lists the fields that the invariant reads.
type Spec struct {
	Table     string
	Changes   string
	Unique    []string
	Form      func(state any) any
	Decode    rlr.Decoder[any]
	Holds     func(inv rlr.Invocation, id rlr.UUId, state any) (bool, error)
	Invariant []string
}

// Results is the form of the results of an entity method in a receipt: Form returns the values whose JSON text the receipt holds, and Decode reads the results from that text and is nil for a method without results.
type Results struct {
	Form   func(results []any) []any
	Decode rlr.Decoder[[]any]
}

// New returns the entity type of a specification, which serves no operation before Open.
func New(s Spec) *Type {
	decode := s.Decode
	t := &Type{
		table: s.Table, changes: s.Changes, unique: s.Unique, form: s.Form, invariant: s.Invariant,
		decode: func(text string) (any, error) { return rlr.Decode(rlr.Raw(text), decode) },
		holds:  func(rlr.Invocation, rlr.UUId, any) error { return nil },
	}
	if holds := s.Holds; holds != nil {
		t.holds = func(inv rlr.Invocation, id rlr.UUId, state any) error {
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

// Open defines the table and the unique indexes of the type in a store, where a commit appends the events of its transaction to a log.
func (t *Type) Open(st *store.Store, log Log) error {
	t.st, t.log = st, log
	if err := t.open(t.changes); err != nil {
		return err
	}
	for _, field := range t.unique {
		if err := st.Unique(t.table, store.State, field); err != nil {
			return err
		}
	}
	return nil
}

// open defines the table of the type and keeps the name of its change stream when a reactor consumes it.
func (t *Type) open(changes string) error {
	t.changes = ""
	if t.log.Consumed(changes) {
		t.changes = changes
	}
	t.held = newInstances(t.st, t.table)
	return t.st.Define(t.table, []store.Column{{Name: store.State, Type: "TEXT"}})
}

// Operations returns the methods of the unit of the type that create and find instances, where a state crosses as the value that the decoder of the type returns, the key of a by_ method crosses as the value whose JSON text the unique field holds, a find_ method returns whether the instance exists in place of NotFound!, and an obtain_ method also returns whether it created the instance.
func (t *Type) Operations() []rlr.Method {
	ops := []rlr.Method{
		{Name: "create_", Mutates: true, Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
			id, err := t.create(inv, args[0])
			if err != nil {
				return nil, err
			}
			return []any{id}, nil
		}},
		{Name: "get_", Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
			if _, _, _, err := t.load(args[0].(rlr.UUId)); err != nil {
				return nil, err
			}
			return []any{args[0]}, nil
		}},
		{Name: "find_", Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
			_, _, _, err := t.load(args[0].(rlr.UUId))
			return existing(args[0].(rlr.UUId), err)
		}},
	}
	for _, field := range t.unique {
		ops = append(ops,
			rlr.Method{Name: "by_" + field + "_", Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
				id, err := t.find(field, args[0])
				if err != nil {
					return nil, err
				}
				return []any{id}, nil
			}},
			rlr.Method{Name: "find_" + field + "_", Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
				return existing(t.find(field, args[0]))
			}},
			rlr.Method{Name: "obtain_" + field + "_", Mutates: true, Private: true, Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {
				id, created, err := t.obtain(inv, field, args[0])
				if err != nil {
					return nil, err
				}
				return []any{id, created}, nil
			}},
		)
	}
	return ops
}

// existing returns the results of an operation that yields an identifier and whether its instance exists, where NotFound! means that it does not.
func existing(id rlr.UUId, err error) ([]any, error) {
	if e, raised := errors.AsType[rlr.RitchieError](err); raised && rlr.TypeIDOf(e) == rlr.NotFound.TypeID() {
		return []any{rlr.UUId{}, false}, nil
	}
	if err != nil {
		return nil, err
	}
	return []any{id, true}, nil
}

// Read executes the body of a method that changes no instance on the committed state of an instance.
func (t *Type) Read(id rlr.UUId, body func(state any) ([]any, error)) ([]any, error) {
	_, state, _, err := t.load(id)
	if err != nil {
		return nil, err
	}
	return body(state)
}

// Transact executes the body of a method on the committed states of the instances of its transaction, which are the instance of the call and its participants, and commits the states that the body leaves in one write transaction, where the states are those of one point between two commits, an identifier that is given twice has one state, reads lists the fields that the method reads, a failure of the body commits nothing, a conflict with another commit executes the body again, after the pause that conflictPause returns, on the states that the other commit left, an invocation whose budget has ended is not executed again, and an invocation whose identity has a receipt returns the results of the execution that stored it.
func (t *Type) Transact(inv rlr.Invocation, method string, ids []rlr.UUId, reads []string, results Results, body func(states []any) ([]any, error)) ([]any, error) {
	return t.Establish(inv, &Creation{}, method, ids, reads, results, body)
}

// Establish executes the body of a method as Transact does and commits the instances that the body adds to a creation, with its events, in the same write transaction.
func (t *Type) Establish(inv rlr.Invocation, made *Creation, method string, ids []rlr.UUId, reads []string, results Results, body func(states []any) ([]any, error)) ([]any, error) {
	identity := inv.Identity()
	if identity != "" {
		if values, found, err := t.executed(identity, method, results.Decode); err != nil || found {
			return values, err
		}
		if _, busy := t.running.LoadOrStore(identity, method); busy {
			return nil, failure(rlr.Unverified.TypeID())
		}
		defer t.running.Delete(identity)
	}
	for conflicts := 0; ; conflicts++ {
		versions, states, texts, err := t.loadEach(ids)
		if err != nil {
			return nil, err
		}
		made.states, made.events = nil, nil
		values, err := body(states)
		if err != nil {
			return nil, err
		}
		outcome := ""
		if identity != "" && len(values) > 0 {
			if outcome, err = outcomeText(results.Form(values)); err != nil {
				return nil, unavailable(err)
			}
		}
		committed, err := t.commit(inv, made, identity, method, outcome, ids, versions, texts, states, reads)
		if err != nil || committed {
			return values, err
		}
		time.Sleep(conflictPause(conflicts))
		if err := inv.Ended(true); err != nil {
			return nil, err
		}
	}
}

// loadEach returns the committed version, the state, and the stored text of each of several instances as they were at one point between two commits, or NotFound! when one of them is absent, where an identifier that is given twice has one state.
func (t *Type) loadEach(given []rlr.UUId) ([]int64, []any, []string, error) {
	ids, at := distinct(given)
	rows, found, err := t.held.all(context.Background(), ids)
	switch {
	case err != nil:
		return nil, nil, nil, unavailable(err)
	case !found:
		return nil, nil, nil, failure(rlr.NotFound.TypeID())
	}
	decoded := make([]any, len(rows))
	for i, row := range rows {
		if decoded[i], err = t.decode(row.text); err != nil {
			return nil, nil, nil, unavailable(err)
		}
	}
	versions, states, texts := make([]int64, len(given)), make([]any, len(given)), make([]string, len(given))
	for i, j := range at {
		versions[i], states[i], texts[i] = rows[j].version, decoded[j], rows[j].text
	}
	return versions, states, texts, nil
}

const (
	firstConflictPause = time.Millisecond
	lastConflictPause  = 50 * time.Millisecond
)

// conflictPause returns the pause before the execution that follows a number of earlier conflicts of a transaction: a uniformly random duration below a bound that starts at one millisecond and doubles with each conflict up to 50 milliseconds, so that transactions that conflict on one instance execute again at different times.
func conflictPause(conflicts int) time.Duration {
	return rand.N(min(firstConflictPause<<min(conflicts, 6), lastConflictPause))
}

// distinct returns the identifiers of a list without repetition, in the order of their first occurrence, and for each given identifier its position among them.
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

// outcomeText returns the JSON text of the results of a method as a receipt holds them: the one result, or the array of several.
func outcomeText(values []any) (string, error) {
	var form any = rlr.ArrayValue{Elems: values}
	if len(values) == 1 {
		form = values[0]
	}
	text, err := rlr.JSON(form)
	return string(text), err
}

// executed returns the results that an earlier execution of a method stored under an identity and whether the store holds such a receipt, where a receipt that another operation stored under the identity raises Rejected!.
func (t *Type) executed(identity, method string, decode rlr.Decoder[[]any]) ([]any, bool, error) {
	outcome, stored, found, err := t.st.Receipt(context.Background(), identity)
	switch {
	case err != nil:
		return nil, false, unavailable(err)
	case !found:
		return nil, false, nil
	case stored != t.table+"."+method:
		return nil, false, t.shifted(identity, stored, t.table+"."+method)
	case decode == nil || outcome == "":
		return nil, true, nil
	}
	values, err := rlr.Decode(rlr.Raw(outcome), decode)
	if err != nil {
		return nil, false, unavailable(err)
	}
	return values, true, nil
}

// full returns the JSON text of a state as the body of a method left it.
func (t *Type) full(state any) (string, error) {
	text, err := rlr.JSON(t.form(state))
	return string(text), err
}

// encode returns the JSON text of a state as the store holds it.
func (t *Type) encode(state any) (string, error) {
	text, err := t.full(state)
	if err != nil {
		return "", err
	}
	m, err := parse(text)
	if err != nil {
		return "", err
	}
	return m.text(), nil
}

// load returns the committed version, the state, and the stored text of an instance, or NotFound!.
func (t *Type) load(id rlr.UUId) (int64, any, string, error) {
	s, found, err := t.held.get(context.Background(), id)
	switch {
	case err != nil:
		return 0, nil, "", unavailable(err)
	case !found:
		return 0, nil, "", failure(rlr.NotFound.TypeID())
	}
	state, err := t.decode(s.text)
	if err != nil {
		return 0, nil, "", unavailable(err)
	}
	return s.version, state, s.text, nil
}

// insert stores a new instance in a write transaction and appends the event of its creation to the change stream when a reactor consumes it.
func (t *Type) insert(tx *store.Tx, identity string, id rlr.UUId, text string, position *int64) error {
	if err := tx.Insert(t.table, id.String(), []string{store.State}, []any{text}); err != nil || t.changes == "" {
		return err
	}
	state, err := parse(text)
	if err != nil {
		return err
	}
	created := changeEvent(t.changes, id, 1, state)
	if identity != "" {
		created.Identity = mesh.Derive(identity, "change", id.String())
	}
	*position, err = t.log.Append(tx, created)
	return err
}

// receipt stores, in a write transaction, the identifier that a creation with an identity returned and whether it created the instance.
func (t *Type) receipt(tx *store.Tx, identity string, id rlr.UUId, created bool) error {
	if identity == "" {
		return nil
	}
	return tx.Receipt(identity, t.table+" create", id.String()+" "+strconv.FormatBool(created), time.Now().UnixNano())
}

// shifted reports a call whose identity has the receipt of another operation and returns Rejected!.
func (t *Type) shifted(identity, stored, operation string) error {
	os.Stderr.WriteString("ritchie runtime: the call of " + operation + " has the identity " + identity + " under which an earlier execution of its cause stored the outcome of " + stored + ", so the mutating calls of the two executions are at different positions\n")
	return failure(rlr.Rejected.TypeID())
}

// obtained returns the identifier that an earlier creation stored under an identity, whether it created the instance, and whether the store holds such a receipt.
func (t *Type) obtained(identity string) (id rlr.UUId, created, found bool, err error) {
	if identity == "" {
		return id, false, false, nil
	}
	text, stored, found, err := t.st.Receipt(context.Background(), identity)
	if err != nil || !found {
		return id, false, false, err
	}
	if stored != t.table+" create" {
		return id, false, false, t.shifted(identity, stored, t.table+" create")
	}
	first, second, _ := strings.Cut(text, " ")
	id, err = uuid.Parse(first)
	return id, second == "true", err == nil, err
}

// accepted tells the log that the transaction of an appended creation event has committed.
func (t *Type) accepted(position int64, err error) {
	if err == nil && position > 0 {
		t.log.Accepted(position, t.changes)
	}
}

// parsed returns the identifier that a search of the store found.
func parsed(text string, found bool, err error) (rlr.UUId, bool, error) {
	if err != nil || !found {
		return rlr.UUId{}, false, err
	}
	id, err := uuid.Parse(text)
	return id, err == nil, err
}

// refused returns the catalog error that an error is or wraps, and Unavailable! for any other fault.
func refused(err error) error {
	if e, catalog := errors.AsType[rlr.RitchieError](err); catalog {
		return e
	}
	return unavailable(err)
}

// writeFault returns the error of a write transaction: Duplicate! for a unique value that another instance holds, and Unavailable! for any other fault.
func writeFault(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrDuplicate):
		return failure(rlr.Duplicate.TypeID())
	}
	return unavailable(err)
}

// inserted returns the error of the write transaction of a creation, where a transaction whose outcome is unknown raises Unavailable! when the store does not hold the instance and Unverified! otherwise.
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

// commit stores the states that the body of a method left for the instances that it loaded, in one write transaction with the events that the body published and the receipt of the method under the identity cause, and reports false for a conflict with another commit, after which the method is executed again.
func (t *Type) commit(inv rlr.Invocation, made *Creation, cause, operation, outcome string, ids []rlr.UUId, versions []int64, loaded []string, states []any, reads []string) (bool, error) {
	ctx := context.Background()
	var changes []*change
	seen := map[rlr.UUId]bool{}
	for i, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		final, err := t.full(states[i])
		if err != nil {
			return false, unavailable(err)
		}
		c, err := newChange(id, versions[i], loaded[i], final)
		switch {
		case errors.Is(err, errFrozen):
			return false, failure(rlr.Frozen.TypeID())
		case err != nil:
			return false, unavailable(err)
		}
		if len(c.differs) > 0 && c.final.life() != archived {
			if err := t.holds(inv, id, states[i]); err != nil {
				return false, err
			}
		}
		changes = append(changes, c)
	}
	fresh, err := made.changes(t, inv)
	if err != nil {
		return false, err
	}
	all := append(slices.Clone(changes), fresh...)
	if !keyed(all) {
		os.Stderr.WriteString("ritchie runtime: an entity method of " + t.table + " published an event whose ordering key is not the identifier of an instance of its transaction\n")
		return false, failure(rlr.Rejected.TypeID())
	}
	if cause != "" {
		n := 0
		for _, c := range all {
			for i := range c.events {
				c.events[i].Identity = mesh.Derive(cause, "event", strconv.Itoa(n))
				n++
			}
		}
	}
	var last int64
	var streams []string
	establish := func(tx *store.Tx, c *change) error {
		var position int64
		if err := t.insert(tx, cause, c.id, c.final.text(), &position); err != nil {
			return err
		}
		if position > 0 {
			last, streams = position, append(streams, t.changes)
		}
		return nil
	}
	err = t.held.commit(ctx, changes, fresh, reads, t.invariant, establish, func(tx *store.Tx, c *change) error {
		if cause != "" {
			if err := tx.Receipt(cause, t.table+"."+operation, outcome, time.Now().UnixNano()); err != nil {
				return err
			}
		}
		events := c.events
		if t.changes != "" && c.base != 0 {
			changed := changeEvent(t.changes, c.id, c.base+1, c.next)
			if cause != "" {
				changed.Identity = mesh.Derive(cause, "change", c.id.String())
			}
			events = append(slices.Clone(events), changed)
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
	})
	if errors.Is(err, store.ErrConflict) {
		return false, nil
	}
	if errors.Is(err, store.ErrUnknown) && !uncommitted(ctx, t.st, t.table, changes) && !absent(ctx, t.st, t.table, fresh) {
		os.Stderr.WriteString("ritchie runtime: the outcome of the commit is unknown: " + err.Error() + "\n")
		return false, failure(rlr.Unverified.TypeID())
	}
	if err == nil && last > 0 {
		t.log.Accepted(last, streams...)
	}
	return true, writeFault(err)
}

// create stores a new instance with a state and returns its identifier, or the identifier that an earlier execution with the identity of the invocation stored.
func (t *Type) create(inv rlr.Invocation, state any) (rlr.UUId, error) {
	text, err := t.encode(state)
	if err != nil {
		return rlr.UUId{}, unavailable(err)
	}
	identity := inv.Identity()
	if first, _, found, err := t.obtained(identity); err != nil {
		return rlr.UUId{}, refused(err)
	} else if found {
		return first, nil
	}
	id := rlr.NewUUId()
	if err := t.holds(inv, id, state); err != nil {
		return rlr.UUId{}, err
	}
	var position int64
	err = t.st.Commit(context.Background(), func(tx *store.Tx) error {
		if err := t.insert(tx, identity, id, text, &position); err != nil {
			return err
		}
		return t.receipt(tx, identity, id, true)
	})
	t.accepted(position, err)
	return id, t.inserted(id, err)
}

// find returns the identifier of the instance that holds a key in a unique field, where the key is the value whose JSON text the field holds, or NotFound!.
func (t *Type) find(field string, key any) (rlr.UUId, error) {
	text, err := rlr.JSON(key)
	if err != nil {
		return rlr.UUId{}, unavailable(err)
	}
	id, found, err := parsed(t.st.Find(context.Background(), t.table, store.State, field, string(text), "$"))
	switch {
	case err != nil:
		return rlr.UUId{}, unavailable(err)
	case !found:
		return rlr.UUId{}, failure(rlr.NotFound.TypeID())
	}
	return id, nil
}

// obtain returns the identifier of the instance that holds, in a unique field, the value that a state has in that field, and creates the instance with the state when the store holds none, in one write transaction, and reports whether it created the instance.
func (t *Type) obtain(inv rlr.Invocation, field string, state any) (rlr.UUId, bool, error) {
	ctx := context.Background()
	text, err := t.encode(state)
	if err != nil {
		return rlr.UUId{}, false, unavailable(err)
	}
	identity := inv.Identity()
	if first, made, found, err := t.obtained(identity); err != nil {
		return rlr.UUId{}, false, refused(err)
	} else if found {
		return first, made, nil
	}
	fresh := rlr.NewUUId()
	if err := t.holds(inv, fresh, state); err != nil {
		return rlr.UUId{}, false, err
	}
	var id rlr.UUId
	created := false
	var position int64
	err = t.st.Commit(ctx, func(tx *store.Tx) error {
		position = 0
		var found bool
		id, found, err = parsed(tx.Find(ctx, t.table, store.State, field, text, store.Member(field)))
		if err != nil {
			return err
		}
		if !found {
			id, err = fresh, t.insert(tx, identity, fresh, text, &position)
			created = err == nil
		}
		if err != nil || !created {
			return err
		}
		return t.receipt(tx, identity, id, created)
	})
	t.accepted(position, err)
	return id, created, t.inserted(fresh, err)
}
