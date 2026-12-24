package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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

// benchStore returns a store on a file with one note, in the directory of BENCH_DIR or in a temporary one.
func benchStore(b *testing.B) *Store {
	b.Helper()
	dir := os.Getenv("BENCH_DIR")
	if dir == "" {
		dir = b.TempDir()
	}
	path := filepath.Join(dir, "bench.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(path + suffix)
	}
	s, err := Open(path, nil)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	if err := s.Define("Note", []Column{{Name: "text", Type: "TEXT"}}); err != nil {
		b.Fatal(err)
	}
	if err := s.Commit(context.Background(), note("a", "a")); err != nil {
		b.Fatal(err)
	}
	return s
}

// rewrite returns the work that writes the note again without a test of its version.
func rewrite(tx *Tx) error {
	_, err := tx.tx.Exec("UPDATE " + relation("Note") + ` SET "version" = "version" + 1 WHERE "id" = 'a'`)
	return err
}

func BenchmarkWrite(b *testing.B) {
	ctx := context.Background()
	b.Run("commit", func(b *testing.B) {
		s := benchStore(b)
		for b.Loop() {
			if err := s.Commit(ctx, rewrite); err != nil {
				b.Fatal(err)
			}
		}
	})
	for _, writers := range []int{1, 8, 64, 512} {
		b.Run("submit-"+strconv.Itoa(writers), func(b *testing.B) {
			s := benchStore(b)
			b.SetParallelism(writers)
			b.RunParallel(func(pb *testing.PB) {
				for pb.Next() {
					if err := s.Submit(ctx, rewrite, nil); err != nil {
						b.Error(err)
						return
					}
				}
			})
		})
	}
}
