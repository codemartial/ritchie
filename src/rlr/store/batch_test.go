package store

import (
	"context"
	"errors"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// notes returns a store in memory with a table of notes.
func notes(t *testing.T) *Store {
	t.Helper()
	s, err := Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Define("Note", []Column{{Name: "text", Type: "TEXT", Unique: true}}); err != nil {
		t.Fatal(err)
	}
	return s
}

// note returns the work that inserts a note.
func note(id, text string) func(*Tx) error {
	return func(tx *Tx) error { return tx.Insert("Note", id, []string{"text"}, []any{text}) }
}

func TestBatchSharesOneTransaction(t *testing.T) {
	s := notes(t)
	ctx := context.Background()
	const pieces = 3
	first := make(chan struct{})
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		s.Submit(ctx, func(*Tx) error {
			close(first)
			<-release
			return nil
		}, nil)
	})
	<-first
	var order []string
	failed := errors.New("this piece fails")
	outcomes := make([]error, pieces)
	for i, id := range []string{"a", "b", "c"} {
		do := note(id, id)
		if id == "b" {
			do = func(tx *Tx) error {
				if err := note("b", "b")(tx); err != nil {
					return err
				}
				return failed
			}
		}
		wg.Go(func() {
			outcomes[i] = s.Submit(ctx, do, func(error) { order = append(order, id) })
		})
	}
	for len(s.queue) < pieces {
		runtime.Gosched()
	}
	close(release)
	wg.Wait()
	if outcomes[0] != nil || !errors.Is(outcomes[1], failed) || outcomes[2] != nil {
		t.Fatalf("the outcomes are %v, want the failure of the second piece alone", outcomes)
	}
	if len(order) != pieces {
		t.Fatalf("the loop reported %v, want one report for each piece", order)
	}
	for _, id := range []string{"a", "b", "c"} {
		_, _, found, err := s.Load(ctx, "Note", id, nil)
		if err != nil || found != (id != "b") {
			t.Errorf("the note %s: found %t, %v", id, found, err)
		}
	}
}

func TestReportsFollowQueueOrder(t *testing.T) {
	s := notes(t)
	ctx := context.Background()
	var done, reported []int
	for i := range 20 {
		err := s.Submit(ctx, func(*Tx) error {
			done = append(done, i)
			return nil
		}, func(error) { reported = append(reported, i) })
		if err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(done, reported) || !slices.IsSorted(done) || len(done) != 20 {
		t.Fatalf("the loop executed %v and reported %v", done, reported)
	}
}

func TestConcurrentSubmissionsAllCommit(t *testing.T) {
	s := notes(t)
	ctx := context.Background()
	const writers, rounds = 16, 20
	var wg sync.WaitGroup
	errs := make(chan error, writers*rounds)
	for w := range writers {
		wg.Go(func() {
			for r := range rounds {
				id := string(rune('a'+w)) + string(rune('a'+r))
				if err := s.Submit(ctx, note(id, id), nil); err != nil {
					errs <- err
				}
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	taken := s.Submit(ctx, note("zz", "aa"), nil)
	if !errors.Is(taken, ErrDuplicate) {
		t.Fatalf("a note with a text that is taken gave %v, want ErrDuplicate", taken)
	}
}

func TestSubmitAfterCloseIsRefused(t *testing.T) {
	s := notes(t)
	if err := s.Submit(context.Background(), note("a", "a"), nil); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if err := s.Submit(context.Background(), note("b", "b"), nil); !errors.Is(err, ErrClosed) {
		t.Fatalf("got %v, want ErrClosed", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := notes(t).Submit(ctx, func(*Tx) error { return nil }, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("a submission whose context has ended gave %v, want its error", err)
	}
}
