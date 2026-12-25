// This file describes the change of an instance in an entity transaction: it holds
// the stored text of a state with the range of each field, compares two texts by
// field, and builds the text that a commit stores.
package entity

import (
	"context"
	"errors"
	"strconv"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const VerifyStoresEnv = "RITCHIE_VERIFY_STORES"

const (
	lifeName = `"life_":`

	active   = 0
	frozen   = 1
	archived = 2
)

var errFrozen = errors.New("entity: the instance is frozen")

// layout is the member order of the stored state of one entity type, with its lifecycle member and its columns.
type layout struct {
	names   []string
	widths  []uint8
	life    int
	unique  []int
	keys    []string
	columns []string
}

// keyColumn returns the name of the column that holds the key of a unique field.
func keyColumn(field string) string { return "key." + field }

// key returns the key of unique field u in a record.
func (l *layout) key(u int, r record) (any, error) {
	return rlr.Key(l.keys[u], r.value(l.unique[u]))
}

// values returns the column values of a record: its text, and the key of each unique field.
func (l *layout) values(r record) ([]any, error) {
	out := make([]any, 1, 1+len(l.unique))
	out[0] = r.text
	for u := range l.unique {
		k, err := l.key(u, r)
		if err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, nil
}

// rekeyed returns the key columns of the unique fields that a change stored to.
func (l *layout) rekeyed(c *change) []string {
	var out []string
	for u, k := range l.unique {
		if c.changed.Has(k) {
			out = append(out, l.columns[1+u])
		}
	}
	return out
}

// record is the stored text of a state with the range of each member value, where an absent member has an empty range.
type record struct {
	text  string
	spans []rlr.Span
}

// value returns the text of the value of member k.
func (r record) value(k int) string { return r.text[r.spans[k].Start:r.spans[k].End] }

// scan returns the record of a stored text.
func (l *layout) scan(text string) (record, error) {
	rec := record{text: text, spans: make([]rlr.Span, len(l.names))}
	var r rlr.Reader
	return rec, r.Spans(text, l.names, rec.spans)
}

// stage returns the lifecycle state of a record.
func (l *layout) stage(r record) int {
	text := r.value(l.life)
	if text == "" {
		return active
	}
	n, err := strconv.Atoi(text)
	if err != nil {
		return frozen
	}
	return n
}

// join returns the text of a state from the value that pick returns for each member, without the empty ones.
func (l *layout) join(pick func(k int) string) string {
	b := []byte{'{'}
	for k, name := range l.names {
		v := pick(k)
		if v == "" {
			continue
		}
		if len(b) > 1 {
			b = append(b, ',')
		}
		b = append(b, name...)
		b = append(b, v...)
	}
	return string(append(b, '}'))
}

// plain returns the text of a state without its lifecycle member.
func (l *layout) plain(r record) string {
	return l.join(func(k int) string {
		if k == l.life {
			return ""
		}
		return r.value(k)
	})
}

// change is one instance of a transaction at its commit.
type change struct {
	id      rlr.UUId
	version int64
	base    int64
	next    record
	loaded  record
	final   record
	changed rlr.Fields
	events  []store.Publication
}

// newChange returns the change of an instance from its loaded state, its final state, and the fields stored to.
func (l *layout) newChange(id rlr.UUId, version int64, loaded, final record, stored rlr.Fields, events []store.Publication) (*change, error) {
	c := &change{id: id, version: version, loaded: loaded, final: final, changed: stored, events: events}
	only := c.changed
	only[l.life>>6] &^= 1 << (l.life & 63)
	if l.stage(loaded) != active && only.Any() {
		return nil, errFrozen
	}
	return c, nil
}

// unrecorded returns the name of a member whose value a body changed without a recorded store, or the empty text.
func (l *layout) unrecorded(c *change) string {
	for k, name := range l.names {
		if !c.changed.Has(k) && c.loaded.value(k) != c.final.value(k) {
			return name[1 : len(name)-2]
		}
	}
	return ""
}

// unread reports whether the committed state of an instance holds the loaded value in every field depended on.
func (l *layout) unread(c *change, committed record, reads, invariant *rlr.Fields) bool {
	checks := c.changed.Meets(invariant)
	for k := range l.names {
		if (k == l.life || reads.Has(k) || checks && invariant.Has(k)) && committed.value(k) != c.loaded.value(k) {
			return false
		}
	}
	return true
}

// merged returns a committed state with the changed fields of a change, where a field of deltas takes a sum.
func (l *layout) merged(c *change, committed record, deltas *rlr.Fields) (record, error) {
	var fault error
	text := l.join(func(k int) string {
		switch {
		case !c.changed.Has(k):
			return committed.value(k)
		case !deltas.Has(k):
			return c.final.value(k)
		}
		sum, err := l.sum(k, committed.value(k), c.loaded.value(k), c.final.value(k))
		if err != nil {
			fault = err
		}
		return sum
	})
	if fault != nil {
		return record{}, fault
	}
	return l.scan(text)
}

// sum returns the text of committed + final - loaded, wrapped to the width of integer field k.
func (l *layout) sum(k int, committed, loaded, final string) (string, error) {
	var n [3]int64
	for i, text := range []string{committed, loaded, final} {
		var err error
		if n[i], err = strconv.ParseInt(text, 10, 64); err != nil {
			return "", err
		}
	}
	sum := n[0] + n[2] - n[1]
	switch l.widths[k] {
	case 8:
		sum = int64(int8(sum))
	case 16:
		sum = int64(int16(sum))
	case 32:
		sum = int64(int32(sum))
	}
	return strconv.FormatInt(sum, 10), nil
}

// write stores the state of an instance at a version, or removes an archived instance.
func (l *layout) write(tx *store.Tx, table string, id rlr.UUId, version int64, state record) error {
	if l.stage(state) == archived {
		return tx.Delete(table, id.String(), version)
	}
	values, err := l.values(state)
	if err != nil {
		return err
	}
	return tx.Update(table, id.String(), version, l.columns, values)
}

// unstored reports whether the store shows that a transaction whose commit statement failed is not durable.
func (t *Type) unstored(ctx context.Context, st *store.Store, table string, fresh []*change) bool {
	for _, c := range fresh {
		if t.lay.stage(c.final) == archived {
			continue
		}
		if _, _, found, err := st.Load(ctx, table, c.id.String(), nil); err == nil && !found {
			return true
		}
	}
	return false
}

// uncommitted reports whether the store shows that a transaction whose commit statement failed is not durable.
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
