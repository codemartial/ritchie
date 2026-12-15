// This file describes the change of an instance in an entity transaction: it
// compares the loaded and the final state by field, and it states whether the
// committed state of an instance that another commit advanced still has the
// loaded value in every field the transaction depends on.
package entity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const (
	lifeName = "life_"
	every    = "*"

	active   = 0
	frozen   = 1
	archived = 2
)

var errFrozen = errors.New("entity: the instance is frozen")

// members is the state of an instance as the JSON value of each field, where every stands in a read set for all fields of an instance and errFrozen reports a change of an instance that was loaded frozen.
type members map[string]json.RawMessage

// parse returns the members of the JSON text of a state, without the member of the events and without the lifecycle member of an active instance, which the stored text does not have.
func parse(text string) (members, error) {
	var m members
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		return nil, err
	}
	delete(m, eventsName)
	if m.life() == active {
		delete(m, lifeName)
	}
	return m, nil
}

// life returns the lifecycle state of an instance.
func (m members) life() int {
	var n int
	if raw, ok := m[lifeName]; ok && json.Unmarshal(raw, &n) != nil {
		return frozen
	}
	return n
}

// text returns the JSON text of the members, with the names in order and every value as it was given.
func (m members) text() string {
	var b strings.Builder
	b.WriteString("{")
	for i, name := range slices.Sorted(maps.Keys(m)) {
		if i > 0 {
			b.WriteString(",")
		}
		key, _ := json.Marshal(name)
		b.Write(key)
		b.WriteString(":")
		b.Write(m[name])
	}
	b.WriteString("}")
	return b.String()
}

// same reports whether two JSON values of one field are equal, where two texts that differ in the order of the members of an object or in the escapes of a string hold one value.
func same(a, b json.RawMessage) bool {
	if bytes.Equal(a, b) {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	decode := func(raw json.RawMessage) (any, bool) {
		d := json.NewDecoder(bytes.NewReader(raw))
		d.UseNumber()
		var v any
		return v, d.Decode(&v) == nil
	}
	x, okx := decode(a)
	y, oky := decode(b)
	return okx && oky && reflect.DeepEqual(x, y)
}

// change is one instance of a transaction at its commit, where version and loaded are the version and the state that the transaction loaded, base is the committed version that the commit writes over, which is zero for an instance that it does not write, next is the state that it writes, final is the state that the body left, events holds the events that the body published through the instance, and differs holds the fields whose final value differs from the loaded value.
type change struct {
	id      rlr.UUId
	version int64
	base    int64
	next    members
	loaded  members
	final   members
	events  []store.Publication
	differs []string
}

// newChange returns the change of an instance from the loaded text and the final text of its state, or errFrozen when the body changed a field of an instance that was loaded frozen, where the archival of a frozen instance is no such change.
func newChange(id rlr.UUId, version int64, loaded, final string) (*change, error) {
	events, err := published(final)
	if err != nil {
		return nil, err
	}
	c := &change{id: id, version: version, events: events}
	if c.loaded, err = parse(loaded); err != nil {
		return nil, err
	}
	if c.final, err = parse(final); err != nil {
		return nil, err
	}
	for name := range c.final {
		if !same(c.loaded[name], c.final[name]) {
			c.differs = append(c.differs, name)
		}
	}
	for name := range c.loaded {
		if _, kept := c.final[name]; !kept {
			c.differs = append(c.differs, name)
		}
	}
	slices.Sort(c.differs)
	if c.loaded.life() != active && len(c.differs) > 0 && !slices.Equal(c.differs, []string{lifeName}) {
		return nil, errFrozen
	}
	return c, nil
}

// unread reports whether the committed state of an instance holds the loaded value in every field that the transaction depends on: the fields of the read set, the lifecycle state, and the fields that the invariant reads when the transaction changed one of them, because the invariant was checked against the loaded values of the others.
func (c *change) unread(stored members, reads, invariant []string) bool {
	names := append([]string{lifeName}, reads...)
	if slices.Contains(invariant, every) && len(c.differs) > 0 || slices.ContainsFunc(c.differs, func(name string) bool { return slices.Contains(invariant, name) }) {
		names = append(names, invariant...)
	}
	for _, name := range names {
		if name == every || !same(stored[name], c.loaded[name]) {
			return false
		}
	}
	return true
}

// write stores the state of an instance at a version, or removes an archived instance, whose identifier and unique values are free afterwards.
func write(tx *store.Tx, table string, id rlr.UUId, version int64, state members) error {
	if state.life() == archived {
		return tx.Delete(table, id.String(), version)
	}
	return tx.Update(table, id.String(), version, []string{store.State}, []any{state.text()})
}

// absent reports whether the store shows that a transaction whose commit statement failed is not durable, which holds when an instance that the transaction created is not in the store.
func absent(ctx context.Context, st *store.Store, table string, fresh []*change) bool {
	for _, c := range fresh {
		if _, _, found, err := st.Load(ctx, table, c.id.String(), nil); err == nil && !found {
			return true
		}
	}
	return false
}

// uncommitted reports whether the store shows that a transaction whose commit statement failed is not durable, which holds when an instance that the transaction wrote still has the version it wrote over, because a commit stores all changes of a transaction or none and every write advances the version, and which does not hold when the transaction wrote no instance, when a read fails, or when every written instance has another version, because a later commit may have advanced it.
func uncommitted(ctx context.Context, st *store.Store, table string, changes []*change) bool {
	for _, c := range changes {
		if c.base == 0 {
			continue
		}
		version, _, found, err := st.Load(ctx, table, c.id.String(), nil)
		if err == nil && found && version == c.base {
			return true
		}
	}
	return false
}
