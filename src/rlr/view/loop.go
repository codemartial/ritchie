// This file implements the iterator of a loop over the rows of a query call in the
// routine that executes the loop.
package view

import "ritchie.dev/rlr"

// Loop is the iterator of one loop over the rows of a query call.
type Loop struct {
	call   func(step string, args ...any) ([]any, error)
	size   func(rows any) int
	handle any
	rows   any
	count  int
	next   int
	err    error
	ended  bool
}

// OpenLoop returns the iterator of a query call with the given arguments, whose rows have the Go type T.
func OpenLoop[T any](call func(step string, args ...any) ([]any, error), args ...any) *Loop {
	l := &Loop{call: call, size: func(rows any) int { return len(rows.(rlr.Array[T]).Items()) }}
	if opened, err := call("open_", args...); err != nil {
		l.err, l.ended = err, true
	} else {
		l.handle = opened[0]
	}
	return l
}

// More reports whether the loop has a further row, or returns the failure of the query.
func (l *Loop) More() (bool, error) {
	if l.next == l.count && !l.ended {
		batch, err := l.call("next_", l.handle)
		if err != nil {
			l.err, l.ended = err, true
		} else {
			l.rows, l.next = batch[0], 0
			l.count = l.size(l.rows)
			l.ended = l.count == 0
		}
	}
	err := l.err
	l.err = nil
	return l.next < l.count, err
}

// Row returns the row that More found.
func Row[T any](l *Loop) T {
	l.next++
	return l.rows.(rlr.Array[T]).Items()[l.next-1]
}

// Close ends the iterator and releases the cursor that the unit of the query holds for it.
func (l *Loop) Close() {
	if l == nil || l.handle == nil {
		return
	}
	_, _ = l.call("close_", l.handle)
	l.handle, l.rows, l.err = nil, nil, nil
	l.next, l.count, l.ended = 0, 0, true
}
