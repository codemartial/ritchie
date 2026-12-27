package rlr

import (
	"slices"
	"testing"
)

func TestBlockOperationsAgreeWithLoops(t *testing.T) {
	for n := range 70 {
		xs := make([]int64, n)
		for i := range xs {
			xs[i] = int64(i%40) << 32
		}
		for at := range 41 {
			v := int64(at) << 32
			if got, _ := find(xs, v); got != slices.Index(xs, v) {
				t.Fatalf("find in %d elements = %d, want %d", n, got, slices.Index(xs, v))
			}
		}
		same := slices.Clone(xs)
		if !EqualSlices(xs, same, Equal[int64]) {
			t.Fatalf("equal arrays of %d elements differ", n)
		}
		if n > 0 {
			if same[n-1]++; EqualSlices(xs, same, Equal[int64]) {
				t.Fatalf("arrays of %d elements that differ in the last are equal", n)
			}
		}
		filled, _ := Fill(int16(-3), int64(n), Same[int16])
		if len(filled) != n || slices.ContainsFunc(filled, func(x int16) bool { return x != -3 }) {
			t.Fatalf("Fill of %d elements = %v", n, filled)
		}
	}
}
