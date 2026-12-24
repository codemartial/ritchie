// This file holds the instances that a method of an entity creates and looks up in
// its transaction, and the events that it publishes without an instance. A lookup
// reads the writes of the method, and every instance that a method loads has the
// state of one point between two commits.
package entity

import (
	"context"
	"errors"
	"os"
	"slices"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// Transaction is what one execution of a method adds to the instances that the method was given.
type Transaction struct {
	t       *Type
	minted  []rlr.UUId
	loaded  loads
	given   int
	members map[rlr.UUId]State
	fresh   []rlr.UUId
	keys    []map[any]rlr.UUId
	absent  []absence
	events  []string
}

// loads is the instances that a transaction loaded, with the version, the state, and the record of each at an epoch.
type loads struct {
	epoch    uint64
	ids      []rlr.UUId
	versions []int64
	states   []State
	records  []record
}

// absence is a key that no committed instance held when a method looked it up.
type absence struct {
	field int
	key   any
}

// abandoned is the panic that ends the execution of a body whose transaction cannot go on.
type abandoned struct{ err error }

// abandon ends the execution of the body with an error.
func abandon(err error) { panic(abandoned{err}) }

// start prepares the transaction for one execution of its body on the instances given to the method.
func (x *Transaction) start(t *Type, given loads) {
	x.t, x.loaded, x.given = t, given, len(given.ids)
	x.members, x.fresh, x.keys, x.absent, x.events = nil, nil, nil, nil, nil
}

// execute returns the results of the body, or the error with which the body or an operation ended it.
func (x *Transaction) execute(body func(states []State) ([]any, error)) (values []any, err error) {
	defer func() {
		switch r := recover().(type) {
		case nil:
		case abandoned:
			values, err = nil, r.err
		default:
			panic(r)
		}
	}()
	return body(x.loaded.states)
}

// member returns the state of an instance of the transaction.
func (x *Transaction) member(id rlr.UUId) (State, bool) {
	x.fill()
	state, ok := x.members[id]
	return state, ok
}

// fill records the instances that the method was given as members before the first use of the members.
func (x *Transaction) fill() {
	if x.members != nil {
		return
	}
	x.members = make(map[rlr.UUId]State, len(x.loaded.ids))
	for i, id := range x.loaded.ids {
		x.members[id] = x.loaded.states[i]
	}
}

// At returns the state of an instance, which joins the transaction at its first use.
func (x *Transaction) At(id rlr.UUId) State {
	state, ok := x.member(id)
	if !ok && !x.load(id) {
		abandon(failure(rlr.NotFound.TypeID()))
	}
	if !ok {
		state = x.members[id]
	}
	return state
}

// Each returns the state of each instance of a list as At does.
func Each[T State](x *Transaction, ids []rlr.UUId) []T {
	out := make([]T, len(ids))
	for i, id := range ids {
		out[i] = x.At(id).(T)
	}
	return out
}

// Get returns an identifier when its instance exists, or NotFound!.
func (x *Transaction) Get(id rlr.UUId) (rlr.UUId, error) {
	id, found := x.Find(id)
	return id, missing(found)
}

// Find returns an identifier and whether its instance exists.
func (x *Transaction) Find(id rlr.UUId) (rlr.UUId, bool) {
	state, ok := x.member(id)
	if ok && state.Head().Life != archived || !ok && x.load(id) {
		return id, true
	}
	return rlr.UUId{}, false
}

// GetBy returns the identifier of the instance that holds a value in a unique field, or NotFound!.
func (x *Transaction) GetBy(field string, value any) (rlr.UUId, error) {
	id, found := x.FindBy(field, value)
	return id, missing(found)
}

// FindBy returns the identifier of the instance that holds a value in a unique field and whether one does.
func (x *Transaction) FindBy(field string, value any) (rlr.UUId, bool) {
	text, err := rlr.JSON(value)
	if err != nil {
		abandon(unavailable(err))
	}
	u := slices.Index(x.t.unique, field)
	k, err := rlr.Key(x.t.lay.keys[u], string(text))
	if err != nil {
		abandon(unavailable(err))
	}
	return x.holder(u, k)
}

// Obtain returns the identifier of the instance with the unique value of a state, and creates it when absent.
func (x *Transaction) Obtain(field string, state State) (id rlr.UUId, created bool) {
	u := slices.Index(x.t.unique, field)
	id, found := x.holder(u, x.key(u, state))
	if found {
		return id, false
	}
	return x.Create(state), true
}

// missing returns NotFound! for an instance that was not found.
func missing(found bool) error {
	if found {
		return nil
	}
	return failure(rlr.NotFound.TypeID())
}

// Create adds an instance with a state and returns its identifier, which is the same in each execution of the body.
func (x *Transaction) Create(state State) rlr.UUId {
	n := len(x.fresh)
	if n == len(x.minted) {
		x.minted = append(x.minted, rlr.NewUUId())
	}
	id := x.minted[n]
	state.Head().Id = id
	x.member(id)
	x.members[id] = state
	x.fresh = append(x.fresh, id)
	for u := range x.keys {
		x.index(u, id, state)
	}
	return id
}

// Publish adds the text of an event that the commit accepts.
func (x *Transaction) Publish(event string) { x.events = append(x.events, event) }

// plain returns a key in a form that == compares.
func plain(key any) any {
	if b, ok := key.([]byte); ok {
		return string(b)
	}
	return key
}

// key returns the key of a state in a unique field.
func (x *Transaction) key(u int, state State) any {
	rec, err := x.t.encode(state)
	if err != nil {
		abandon(unavailable(err))
	}
	k, err := x.t.lay.key(u, rec)
	if err != nil {
		abandon(unavailable(err))
	}
	return k
}

// index records the key with which an instance was created in a unique field.
func (x *Transaction) index(u int, id rlr.UUId, state State) {
	if k := x.key(u, state); k != nil {
		x.keys[u][plain(k)] = id
	}
}

// holder returns the instance that holds a key in a unique field after the writes of the method.
func (x *Transaction) holder(u int, k any) (rlr.UUId, bool) {
	if k == nil {
		return rlr.UUId{}, false
	}
	x.fill()
	if x.keys == nil {
		x.keys = make([]map[any]rlr.UUId, len(x.t.unique))
		for u := range x.keys {
			x.keys[u] = map[any]rlr.UUId{}
			for _, id := range x.fresh {
				x.index(u, id, x.members[id])
			}
		}
	}
	member := x.t.lay.unique[u]
	moved := func(s State) bool { return s.Head().Dirty.Has(member) }
	if id, ok := x.keys[u][plain(k)]; ok && !moved(x.members[id]) && x.members[id].Head().Life != archived {
		return id, true
	}
	for id, s := range x.members {
		if moved(s) && s.Head().Life != archived && plain(x.key(u, s)) == plain(k) {
			return id, true
		}
	}
	id, found, err := parsed(x.t.st.Find(context.Background(), x.t.table, keyColumn(x.t.unique[u]), k))
	if err != nil {
		abandon(unavailable(err))
	}
	if !found {
		x.reload()
		x.absent = append(x.absent, absence{u, k})
		return rlr.UUId{}, false
	}
	state, held := x.member(id)
	switch {
	case held && (moved(state) || state.Head().Life == archived):
		return rlr.UUId{}, false
	case !held && !x.load(id):
		abandon(store.ErrConflict)
	}
	at := slices.Index(x.loaded.ids, id)
	if stored, err := x.t.lay.key(u, x.loaded.records[at]); err != nil || plain(stored) != plain(k) {
		abandon(errors.Join(err, store.ErrConflict))
	}
	return id, true
}

// load adds a committed instance to the transaction, and abandons the body when an instance that it holds has changed.
func (x *Transaction) load(id rlr.UUId) bool {
	x.member(id)
	s, epoch, found := x.snapshot(id)
	if !found {
		return false
	}
	state, rec, err := x.t.decode(s.text)
	if err != nil {
		abandon(unavailable(err))
	}
	state.Head().Id = id
	x.members[id] = state
	l := &x.loaded
	l.epoch = epoch
	l.ids, l.versions = append(l.ids, id), append(l.versions, s.version)
	l.states, l.records = append(l.states, state), append(l.records, rec)
	return true
}

// snapshot returns the committed snapshot of an instance at an epoch at which the loaded instances are current.
func (x *Transaction) snapshot(id rlr.UUId) (snapshot, uint64, bool) {
	ctx, held := context.Background(), x.t.held
	if s, ok := held.held.Load(id); ok && held.epoch.Load() == x.loaded.epoch {
		return s.(snapshot), x.loaded.epoch, true
	}
	if _, found, err := held.get(ctx, id); err != nil {
		abandon(unavailable(err))
	} else if !found {
		x.reload()
		return snapshot{}, 0, false
	}
	rows, epoch := x.reload(id)
	return rows[len(rows)-1], epoch, true
}

// reload returns the snapshots of the loaded and of more instances at one epoch, where no loaded one has changed.
func (x *Transaction) reload(more ...rlr.UUId) ([]snapshot, uint64) {
	rows, epoch, found, err := x.t.held.all(context.Background(), append(slices.Clone(x.loaded.ids), more...))
	switch {
	case err != nil:
		abandon(unavailable(err))
	case !found:
		abandon(store.ErrConflict)
	}
	for i, version := range x.loaded.versions {
		if rows[i].version != version {
			abandon(store.ErrConflict)
		}
	}
	return rows, epoch
}

// changed returns the instances that the method changed and was not given.
func (x *Transaction) changed() []rlr.UUId {
	var out []rlr.UUId
	for i := x.given; i < len(x.loaded.ids); i++ {
		if x.loaded.states[i].Head().Dirty.Any() {
			out = append(out, x.loaded.ids[i])
		}
	}
	return out
}

// creations returns the change of each new instance, whose state satisfies the invariant of the type.
func (x *Transaction) creations(inv rlr.Invocation) ([]*change, error) {
	out := make([]*change, len(x.fresh))
	for i, id := range x.fresh {
		state := x.members[id]
		final, err := x.t.encode(state)
		if err != nil {
			return nil, unavailable(err)
		}
		events, err := publications(state.Head().Events)
		if err != nil {
			return nil, unavailable(err)
		}
		if state.Head().Life != archived {
			if err := x.t.holds(inv, id, state); err != nil {
				return nil, err
			}
		}
		out[i] = &change{id: id, final: final, events: events}
	}
	return out, nil
}

// attribute adds the events published without an instance to the first instance, or returns them when none exists.
func (x *Transaction) attribute(fresh, changes []*change) ([]store.Publication, error) {
	events, err := publications(x.events)
	if err != nil {
		return nil, unavailable(err)
	}
	if all := append(slices.Clone(fresh), changes...); len(all) > 0 {
		all[0].events = append(events, all[0].events...)
		return nil, nil
	}
	for _, e := range events {
		if !e.Keyed {
			os.Stderr.WriteString("ritchie runtime: an entity method of " + x.t.table + " published the event " + e.Event + " of " + e.Stream + " without an ordering key, and its transaction holds no instance that gives the key\n")
			return nil, failure(rlr.Rejected.TypeID())
		}
	}
	return events, nil
}
