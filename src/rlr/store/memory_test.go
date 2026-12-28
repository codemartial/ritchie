//go:build ephemeral

// This file checks what the store in memory refuses.
package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDatabaseFileIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "program.db")
	if s, err := Open(path, nil); err == nil {
		s.Close()
		t.Error("a store at a path returned no error")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the refused open left a file: %v", err)
	}
}

func TestStatementOutsideDialectIsAnError(t *testing.T) {
	s := open(t, "")
	create(t, s, "a", "a@example.com", 1)
	for _, statement := range []string{
		"",
		"DELETE FROM {0}",
		"SELECT id FROM {0}; SELECT id FROM {0}",
		"SELECT id FROM {0} WHERE",
		"SELECT id FROM {0} WHERE ((s = 'a)",
		"SELECT absent(s) FROM {0}",
		"SELECT other.id FROM {0}",
		"SELECT id FROM {4}",
		"SELECT ?2 FROM {0}",
		"SELECT count(count(*)) FROM {0}",
		"SELECT (SELECT (SELECT",
	} {
		if rows, err := s.Query(context.Background(), []string{"Account"}, "email", statement, nil); err == nil {
			t.Errorf("%q returned %q and no error", statement, rows)
		}
	}
}
