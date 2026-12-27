package rlr

import (
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
)

type row = Array[int64]

// dupRow is the copy function of a row in an array of rows.
func dupRow(r row) row { return r.Dup(nil) }

// plain returns the elements of an array of rows as independent slices.
func plain(a Array[row]) [][]int64 {
	out := make([][]int64, len(a.Items()))
	for i, r := range a.Items() {
		out[i] = slices.Clone(r.Items())
	}
	return out
}

// deepClone is an independent copy of a slice of slices.
func deepClone(xs [][]int64) [][]int64 {
	out := make([][]int64, len(xs))
	for i, x := range xs {
		out[i] = slices.Clone(x)
	}
	return out
}

// sameRows reports whether two slices of slices have equal elements.
func sameRows(a, b [][]int64) bool {
	return slices.EqualFunc(a, b, func(x, y []int64) bool { return slices.Equal(x, y) })
}

func TestArraysAgreeWithCopiedSlices(t *testing.T) {
	t.Parallel()
	random := rand.New(rand.NewPCG(1, 2))
	var vars [4]Array[row]
	var model [4][][]int64
	for i := range vars {
		vars[i], model[i] = ArrayOf(ArrayOf[int64](1, 2), ArrayOf[int64](3)), [][]int64{{1, 2}, {3}}
	}
	for step := range 200_000 {
		a, b, v := random.IntN(4), random.IntN(4), int64(step)
		i, j := random.IntN(len(model[a])), random.IntN(len(model[b]))
		switch op := random.IntN(6); {
		case op == 0:
			vars[a], model[a] = vars[b].Dup(dupRow), deepClone(model[b])
		case op == 1:
			r := vars[b].Items()[j].Dup(nil)
			vars[a].Own(dupRow)[i], model[a][i] = r, slices.Clone(model[b][j])
		case op == 2 && len(model[a][i]) > 0:
			vars[a].Own(dupRow)[i].Own(nil)[0], model[a][i][0] = v, v
		case op == 3 && len(model[a][i]) < 6:
			r := &vars[a].Own(dupRow)[i]
			grown, _ := AppendInPlace(r.Take(nil), v, nil)
			*r, model[a][i] = r.With(grown), append(model[a][i], v)
		case op == 4 && len(model[a]) < 6:
			grown, _ := AppendInPlace(vars[a].Take(dupRow), ArrayOf(v), nil)
			vars[a], model[a] = vars[a].With(grown), append(model[a], []int64{v})
		case op == 5 && len(model[a]) > 1:
			less, _ := RemoveAtInPlace(vars[a].Take(dupRow), int64(i))
			vars[a], model[a] = vars[a].With(less), slices.Delete(model[a], i, i+1)
		}
		for k := range vars {
			if got := plain(vars[k]); !sameRows(got, model[k]) {
				t.Fatalf("step %d: variable %d = %v, want %v", step, k, got, model[k])
			}
		}
	}
}

func TestHeldArrayKeepsItsStorage(t *testing.T) {
	t.Parallel()
	xs := ArrayOf[int64](1, 2, 3)
	other := xs.Dup(nil)
	var hold Hold
	xs.Pin(&hold, nil)
	items := xs.Items()
	ys := xs.Dup(nil)
	xs.Own(nil)[1] = 9
	reversed := xs.With(ReverseInPlace(xs.Take(nil)))
	for _, c := range []struct {
		what      string
		got, want []int64
	}{
		{"loop", items, []int64{1, 9, 3}}, {"copy in the loop", ys.Items(), []int64{1, 2, 3}},
		{"copy before the loop", other.Items(), []int64{1, 2, 3}}, {"reversed", reversed.Items(), []int64{3, 9, 1}},
	} {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s = %v, want %v", c.what, c.got, c.want)
		}
	}
	hold.Close()
	if grown := xs.With(append(xs.Take(nil), 4)); grown.held != xs.held {
		t.Error("an append after the loop took a new count, want the count of the array")
	}
}

func TestZeroCollectionsAreEmptyAndWritable(t *testing.T) {
	t.Parallel()
	var a Array[int64]
	var d Dict[string, int64]
	if n, m := len(a.Dup(nil).Items()), len(d.Dup(nil).Items()); n != 0 || m != 0 {
		t.Errorf("lengths = %d, %d, want 0, 0", n, m)
	}
	a = a.With(append(a.Take(nil), 1))
	e := d.Dup(nil)
	d.Own(nil)["k"] = 1
	if len(a.Items()) != 1 || len(d.Items()) != 1 || len(e.Items()) != 0 {
		t.Errorf("items = %v, %v, %v, want one, one, none", a.Items(), d.Items(), e.Items())
	}
}

func TestDictCopiesAreIndependent(t *testing.T) {
	t.Parallel()
	d := NewDict(map[string]row{"a": ArrayOf[int64](1)})
	e := d.Dup(dupRow)
	r := e.Own(dupRow)["a"]
	r.Own(nil)[0] = 5
	e.Own(dupRow)["a"] = r
	if got, want := d.Items()["a"].Items()[0], int64(1); got != want {
		t.Errorf("original = %d, want %d", got, want)
	}
	if got, want := e.Items()["a"].Items()[0], int64(5); got != want {
		t.Errorf("copy = %d, want %d", got, want)
	}
}

func TestWritesInGoroutinesStayApart(t *testing.T) {
	t.Parallel()
	for range 200 {
		xs := ArrayOf[int64](1, 2, 3)
		var wg sync.WaitGroup
		for n := range int64(4) {
			mine := xs.Share(nil).Dup(nil)
			wg.Go(func() {
				mine.Own(nil)[0] = n
				if got := mine.Items(); got[0] != n || got[1] != 2 {
					t.Errorf("goroutine %d reads %v", n, got)
				}
			})
		}
		xs.Own(nil)[0] = 10
		wg.Wait()
		if got := xs.Items()[0]; got != 10 {
			t.Errorf("creator reads %d, want 10", got)
		}
	}
}

func TestAppendKeepsEveryHolderApart(t *testing.T) {
	appendsApart(t, "bytes", func(i int) uint8 { return uint8(i) })
	appendsApart(t, "integers", func(i int) int64 { return int64(i) })
	appendsApart(t, "decimals", func(i int) [2]int64 { return [2]int64{int64(i), 1} })
	appendsApart(t, "wide elements", func(i int) [5]int64 { return [5]int64{int64(i)} })
}

// appendsApart appends to an array that a copy of each earlier length holds and compares every copy with its elements.
func appendsApart[T comparable](t *testing.T, name string, elem func(int) T) {
	a := ArrayOf[T]()
	var held []Array[T]
	for i := range 20 {
		held = append(held, a.Dup(nil))
		a, _ = a.Append(elem(i), nil)
		if i%3 == 0 {
			a, _ = a.Append(elem(i), nil)
			a = a.With(a.Take(nil)[:len(a.Items())-1])
		}
	}
	held = append(held, a)
	for n, h := range held {
		if len(h.Items()) != n {
			t.Fatalf("%s: the copy of %d elements has %d", name, n, len(h.Items()))
		}
		for i, x := range h.Items() {
			if x != elem(i) {
				t.Errorf("%s: element %d of the copy of %d elements = %v, want %v", name, i, n, x, elem(i))
			}
		}
	}
}

func TestSharedArrayIsCopiedByEveryWrite(t *testing.T) {
	rows := ArrayOf(ArrayOf[int64](1, 2), ArrayOf[int64](3))
	shareRow := func(r Array[int64]) Array[int64] { return r.Share(nil) }
	shared := rows.Share(shareRow)
	done := make(chan bool)
	for range 4 {
		go func() {
			mine := shared.Dup(nil)
			mine.Own(dupRow)[0].Own(nil)[0]++
			done <- mine.Items()[0].Items()[0] == 2
		}()
	}
	for range 4 {
		if !<-done {
			t.Error("a write to a copy of a shared array does not add one")
		}
	}
	if got := shared.Items()[0].Items()[0]; got != 1 {
		t.Errorf("the shared array holds %d, want 1", got)
	}
}

func TestCountPastItsLimitStaysShared(t *testing.T) {
	a := ArrayOf[int64](1)
	a.held.more = 1<<31 - 1
	b := a.Dup(nil)
	b.Own(nil)[0] = 2
	if a.held.more >= 0 || a.Items()[0] != 1 {
		t.Errorf("count %d, element %d, want a shared count and 1", a.held.more, a.Items()[0])
	}
}
