// This file holds the copies of entity instances that an invocation reads without
// a call, and the calls that give and refresh them.
package rlr

import (
	"slices"
	"sync"

	"ritchie.dev/rlr/mesh"
)

const CopyMethod = "copy_"

// Instance is the identity of an entity instance with its stored state.
type Instance = mesh.Instance

// copies holds at most one copy of each instance for the scopes of one invocation.
type copies struct {
	mu   sync.Mutex
	held map[UUId]Instance
}

// of returns the copies of instances and the instances that have none.
func (c *copies) of(ids []UUId) (held map[UUId]Instance, absent []UUId) {
	c.mu.Lock()
	defer c.mu.Unlock()
	held = make(map[UUId]Instance, len(ids))
	for _, id := range ids {
		if v, found := c.held[id]; found {
			held[id] = v
		} else {
			absent = append(absent, id)
		}
	}
	return held, absent
}

// add replaces the copies of instances.
func (c *copies) add(given []Instance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held == nil {
		c.held = map[UUId]Instance{}
	}
	for _, v := range given {
		c.held[v.ID] = v
	}
}

// discard removes the copies of instances.
func (c *copies) discard(ids []UUId) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		delete(c.held, id)
	}
}

// clear removes every copy.
func (c *copies) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	clear(c.held)
}

// Participants returns the identities of the participants of a call, where some are elements of arrays.
func Participants(ids []UUId, arrays ...[]UUId) []UUId {
	return append(ids, slices.Concat(arrays...)...)
}

// Local returns the copy of an instance on which the scope executes a method, and whether the scope executes on copies.
func (s *Scope) Local(id UUId) (held Instance, found, reads bool) {
	if s == nil || s.local == nil {
		return Instance{}, false, false
	}
	held, found = s.local[id]
	return held, found, true
}

// Wants reports whether the caller of the invocation asked for copies.
func (s *Scope) Wants() bool { return s != nil && s.asked != nil && s.asked.Wants }

// Later returns the instances of the invocation that its caller may read after it.
func (s *Scope) Later() []UUId {
	if s == nil || s.asked == nil {
		return nil
	}
	return s.asked.Later
}

// Give adds a copy to the response of the invocation when its caller asked for copies.
func (s *Scope) Give(id UUId, state string) {
	if s.Wants() || len(s.Later()) > 0 {
		r := s.replying()
		r.Held = append(r.Held, Instance{ID: id, State: state})
	}
}

// Stale adds the instances that the invocation changed and did not receive as participants to its response.
func (s *Scope) Stale(ids []UUId) {
	if s != nil && len(ids) > 0 {
		r := s.replying()
		r.Stale = append(r.Stale, ids...)
	}
}

// replying returns the part of the response about copies, which it makes on first use.
func (s *Scope) replying() *mesh.CopyReply {
	if s.reply == nil {
		s.reply = &mesh.CopyReply{}
	}
	return s.reply
}

// Obtain sends a call that yields a reference as Call does and replaces the copy of its instance.
func (s *Scope) Obtain(dst Locator, method string, mutates bool, args []any) ([]any, error) {
	r, err := s.send(dst, mutates, mesh.Request{Method: method, Args: args, Copies: &mesh.CopyRequest{Wants: true}})
	if err != nil {
		return nil, err
	}
	if len(r.Results) > 0 {
		s.copies.discard([]UUId{r.Results[0].(UUId)})
	}
	if r.Copies != nil {
		s.copies.add(r.Copies.Held)
	}
	return r.Results, nil
}

// Change sends a call as Call does and replaces the copies of its participants by the new states of those read later.
func (s *Scope) Change(dst Locator, method string, mutates bool, participants, later []UUId, args []any) ([]any, error) {
	req := mesh.Request{Method: method, Args: args}
	if len(later) > 0 {
		req.Copies = &mesh.CopyRequest{Later: later}
	}
	r, err := s.send(dst, mutates, req)
	if err != nil && TypeIDOf(err.(RitchieError)) == Unverified.TypeID() {
		s.copies.clear()
	}
	s.copies.discard(participants)
	if r.Copies != nil {
		s.copies.discard(r.Copies.Stale)
		s.copies.add(r.Copies.Held)
	}
	return r.Results, err
}

// Read executes a method that only reads on the copies of its participants, and obtains the copies that are absent.
func (s *Scope) Read(dst Locator, participants []UUId, args []any, body func(Invocation, []any) ([]any, error)) ([]any, error) {
	if s.halted() {
		return nil, failureOf(mesh.Expired(), false)
	}
	held, absent := s.copies.of(participants)
	if len(absent) > 0 {
		r, err := s.send(dst, false, mesh.Request{Method: CopyMethod, Args: []any{absent}, Copies: &mesh.CopyRequest{Wants: true}})
		if err != nil {
			return nil, err
		}
		if r.Copies != nil {
			s.copies.add(r.Copies.Held)
			for _, v := range r.Copies.Held {
				held[v.ID] = v
			}
		}
	}
	reader := &Scope{inv: s.inv, ctx: s.ctx, copies: s.copies, local: held}
	var results []any
	var err error = NewError(Rejected.TypeID(), nil)
	guarded(s.inv.Contains(), func() int {
		results, err = body(reader, args)
		return 0
	})
	if err != nil && s.halted() {
		return nil, failureOf(mesh.Expired(), false)
	}
	return results, err
}
