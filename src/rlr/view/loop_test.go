// This file tests the iterator of a loop over the rows of a query call against a
// unit that serves two batches and then fails or ends.
package view

import (
	"errors"
	"slices"
	"testing"

	"ritchie.dev/rlr"
)

var errLost = errors.New("lost")

// served returns a loop over a unit whose fetches yield the given batches, and the steps that the loop calls.
func served(batches [][]int, last error) (*Loop, *[]string) {
	steps := &[]string{}
	return OpenLoop[int](func(step string, _ ...any) ([]any, error) {
		*steps = append(*steps, step)
		switch {
		case step == "open_":
			return []any{int64(1)}, nil
		case step != "next_":
			return nil, nil
		case len(batches) > 0:
			rows := batches[0]
			batches = batches[1:]
			return []any{rlr.NewArray(rows)}, nil
		}
		return []any{rlr.Array[int]{}}, last
	}), steps
}

func TestLoopReadsEveryRowBeforeItEnds(t *testing.T) {
	tests := []struct {
		fact  string
		last  error
		fails int
	}{
		{"a fetch without a row ends the loop", nil, 0},
		{"a failed fetch gives one failure and then ends the loop", errLost, 1},
	}
	for _, tt := range tests {
		l, steps := served([][]int{{1, 2}, {3}}, tt.last)
		var rows []int
		fails := 0
		for {
			more, err := l.More()
			if err != nil {
				fails++
			} else if !more {
				break
			} else {
				rows = append(rows, Row[int](l))
			}
		}
		l.Close()
		l.Close()
		if !slices.Equal(rows, []int{1, 2, 3}) || fails != tt.fails {
			t.Errorf("%s: rows %v, failures %d", tt.fact, rows, fails)
		}
		if want := []string{"open_", "next_", "next_", "next_", "close_"}; !slices.Equal(*steps, want) {
			t.Errorf("%s: steps %v, want %v", tt.fact, *steps, want)
		}
	}
}

func TestLoopReportsFailedOpenAtFirstRow(t *testing.T) {
	l := OpenLoop[int](func(string, ...any) ([]any, error) { return nil, errLost })
	if more, err := l.More(); more || err != errLost {
		t.Errorf("the first test for a row gives %t and %v", more, err)
	}
	if more, err := l.More(); more || err != nil {
		t.Errorf("the second test for a row gives %t and %v", more, err)
	}
}

func TestClosedLoopHasNoRow(t *testing.T) {
	l, _ := served([][]int{{1, 2}}, nil)
	if more, err := l.More(); !more || err != nil {
		t.Fatalf("the loop finds no row: %v", err)
	}
	l.Close()
	if more, err := l.More(); more || err != nil {
		t.Errorf("a closed loop gives %t and %v", more, err)
	}
}
