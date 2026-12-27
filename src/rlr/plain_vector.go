//go:build goexperiment.simd && amd64

// This file searches and compares integers with 256-bit vectors when the processor has
// AVX2.
package rlr

import (
	"simd/archsimd"
	"slices"
)

const block = 16

// search returns the lowest index of a value in a slice or -1.
func search(xs []int64, v int64) int {
	if len(xs) < block || !archsimd.X86.AVX2() {
		return searchEach(xs, v)
	}
	want := archsimd.BroadcastInt64x4(v)
	i := 0
	for ; i+block <= len(xs); i += block {
		s := xs[i : i+block]
		a := archsimd.LoadInt64x4(s).Equal(want).Or(archsimd.LoadInt64x4(s[4:]).Equal(want))
		b := archsimd.LoadInt64x4(s[8:]).Equal(want).Or(archsimd.LoadInt64x4(s[12:]).Equal(want))
		if a.Or(b).ToBits() != 0 {
			break
		}
	}
	archsimd.ClearAVXUpperBits()
	if at := searchEach(xs[i:], v); at >= 0 {
		return i + at
	}
	return -1
}

// alike reports whether two slices of one length are equal.
func alike(a, b []int64) bool {
	if len(a) < block || !archsimd.X86.AVX2() {
		return slices.Equal(a, b)
	}
	i := 0
	for ; i+block <= len(a); i += block {
		s, t := a[i:i+block], b[i:i+block]
		x := archsimd.LoadInt64x4(s).Xor(archsimd.LoadInt64x4(t)).Or(archsimd.LoadInt64x4(s[4:]).Xor(archsimd.LoadInt64x4(t[4:])))
		y := archsimd.LoadInt64x4(s[8:]).Xor(archsimd.LoadInt64x4(t[8:])).Or(archsimd.LoadInt64x4(s[12:]).Xor(archsimd.LoadInt64x4(t[12:])))
		if !x.Or(y).IsZero() {
			archsimd.ClearAVXUpperBits()
			return false
		}
	}
	archsimd.ClearAVXUpperBits()
	return slices.Equal(a[i:], b[i:])
}
