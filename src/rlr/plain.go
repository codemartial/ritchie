// This file holds the operations on arrays of integers and bytes that compare or copy
// several elements with one instruction.
package rlr

import (
	"bytes"
	"slices"
)

// find returns the lowest index of a value in a slice or -1, or false for an element type without a block operation.
func find[T any](xs []T, v T) (int, bool) {
	switch xs := any(xs).(type) {
	case []int64:
		return search(xs, any(v).(int64)), true
	case []uint8:
		return bytes.IndexByte(xs, any(v).(uint8)), true
	}
	return 0, false
}

// same reports whether two slices of one length are equal, or false for an element type without a block operation.
func same[T any](a, b []T) (equal, ok bool) {
	switch a := any(a).(type) {
	case []int64:
		return alike(a, any(b).([]int64)), true
	case []uint8:
		return bytes.Equal(a, any(b).([]uint8)), true
	}
	return false, false
}

// searchEach is search by one element at a time.
func searchEach(xs []int64, v int64) int { return slices.Index(xs, v) }

// spread fills a slice with its first element by copies of doubling length.
func spread[T any](xs []T) {
	for n := 1; n < len(xs); n *= 2 {
		copy(xs[n:], xs[:n])
	}
}
