//go:build !ephemeral

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestReopenKeepsRecordsChecksDecls(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program.db")
	s, err := Open(path, []string{"entity Account", "field balance Int"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Define("Account", account); err != nil {
		t.Fatal(err)
	}
	create(t, s, "a", "a@example.com", 42)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s = open(t, path, "entity Account", "field balance Int")
	if _, got := balance(t, s, "a"); got != 42 {
		t.Fatalf("balance %d after reopening, want 42", got)
	}
	s.Close()

	_, err = Open(path, []string{"entity Account", "field balance Decimal"})
	var mismatch *Mismatch
	if !errors.As(err, &mismatch) {
		t.Fatalf("%v, want a mismatch", err)
	}
	if *mismatch != (Mismatch{Line: 2, Stored: "field balance Int", Built: "field balance Decimal"}) {
		t.Fatalf("mismatch %+v", *mismatch)
	}
	if _, err = Open(path, []string{"entity Account"}); !errors.As(err, &mismatch) || mismatch.Line != 2 || mismatch.Built != "" {
		t.Fatalf("shorter declarations: %v", err)
	}
}

func TestOpenReportsUnusablePath(t *testing.T) {
	if _, err := Open(filepath.Join(t.TempDir(), "absent", "program.db"), nil); err == nil {
		t.Fatal("a database opened in a directory that does not exist")
	}
}

func TestBlankLineDifferenceIsMismatch(t *testing.T) {
	for _, c := range [][2][]string{{{"a", ""}, {"a"}}, {{"a"}, {"a", ""}}, {{"a\nb"}, {"a", "b"}}, {nil, {""}}} {
		path := filepath.Join(t.TempDir(), "program.db")
		s, err := Open(path, c[0])
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
		_, err = Open(path, c[1])
		if _, ok := errors.AsType[*Mismatch](err); !ok {
			t.Errorf("stored %q, built %q: %v, want a mismatch", c[0], c[1], err)
		}
	}
}

func TestReservedRelativePathNamesFile(t *testing.T) {
	t.Chdir(t.TempDir())
	s := open(t, ":memory:")
	create(t, s, "a", "a@example.com", 7)
	if _, got := balance(t, s, "a"); got != 7 {
		t.Fatalf("balance %d, want 7", got)
	}
	if _, err := os.Stat(":memory:"); err != nil {
		t.Fatal(err)
	}
}

func TestCommitFailureIsUnknownOutcome(t *testing.T) {
	s := open(t, "")
	ctx := context.Background()
	err := s.Commit(ctx, func(tx *Tx) error {
		_, err := tx.tx.Exec(`CREATE TABLE parent (id INTEGER PRIMARY KEY); CREATE TABLE child (p INTEGER REFERENCES parent(id) DEFERRABLE INITIALLY DEFERRED)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Commit(ctx, func(tx *Tx) error {
		_, err := tx.tx.Exec(`INSERT INTO child (p) VALUES (7)`)
		return err
	})
	if !errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v, want an unknown outcome", err)
	}
	failed := errors.New("the body failed")
	if err := s.Commit(ctx, func(*Tx) error { return failed }); !errors.Is(err, failed) || errors.Is(err, ErrUnknown) {
		t.Fatalf("got %v, want the error of the body alone", err)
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
