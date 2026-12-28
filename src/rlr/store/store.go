// Package store keeps the versioned records and the event log of a program. The
// build tag ephemeral selects a store in memory in place of the SQLite database.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

var ErrConflict = errors.New("store: the record changed after it was loaded")

var ErrDuplicate = errors.New("store: another record holds the identifier or a unique value")

var ErrUnknown = errors.New("store: the commit failed and its outcome is unknown")

// Mismatch reports that the database was written by a build whose declarations differ from those of the opening build.
type Mismatch struct {
	Line   int
	Stored string
	Built  string
}

func (m *Mismatch) Error() string {
	return fmt.Sprintf("the database was written by a build with different declarations: line %d is %q in the database and %q in this build", m.Line, m.Stored, m.Built)
}

// Column describes one field of a table, whose Type is INTEGER, REAL, TEXT, BLOB, or ANY.
type Column struct {
	Name   string
	Type   string
	Unique bool
}

var columnTypes = []string{"INTEGER", "REAL", "TEXT", "BLOB", "ANY"}

// checked returns an error when a table or field name contains a NUL byte, which SQL text cannot carry.
func checked(names ...string) error {
	for _, n := range names {
		if strings.ContainsRune(n, 0) {
			return fmt.Errorf("store: the name %q contains a NUL byte", n)
		}
	}
	return nil
}

// matched returns an error when the names contain a NUL byte or their number differs from the number of values.
func matched(table string, names []string, values []any) error {
	if len(names) != len(values) {
		return fmt.Errorf("store: %d values for %d fields of %s", len(values), len(names), table)
	}
	return checked(append([]string{table}, names...)...)
}

// Retry executes attempt until it returns an error other than ErrConflict or none.
func Retry(ctx context.Context, attempt func() error) error {
	for {
		err := attempt()
		if !errors.Is(err, ErrConflict) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

const State = "state"

// Publication is an event before its acceptance, where Turn orders the publications of one transaction.
type Publication struct {
	Stream  string          `json:"stream"`
	Event   string          `json:"event"`
	Key     string          `json:"key,omitempty"`
	Keyed   bool            `json:"keyed,omitempty"`
	Payload json.RawMessage `json:"payload"`
	After   int64           `json:"after,omitempty"`
	Every   int64           `json:"every,omitempty"`
	Cancel  bool            `json:"cancel,omitempty"`
	Turn    int64           `json:"turn,omitempty"`
}

// Event is one accepted event of the event log.
type Event struct {
	Position int64
	Stream   string
	Event    string
	Key      string
	Keyed    bool
	Payload  string
	Accepted int64
}

// Timer is one delayed event with its due time and its period.
type Timer struct {
	ID      int64
	Due     int64
	Stream  string
	Event   string
	Key     string
	Keyed   bool
	Payload string
	Period  int64
}

// Hold is a range of positions in which retention keeps the events of one type, or of every type for an empty Event.
type Hold struct {
	After, UpTo int64
	Event       string
}

// Progress is the stored progress of a consumer.
type Progress struct {
	Position   int64
	Generation int64
	Settled    []int64
}

// Settlement is the stored outcome of one activation of a consumer at a generation.
type Settlement struct {
	Consumer   string
	Generation int64
	Event      Event
	Low        int64
	Failure    string
	At         int64
	Capacity   int
}

// Fold is one evaluation of an aggregate function of a statement.
type Fold interface {
	Step(args []any) error
	Final() (any, error)
}
