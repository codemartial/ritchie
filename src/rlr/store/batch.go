// This file executes the submitted work of a store on one goroutine, the commit
// loop: the work that is present together shares one database transaction, each
// piece inside its own savepoint, so that one commit makes a whole batch durable.
// An error of a piece undoes that piece alone, and the loop reports the outcome
// of every piece, in the order of the batch, before any submission returns.
package store

import (
	"context"
	"errors"
	"sync"
)

const (
	batchLimit = 512
	queueSize  = 1024
)

var ErrClosed = errors.New("store: the store is closed")

// loop is the state of the commit loop of a store.
type loop struct {
	queue   chan *work
	start   sync.Once
	closing sync.Once
	stop    chan struct{}
	stopped chan struct{}
}

// newLoop returns a commit loop that starts with the first submission.
func newLoop() loop {
	return loop{queue: make(chan *work, queueSize), stop: make(chan struct{}), stopped: make(chan struct{})}
}

// halt ends the commit loop and returns when it executes no batch.
func (l *loop) halt() {
	l.closing.Do(func() { close(l.stop) })
	l.start.Do(func() { close(l.stopped) })
	<-l.stopped
}

// work is one submission to the commit loop with its outcome.
type work struct {
	ctx   context.Context
	do    func(*Tx) error
	after func(error)
	err   error
	done  chan struct{}
}

// Submit executes do in the transaction of a batch, calls after with the outcome, and returns after the commit.
func (s *Store) Submit(ctx context.Context, do func(*Tx) error, after func(error)) error {
	s.start.Do(func() { go s.serve() })
	w := &work{ctx: ctx, do: do, after: after, done: make(chan struct{})}
	select {
	case s.queue <- w:
	case <-ctx.Done():
		return ctx.Err()
	case <-s.stop:
		return ErrClosed
	}
	select {
	case <-w.done:
		return w.err
	case <-s.stopped:
	}
	select {
	case <-w.done:
		return w.err
	default:
		return ErrClosed
	}
}

// serve executes the batches of the queue until the store closes.
func (s *Store) serve() {
	defer close(s.stopped)
	batch := make([]*work, 0, batchLimit)
	for {
		select {
		case w := <-s.queue:
			batch = append(batch[:0], w)
		case <-s.stop:
			return
		}
	fill:
		for len(batch) < batchLimit {
			select {
			case w := <-s.queue:
				batch = append(batch, w)
			default:
				break fill
			}
		}
		s.execute(batch)
		clear(batch)
	}
}

// execute executes one batch in one database transaction and reports the outcome of each submission.
func (s *Store) execute(batch []*work) {
	err := s.together(batch)
	for _, w := range batch {
		if w.err == nil {
			w.err = err
		}
		if w.after != nil {
			w.after(w.err)
		}
	}
	for _, w := range batch {
		close(w.done)
	}
}
