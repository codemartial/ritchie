//go:build !goexperiment.simd || !amd64

// This file searches and compares integers one at a time.
package rlr

import "slices"

// search returns the lowest index of a value in a slice or -1.
func search(xs []int64, v int64) int { return searchEach(xs, v) }

// alike reports whether two slices of one length are equal.
func alike(a, b []int64) bool { return slices.Equal(a, b) }
