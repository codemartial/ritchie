// This file holds the instances that a method of an entity creates in its transaction
// until the commit of the method stores them.
package entity

import (
	"ritchie.dev/rlr"
)

// Creation is the instances and the events that one execution of a method adds to its transaction, where ids holds the identifiers that the invocation has minted, which every execution after a conflict uses again.
type Creation struct {
	ids    []rlr.UUId
	states []any
	events []string
}

// Create adds an instance with a state and returns its identifier.
func (c *Creation) Create(state any) rlr.UUId {
	n := len(c.states)
	if n == len(c.ids) {
		c.ids = append(c.ids, rlr.NewUUId())
	}
	c.states = append(c.states, state)
	return c.ids[n]
}

// Publish adds the text of an event that the commit accepts.
func (c *Creation) Publish(event string) { c.events = append(c.events, event) }

// changes returns the change of each new instance, whose state satisfies the invariant of the type, where the first one holds the events, and raises Rejected! for events of an execution that created no instance, because no instance gives them an ordering key.
func (c *Creation) changes(t *Type, inv rlr.Invocation) ([]*change, error) {
	events, err := publications(c.events)
	if err != nil {
		return nil, unavailable(err)
	}
	out := make([]*change, len(c.states))
	for i, state := range c.states {
		text, err := t.encode(state)
		if err != nil {
			return nil, unavailable(err)
		}
		final, err := parse(text)
		if err != nil {
			return nil, unavailable(err)
		}
		if err := t.holds(inv, c.ids[i], state); err != nil {
			return nil, err
		}
		out[i] = &change{id: c.ids[i], final: final}
	}
	if len(events) == 0 {
		return out, nil
	}
	if len(out) == 0 {
		return nil, failure(rlr.Rejected.TypeID())
	}
	out[0].events = events
	return out, nil
}
