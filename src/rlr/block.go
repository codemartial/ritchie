// A collection value counts the other holders of its storage, and a write to counted
// storage copies it first. The count is a plain integer, so a value that a second
// goroutine can reach is shared for all time before it does.
package rlr

import (
	"maps"
	"math"
	"reflect"
)

const shared = math.MinInt32

// holders counts the holders of a storage beyond the first and the loops that hold it, which its sole holder changes.
type holders struct {
	more int32
	pins int32
}

// sole reports whether one handle holds the storage and no loop does.
func (h *holders) sole() bool { return h != nil && h.more == 0 && h.pins == 0 }

// add counts one more holder, where a count that passes the greatest number becomes shared.
func (h *holders) add() {
	if h.more >= 0 {
		h.more++
	}
}

// drop removes one holder from a storage that is not shared for all time.
func (h *holders) drop() {
	if h != nil && h.more > 0 {
		h.more--
	}
}

// Array is the value of an array, whose zero value is empty.
type Array[T any] struct {
	items []T
	held  *holders
}

// line holds the count of an array beside the first elements, so that a small array is one allocation.
type line[B any] struct {
	holders
	items B
}

const lineItems = 7

// room returns the number of elements of a type that a line holds, by the size of an element.
func room[T any]() int {
	var zero T
	switch any(zero).(type) {
	case int64, float64, uint8, bool:
		return lineItems
	case string:
		return 3
	}
	switch size := reflect.TypeFor[T]().Size(); {
	case size == 0 || size > 32:
		return 0
	case size <= 8:
		return lineItems
	}
	return 3
}

// lined returns an empty array with room for the first elements in the allocation of its count.
func lined[T any]() Array[T] {
	switch room[T]() {
	case lineItems:
		l := new(line[[lineItems]T])
		return Array[T]{l.items[:0], &l.holders}
	case 3:
		l := new(line[[3]T])
		return Array[T]{l.items[:0], &l.holders}
	}
	return Array[T]{nil, new(holders)}
}

// NewArray returns the array that holds items, which the caller uses no more.
func NewArray[T any](items []T) Array[T] {
	if cap(items) == 0 {
		return lined[T]()
	}
	return Array[T]{items, new(holders)}
}

// ArrayOf returns the array of the elements.
func ArrayOf[T any](items ...T) Array[T] { return packed(items) }

// packed returns an array of a copy of the elements, in one allocation when a line holds them.
func packed[T any](items []T) Array[T] {
	if len(items) > room[T]() {
		return NewArray(Clone(items))
	}
	a := lined[T]()
	a.items = append(a.items, items...)
	return a
}

// Items returns the elements for reading.
func (a Array[T]) Items() []T { return a.items }

// Dup returns a second holder of the array, where clone copies an element or is nil for elements that share no storage.
func (a Array[T]) Dup(clone func(T) T) Array[T] {
	switch {
	case a.held == nil:
	case a.held.pins > 0:
		return copied(a.items, clone)
	default:
		a.held.add()
	}
	return a
}

// Move returns the array for a new holder that replaces this one, which is a copy while a loop holds the storage.
func (a Array[T]) Move(clone func(T) T) Array[T] {
	if a.pinned() {
		return copied(a.items, clone)
	}
	return a
}

// Own returns the elements for writing, after the array takes storage of its own when it shares it.
func (a *Array[T]) Own(clone func(T) T) []T {
	if h := a.held; h != nil && h.more == 0 {
		return a.items
	}
	return a.leave(clone)
}

// leave gives the array storage of its own and returns the elements.
func (a *Array[T]) leave(clone func(T) T) []T {
	left := a.held
	*a = copied(a.items, clone)
	left.drop()
	return a.items
}

// Take returns the elements for an operation that reuses their storage, which is a copy while a loop holds it.
func (a *Array[T]) Take(clone func(T) T) []T {
	items := a.Own(clone)
	if a.held.pins > 0 {
		return copied(items, clone).items
	}
	return items
}

// With returns the array of the result of an operation on what Take returned.
func (a Array[T]) With(items []T) Array[T] {
	if !a.held.sole() {
		return NewArray(items)
	}
	a.items = items
	return a
}

// Append returns the array extended by an element, in the storage of the array when no other value or loop holds it.
func (a *Array[T]) Append(v T, clone func(T) T) (Array[T], Fault) {
	if a.held.sole() && len(a.items) < cap(a.items) {
		return Array[T]{append(a.items, v), a.held}, NoFault
	}
	return a.extend(v, clone)
}

// extend is Append for storage that is shared, held, or full.
func (a *Array[T]) extend(v T, clone func(T) T) (Array[T], Fault) {
	items, fault := AppendInPlace(a.Take(clone), v, nil)
	return a.With(items), fault
}

// copied returns an array of copies of the elements, which are copied as they are when clone is nil.
func copied[T any](xs []T, clone func(T) T) Array[T] {
	a := packed(xs)
	if clone != nil {
		for i, x := range a.items {
			a.items[i] = clone(x)
		}
	}
	return a
}

// Share returns the array for the use of any goroutine, where share does so for an element or is nil for a plain one.
func (a Array[T]) Share(share func(T) T) Array[T] {
	switch {
	case a.held == nil || a.held.more < 0:
		return a
	case a.held.pins > 0:
		a = copied(a.items, share)
	case share != nil:
		for _, x := range a.items {
			share(x)
		}
	}
	a.held.more = shared
	return a
}

// Dict is the value of a dictionary as a Go map from keys to entries, whose zero value is empty.
type Dict[P comparable, E any] struct {
	items map[P]E
	held  *holders
}

// NewDict returns the dictionary that holds items, which is not nil unless a fault discards the dictionary.
func NewDict[P comparable, E any](items map[P]E) Dict[P, E] { return Dict[P, E]{items, new(holders)} }

// Items returns the entries for reading.
func (d Dict[P, E]) Items() map[P]E { return d.items }

// Dup returns a second holder of the dictionary, where clone copies an entry or is nil for a plain entry.
func (d Dict[P, E]) Dup(clone func(E) E) Dict[P, E] {
	switch {
	case d.held == nil:
	case d.held.pins > 0:
		return NewDict(copiedEntries(d.items, clone))
	default:
		d.held.add()
	}
	return d
}

// Move returns the dictionary for a new holder that replaces this one, which is a copy while a loop holds the storage.
func (d Dict[P, E]) Move(clone func(E) E) Dict[P, E] {
	if d.held != nil && d.held.pins > 0 {
		return NewDict(copiedEntries(d.items, clone))
	}
	return d
}

// Own returns the entries for writing, after the dictionary takes storage of its own when it shares it.
func (d *Dict[P, E]) Own(clone func(E) E) map[P]E {
	if h := d.held; h != nil && h.more == 0 {
		return d.items
	}
	return d.leave(clone)
}

// leave gives the dictionary storage of its own and returns the entries.
func (d *Dict[P, E]) leave(clone func(E) E) map[P]E {
	left := d.held
	if left == nil {
		*d = NewDict(map[P]E{})
		return d.items
	}
	*d = NewDict(copiedEntries(d.items, clone))
	left.drop()
	return d.items
}

// Take returns the entries for an operation that reuses their storage, which is a copy while a loop holds it.
func (d *Dict[P, E]) Take(clone func(E) E) map[P]E {
	items := d.Own(clone)
	if d.held.pins > 0 {
		return copiedEntries(items, clone)
	}
	return items
}

// With returns the dictionary of the result of an operation on what Take returned.
func (d Dict[P, E]) With(items map[P]E) Dict[P, E] {
	if !d.held.sole() {
		return NewDict(items)
	}
	d.items = items
	return d
}

// Share returns the dictionary for the use of any goroutine, where share does so for an entry and can be nil.
func (d Dict[P, E]) Share(share func(E) E) Dict[P, E] {
	switch {
	case d.held == nil || d.held.more < 0:
		return d
	case d.held.pins > 0:
		d = NewDict(copiedEntries(d.items, share))
	case share != nil:
		for _, e := range d.items {
			share(e)
		}
	}
	d.held.more = shared
	return d
}

// copiedEntries returns a copy of a map whose entries clone copies, or are copied as they are when clone is nil.
func copiedEntries[P comparable, E any](m map[P]E, clone func(E) E) map[P]E {
	if clone == nil {
		return maps.Clone(m)
	}
	return CloneDict(m, clone)
}

// Hold keeps one holder for the storage on the path to the source of a loop, which reads what its body writes.
type Hold struct{ held []*holders }

// pinned reports whether a loop holds the storage of the array.
func (a Array[T]) pinned() bool { return a.held != nil && a.held.pins > 0 }

// Pin adds the storage of the array to what a loop holds.
func (a *Array[T]) Pin(h *Hold, clone func(T) T) {
	a.Own(clone)
	h.add(a.held)
}

// Pin adds the storage of the dictionary to what a loop holds.
func (d *Dict[P, E]) Pin(h *Hold, clone func(E) E) {
	d.Own(clone)
	h.add(d.held)
}

func (h *Hold) add(s *holders) {
	s.pins++
	h.held = append(h.held, s)
}

// Close ends the hold of a loop.
func (h *Hold) Close() {
	for _, s := range h.held {
		s.pins--
	}
	h.held = nil
}
