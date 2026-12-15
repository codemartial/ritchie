// This file holds the committed state of the instances of one entity type in
// memory: the process is the only writer of the table, it executes the commits
// of the type one at a time, and it replaces the copy of every instance that a
// commit wrote, so that a lookup and the conflict check of a commit do not read
// the store.
package entity

import (
	"context"
	"errors"
	"slices"
	"sync"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

// snapshot is the committed version and the stored JSON text of the state of one instance.
type snapshot struct {
	version int64
	text    string
}

// instances is the copy in memory of the committed instances of one table, where commits is held for the whole of a commit and for the read of an instance that has no copy, so that such a read cannot store a copy older than a commit, and mu guards held.
type instances struct {
	st      *store.Store
	table   string
	commits sync.Mutex
	mu      sync.RWMutex
	held    map[rlr.UUId]snapshot
}

// newInstances returns the empty copy of a table of a store.
func newInstances(st *store.Store, table string) *instances {
	return &instances{st: st, table: table, held: map[rlr.UUId]snapshot{}}
}

// get returns the committed snapshot of an instance and whether the instance exists, and reads the store only when the instance has no copy.
func (in *instances) get(ctx context.Context, id rlr.UUId) (snapshot, bool, error) {
	in.mu.RLock()
	s, ok := in.held[id]
	in.mu.RUnlock()
	if ok {
		return s, true, nil
	}
	in.commits.Lock()
	defer in.commits.Unlock()
	return in.current(ctx, id)
}

// all returns the snapshots of several instances as they were between two commits, and whether every one of them exists.
func (in *instances) all(ctx context.Context, ids []rlr.UUId) ([]snapshot, bool, error) {
	for {
		out := make([]snapshot, len(ids))
		missing := -1
		in.mu.RLock()
		for i, id := range ids {
			s, ok := in.held[id]
			if !ok {
				missing = i
				break
			}
			out[i] = s
		}
		in.mu.RUnlock()
		if missing < 0 {
			return out, true, nil
		}
		if _, found, err := in.get(ctx, ids[missing]); err != nil || !found {
			return nil, false, err
		}
	}
}

// current returns the snapshot of an instance for a caller that holds commits, and stores the copy of an instance that it read from the store.
func (in *instances) current(ctx context.Context, id rlr.UUId) (snapshot, bool, error) {
	in.mu.RLock()
	s, ok := in.held[id]
	in.mu.RUnlock()
	if ok {
		return s, true, nil
	}
	version, values, found, err := in.st.Load(ctx, in.table, id.String(), []string{store.State})
	if err != nil || !found {
		return snapshot{}, false, err
	}
	s.version = version
	s.text, _ = values[0].(string)
	in.mu.Lock()
	in.held[id] = s
	in.mu.Unlock()
	return s, true, nil
}

// plan decides, for a caller that holds commits, the version that each change is written over and the state that it writes, and returns store.ErrConflict, after which the caller executes the body again, when an instance is absent or another commit changed a field that the transaction depends on, where an instance that another commit advanced without such a change keeps the committed values of the fields that the body left as loaded and receives the others, and an instance that the body left as loaded is compared and not written.
func (in *instances) plan(ctx context.Context, changes []*change, reads, invariant []string) error {
	for _, c := range changes {
		c.base, c.next = 0, nil
		cur, found, err := in.current(ctx, c.id)
		if err != nil {
			return err
		}
		if !found {
			return store.ErrConflict
		}
		next := c.final
		if cur.version != c.version {
			committed, err := parse(cur.text)
			if err != nil {
				return err
			}
			if !c.unread(committed, reads, invariant) {
				return store.ErrConflict
			}
			for _, name := range c.differs {
				if value, kept := c.final[name]; kept {
					committed[name] = value
				} else {
					delete(committed, name)
				}
			}
			next = committed
		}
		if len(c.differs) > 0 {
			c.base, c.next = cur.version, next
		}
	}
	return nil
}

// commit stores the changes of one transaction and passes each new instance to establish, which stores it, and each instance to accept, which appends its events, inside one write transaction of the store, and replaces the copy of every instance that it wrote, where a transaction that changed no field of any instance and creates none is not compared with the committed state, and a commit whose outcome the store cannot state removes the copies of the instances that it wrote, so that the next lookup reads the store.
func (in *instances) commit(ctx context.Context, changes, fresh []*change, reads, invariant []string, establish, accept func(*store.Tx, *change) error) error {
	events := func(tx *store.Tx) error {
		for _, c := range fresh {
			if err := establish(tx, c); err != nil {
				return err
			}
		}
		for _, c := range append(slices.Clone(changes), fresh...) {
			if err := accept(tx, c); err != nil {
				return err
			}
		}
		return nil
	}
	if !written(changes) && len(fresh) == 0 {
		if !publishes(changes) {
			return nil
		}
		return in.st.Commit(ctx, events)
	}
	in.commits.Lock()
	defer in.commits.Unlock()
	if err := in.plan(ctx, changes, reads, invariant); err != nil {
		return err
	}
	err := in.st.Commit(ctx, func(tx *store.Tx) error {
		for _, c := range changes {
			if c.base == 0 {
				continue
			}
			if err := write(tx, in.table, c.id, c.base, c.next); err != nil {
				return err
			}
		}
		return events(tx)
	})
	in.mu.Lock()
	defer in.mu.Unlock()
	for _, c := range changes {
		switch {
		case c.base == 0:
		case err == nil && c.next.life() != archived:
			in.held[c.id] = snapshot{version: c.base + 1, text: c.next.text()}
		case err == nil, errors.Is(err, store.ErrUnknown), errors.Is(err, store.ErrConflict):
			delete(in.held, c.id)
		}
	}
	return err
}

// written reports whether a transaction changed a field of an instance.
func written(changes []*change) bool {
	for _, c := range changes {
		if len(c.differs) > 0 {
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
