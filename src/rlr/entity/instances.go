// This file holds the committed state of the instances of one entity type in
// memory and describes the request that a transaction submits to the commit loop
// of the store. The loop is the only writer of the table and of the copies: it
// publishes the copies of one request between an odd and an even value of epoch,
// it replaces a copy that a search for a key finds to be older than the stored
// instance, and pending holds the states of the batch that it is executing, so a
// lookup and the conflict check of a commit read the copies without a lock.
package entity

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// snapshot is the committed version and the stored text of one instance, where version 0 marks a removed one.
type snapshot struct {
	version int64
	text    string
}

// instances is the copy in memory of the committed instances of one table, which the commit loop alone writes.
type instances struct {
	st      *store.Store
	table   string
	lay     *layout
	held    sync.Map
	epoch   atomic.Uint64
	pending map[rlr.UUId]snapshot
}

// newInstances returns the empty copy of a table of a store.
func newInstances(st *store.Store, table string, lay *layout) *instances {
	return &instances{st: st, table: table, lay: lay, pending: map[rlr.UUId]snapshot{}}
}

// get returns the committed snapshot of an instance and whether the instance exists.
func (in *instances) get(ctx context.Context, id rlr.UUId) (snapshot, bool, error) {
	if s, ok := in.held.Load(id); ok {
		return s.(snapshot), true, nil
	}
	r := &request{in: in, wanted: id, wants: true}
	if err := in.st.Submit(ctx, r.do, r.after); err != nil {
		return snapshot{}, false, err
	}
	return r.got, r.got.version != 0, nil
}

// locate returns the instance that holds a key in unique field u with its snapshot, and brings an older copy up to date.
func (in *instances) locate(ctx context.Context, u int, key any) (rlr.UUId, snapshot, bool, error) {
	column := in.lay.columns[1+u]
	id, version, found, err := parsed(in.st.Find(ctx, in.table, column, key))
	if err != nil {
		return rlr.UUId{}, snapshot{}, false, err
	}
	if held, ok := in.held.Load(id); found && ok && held.(snapshot).version == version {
		return id, held.(snapshot), true, nil
	}
	r := &request{in: in, column: column, key: key, wants: true}
	if err := in.st.Submit(ctx, r.do, r.after); err != nil {
		return rlr.UUId{}, snapshot{}, false, err
	}
	return r.wanted, r.got, r.got.version != 0, nil
}

// all returns the snapshots of several instances at one epoch between two commits, and whether all exist.
func (in *instances) all(ctx context.Context, ids []rlr.UUId) ([]snapshot, uint64, bool, error) {
	out := make([]snapshot, len(ids))
	for {
		before := in.epoch.Load()
		missing := -1
		for i, id := range ids {
			s, ok := in.held.Load(id)
			if !ok {
				missing = i
				break
			}
			out[i] = s.(snapshot)
		}
		switch {
		case missing >= 0:
			if _, found, err := in.get(ctx, ids[missing]); err != nil || !found {
				return nil, 0, false, err
			}
		case before&1 == 0 && in.epoch.Load() == before:
			return out, before, true, nil
		}
	}
}

// fetched is a snapshot that a request read from the store.
type fetched struct {
	id rlr.UUId
	s  snapshot
}

// request is the work of one transaction, or of one lookup by an identifier or by a key, on the commit loop.
type request struct {
	in        *instances
	column    string
	key       any
	wanted    rlr.UUId
	wants     bool
	got       snapshot
	changes   []*change
	fresh     []*change
	loose     []store.Publication
	absent    []absence
	reads     *rlr.Fields
	invariant *rlr.Fields
	deltas    *rlr.Fields
	establish func(*store.Tx, *change) error
	accept    func(*store.Tx, *change) error
	fetches   []fetched
	planned   bool
	expired   func() error
}

// current returns the snapshot of an instance as the batch has left it.
func (r *request) current(tx *store.Tx, id rlr.UUId) (snapshot, bool, error) {
	in := r.in
	if s, ok := in.pending[id]; ok {
		return s, s.version != 0, nil
	}
	if s, ok := in.held.Load(id); ok {
		return s.(snapshot), true, nil
	}
	return r.fetch(tx, id)
}

// fetch returns the snapshot of an instance from the store and keeps it as the copy of the instance.
func (r *request) fetch(tx *store.Tx, id rlr.UUId) (snapshot, bool, error) {
	in := r.in
	version, values, found, err := tx.Load(context.Background(), in.table, id.String(), []string{store.State})
	if err != nil || !found {
		return snapshot{}, false, err
	}
	s := snapshot{version: version}
	s.text, _ = values[0].(string)
	in.pending[id] = s
	r.fetches = append(r.fetches, fetched{id, s})
	return s, true, nil
}

// search returns the instance that holds a key in a column with its snapshot, and replaces an older copy.
func (r *request) search(tx *store.Tx, column string, key any) (rlr.UUId, snapshot, bool, error) {
	id, version, found, err := parsed(tx.Find(context.Background(), r.in.table, column, key))
	if err != nil || !found {
		return rlr.UUId{}, snapshot{}, false, err
	}
	s, found, err := r.current(tx, id)
	if err == nil && s.version < version {
		s, found, err = r.fetch(tx, id)
	}
	return id, s, found, err
}

// plan decides the version and the state that each change writes, after no key that the method missed has a holder.
func (r *request) plan(tx *store.Tx) error {
	lay := r.in.lay
	for _, a := range r.absent {
		_, _, taken, err := tx.Find(context.Background(), r.in.table, lay.columns[1+a.field], a.key)
		if err != nil {
			return err
		}
		if taken {
			return store.ErrConflict
		}
	}
	for _, c := range r.changes {
		c.base, c.next = 0, record{}
		cur, found, err := r.current(tx, c.id)
		if err != nil {
			return err
		}
		if !found {
			return store.ErrConflict
		}
		next := c.final
		if cur.version != c.version {
			committed, err := lay.scan(cur.text)
			if err != nil {
				return err
			}
			if !lay.unread(c, committed, r.reads, r.invariant) {
				return store.ErrConflict
			}
			if next, err = lay.merged(c, committed, r.deltas); err != nil {
				return err
			}
		}
		if c.changed.Any() {
			c.base, c.next = cur.version, next
		}
	}
	return nil
}

// do executes the request inside the transaction of its batch.
func (r *request) do(tx *store.Tx) error {
	in := r.in
	if r.wants {
		var err error
		if r.column != "" {
			r.wanted, r.got, _, err = r.search(tx, r.column, r.key)
		} else {
			r.got, _, err = r.current(tx, r.wanted)
		}
		return err
	}
	if err := r.plan(tx); err != nil {
		return err
	}
	if r.expired != nil {
		if err := r.expired(); err != nil {
			return err
		}
	}
	r.planned = true
	if err := r.write(tx); err != nil {
		return err
	}
	for _, c := range r.fresh {
		if err := r.establish(tx, c); err != nil {
			return err
		}
	}
	for _, c := range append(slices.Clone(r.changes), r.fresh...) {
		if err := r.accept(tx, c); err != nil {
			return err
		}
	}
	if len(r.loose) > 0 {
		if err := r.accept(tx, &change{events: r.loose}); err != nil {
			return err
		}
	}
	for _, c := range r.changes {
		switch {
		case c.base == 0:
		case in.lay.stage(c.next) == archived:
			in.pending[c.id] = snapshot{}
		default:
			in.pending[c.id] = snapshot{version: c.base + 1, text: c.next.text}
		}
	}
	return nil
}

// write stores the planned changes so that a unique value which one instance releases is free when another takes it.
func (r *request) write(tx *store.Tx) error {
	in := r.in
	var updates []*change
	movers := 0
	for _, c := range r.changes {
		switch {
		case c.base == 0:
		case in.lay.stage(c.next) == archived:
			if err := in.lay.write(tx, in.table, c.id, c.base, c.next); err != nil {
				return err
			}
		default:
			updates = append(updates, c)
			if len(in.lay.rekeyed(c)) > 0 {
				movers++
			}
		}
	}
	for _, c := range updates {
		if columns := in.lay.rekeyed(c); movers > 1 && len(columns) > 0 {
			if err := tx.Vacate(in.table, c.id.String(), c.base, columns); err != nil {
				return err
			}
		}
	}
	for _, c := range updates {
		if err := in.lay.write(tx, in.table, c.id, c.base, c.next); err != nil {
			return err
		}
	}
	return nil
}

// after replaces the copy of every instance that the request read from the store or wrote.
func (r *request) after(err error) {
	in := r.in
	in.epoch.Add(1)
	for _, f := range r.fetches {
		delete(in.pending, f.id)
		if err == nil {
			in.held.Store(f.id, f.s)
		}
	}
	for _, c := range r.changes {
		if c.base == 0 || !r.planned {
			continue
		}
		delete(in.pending, c.id)
		switch {
		case err == nil && in.lay.stage(c.next) != archived:
			in.held.Store(c.id, snapshot{version: c.base + 1, text: c.next.text})
		case err == nil, errors.Is(err, store.ErrUnknown), errors.Is(err, store.ErrConflict):
			in.held.Delete(c.id)
		}
	}
	in.epoch.Add(1)
}

// commit stores the changes of one transaction and passes each new instance to establish.
func (in *instances) commit(ctx context.Context, r *request) error {
	if !written(r.changes) && len(r.absent) == 0 && len(r.fresh) == 0 && len(r.loose) == 0 && !publishes(r.changes) && !publishes(r.fresh) {
		return nil
	}
	r.in = in
	if r.stale() {
		return store.ErrConflict
	}
	return in.st.Submit(ctx, r.do, r.after)
}

// stale reports whether a published copy already conflicts with a change of the request.
func (r *request) stale() bool {
	lay := r.in.lay
	for _, c := range r.changes {
		s, ok := r.in.held.Load(c.id)
		if !ok || s.(snapshot).version == c.version {
			continue
		}
		committed, err := lay.scan(s.(snapshot).text)
		if err == nil && !lay.unread(c, committed, r.reads, r.invariant) {
			return true
		}
	}
	return false
}

// written reports whether a transaction changed a field of an instance.
func written(changes []*change) bool {
	for _, c := range changes {
		if c.changed.Any() {
			return true
		}
	}
	return false
}

// publishes reports whether a transaction published an event.
func publishes(changes []*change) bool {
	for _, c := range changes {
		if len(c.events) > 0 {
			return true
		}
	}
	return false
}
