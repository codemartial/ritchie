// This file implements the durable store of a program, which keeps versioned
// records in one SQLite database and decides write conflicts by record version.
package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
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

// Store is an open database with one writing connection and the connections that read committed snapshots.
type Store struct {
	write   *sql.DB
	read    *sql.DB
	cursors *sql.DB

	queue   chan *work
	start   sync.Once
	closing sync.Once
	stop    chan struct{}
	stopped chan struct{}
}

const (
	pragmas  = "_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)"
	readers  = 8
	cursors  = 64
	openWait = 10 * time.Second
)

// Open opens the database file at path, or a database in memory for an empty path.
func Open(path string, declarations []string) (*Store, error) {
	if strings.ContainsRune(path, 0) {
		return nil, errors.New("store: the database path contains a NUL byte")
	}
	s := &Store{queue: make(chan *work, queueSize), stop: make(chan struct{}), stopped: make(chan struct{})}
	var err error
	if path == "" {
		s.write, err = sql.Open("sqlite", "file::memory:?"+pragmas+"&_txlock=immediate")
		if err != nil {
			return nil, err
		}
		s.write.SetMaxOpenConns(1)
		s.read = s.write
	} else {
		if !filepath.IsAbs(path) {
			path = "./" + path
		}
		name := "file:" + url.PathEscape(path) + "?" + pragmas + "&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"
		s.write, err = sql.Open("sqlite", name+"&_txlock=immediate")
		if err != nil {
			return nil, err
		}
		s.write.SetMaxOpenConns(1)
		s.read, err = sql.Open("sqlite", name+"&_pragma=query_only(1)")
		if err != nil {
			s.write.Close()
			return nil, err
		}
		s.read.SetMaxOpenConns(readers)
		s.cursors, err = sql.Open("sqlite", name+"&_pragma=query_only(1)")
		if err != nil {
			s.write.Close()
			s.read.Close()
			return nil, err
		}
		s.cursors.SetMaxOpenConns(cursors)
		s.cursors.SetMaxIdleConns(readers)
	}
	deadline := time.Now().Add(openWait)
	for {
		err = s.reconcile(declarations)
		if !busy(err) || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// busy reports whether err is the refusal of a lock that another connection holds.
func busy(err error) bool {
	fault, ok := errors.AsType[*sqlite.Error](err)
	return ok && fault.Code()&0xff == sqlite3.SQLITE_BUSY
}

// reconcile stores the declaration lines in a database that holds none and compares them otherwise.
func (s *Store) reconcile(declarations []string) error {
	built, err := json.Marshal(declarations)
	if err != nil {
		return err
	}
	return s.Commit(context.Background(), func(tx *Tx) error {
		if _, err := tx.tx.Exec(`CREATE TABLE IF NOT EXISTS ritchie_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT`); err != nil {
			return err
		}
		var stored string
		err := tx.tx.QueryRow(`SELECT value FROM ritchie_meta WHERE key = 'declarations'`).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.tx.Exec(`INSERT INTO ritchie_meta (key, value) VALUES ('declarations', ?)`, string(built))
			return err
		}
		if err != nil {
			return err
		}
		var old []string
		if err := json.Unmarshal([]byte(stored), &old); err != nil {
			return fmt.Errorf("store: the recorded declarations are unreadable: %w", err)
		}
		for i := range max(len(old), len(declarations)) {
			var a, b string
			if i < len(old) {
				a = old[i]
			}
			if i < len(declarations) {
				b = declarations[i]
			}
			if a != b || i >= len(old) || i >= len(declarations) {
				return &Mismatch{Line: i + 1, Stored: a, Built: b}
			}
		}
		return nil
	})
}

// Close closes the database.
func (s *Store) Close() error {
	s.closing.Do(func() { close(s.stop) })
	s.start.Do(func() { close(s.stopped) })
	<-s.stopped
	err := s.write.Close()
	if s.read != s.write {
		err = errors.Join(err, s.read.Close())
	}
	if s.cursors != nil {
		err = errors.Join(err, s.cursors.Close())
	}
	return err
}

// quote returns the SQL identifier of a table or field name under a prefix.
func quote(prefix, name string) string {
	var b strings.Builder
	b.WriteString(`"`)
	b.WriteString(prefix)
	for i := range len(name) {
		switch c := name[i]; {
		case c >= 'A' && c <= 'Z':
			b.WriteByte('_')
			b.WriteByte(c + 'a' - 'A')
		case c == '_':
			b.WriteString("__")
		case c == '"':
			b.WriteString(`""`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString(`"`)
	return b.String()
}

// relation returns the SQL identifier of the table of a record type.
func relation(table string) string { return quote("r_", table) }

// checked returns an error when a table or field name contains a NUL byte, which SQL text cannot carry.
func checked(names ...string) error {
	for _, n := range names {
		if strings.ContainsRune(n, 0) {
			return fmt.Errorf("store: the name %q contains a NUL byte", n)
		}
	}
	return nil
}

// Define creates the table of a record type when the database has none.
func (s *Store) Define(table string, columns []Column) error {
	if err := checked(table); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("CREATE TABLE ")
	b.WriteString(relation(table))
	b.WriteString(` ("id" ANY PRIMARY KEY NOT NULL, "version" INTEGER NOT NULL`)
	for _, c := range columns {
		if err := checked(c.Name); err != nil {
			return err
		}
		if !slices.Contains([]string{"INTEGER", "REAL", "TEXT", "BLOB", "ANY"}, c.Type) {
			return fmt.Errorf("store: column %s of table %s has the unknown type %q", c.Name, table, c.Type)
		}
		b.WriteString(", ")
		b.WriteString(quote("f_", c.Name))
		b.WriteString(" ")
		b.WriteString(c.Type)
		if c.Unique {
			b.WriteString(" UNIQUE")
		}
	}
	b.WriteString(") STRICT, WITHOUT ROWID")
	return s.Commit(context.Background(), func(tx *Tx) error {
		var existing string
		name := relation(table)
		err := tx.tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			_, err = tx.tx.Exec(b.String())
			return err
		}
		if err == nil && existing != b.String() {
			err = fmt.Errorf("store: the database has a table for %s with other columns", table)
		}
		return err
	})
}

// fields returns the SQL identifiers of the fields.
func fields(names []string) []string {
	quoted := make([]string, len(names))
	for i, n := range names {
		quoted[i] = quote("f_", n)
	}
	return quoted
}

// matched returns an error when the names contain a NUL byte or their number differs from the number of values.
func matched(table string, names []string, values []any) error {
	if len(names) != len(values) {
		return fmt.Errorf("store: %d values for %d fields of %s", len(values), len(names), table)
	}
	return checked(append([]string{table}, names...)...)
}

// row is the query of one row that a connection pool and a transaction both provide.
type row interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// load reads the version of a record and the values of the requested fields through q.
func load(ctx context.Context, q row, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	if err := checked(append([]string{table}, names...)...); err != nil {
		return 0, nil, false, err
	}
	var b strings.Builder
	b.WriteString(`SELECT t."version"`)
	for _, f := range fields(names) {
		b.WriteString(", t.")
		b.WriteString(f)
	}
	b.WriteString(" FROM ")
	b.WriteString(relation(table))
	b.WriteString(` AS t WHERE t."id" = ?`)
	values = make([]any, len(names))
	targets := make([]any, 0, len(names)+1)
	targets = append(targets, &version)
	for i := range values {
		targets = append(targets, &values[i])
	}
	err = q.QueryRowContext(ctx, b.String(), id).Scan(targets...)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	return version, values, true, nil
}

// Load reads the version and the requested fields of a record from one committed snapshot.
func (s *Store) Load(ctx context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	return load(ctx, s.read, table, id, names)
}

// LoadAll reads the versions and the requested fields of several records from one committed snapshot.
func (s *Store) LoadAll(ctx context.Context, table string, ids []string, names []string) (versions []int64, values [][]any, absent string, err error) {
	tx, err := s.read.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, "", err
	}
	defer tx.Rollback()
	for _, id := range ids {
		version, row, found, err := load(ctx, tx, table, id, names)
		if err != nil || !found {
			return nil, nil, id, err
		}
		versions, values = append(versions, version), append(values, row)
	}
	return versions, values, "", nil
}

// Load reads a record inside the transaction.
func (t *Tx) Load(ctx context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	return load(ctx, t.tx, table, id, names)
}

// find returns the identifier and the version of the record that holds a value in a field.
func find(ctx context.Context, q row, table, field string, value any) (id string, version int64, found bool, err error) {
	if err := checked(table, field); err != nil {
		return "", 0, false, err
	}
	query := `SELECT "id", "version" FROM ` + relation(table) + " WHERE " + quote("f_", field) + " = ?"
	err = q.QueryRowContext(ctx, query, value).Scan(&id, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, false, nil
	}
	return id, version, err == nil, err
}

// Find returns the identifier and the version of the record that holds a value in a field.
func (s *Store) Find(ctx context.Context, table, field string, value any) (id string, version int64, found bool, err error) {
	return find(ctx, s.read, table, field, value)
}

// Find returns the identifier and the version of such a record inside the transaction.
func (t *Tx) Find(ctx context.Context, table, field string, value any) (id string, version int64, found bool, err error) {
	return find(ctx, t.tx, table, field, value)
}

// Tx is one write transaction, whose changes become durable together or not at all.
type Tx struct{ tx *sql.Tx }

// Commit executes body in one write transaction and commits it when body returns no error.
func (s *Store) Commit(ctx context.Context, body func(*Tx) error) (err error) {
	tx, err := s.write.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			tx.Rollback()
		}
	}()
	if err := body(&Tx{tx: tx}); err != nil {
		return err
	}
	done = true
	if err := tx.Commit(); err != nil {
		return errors.Join(ErrUnknown, ctx.Err(), err)
	}
	return nil
}

// Insert adds a record at version 1 and returns ErrDuplicate when its identifier or one of its unique values is taken.
func (t *Tx) Insert(table string, id any, names []string, values []any) error {
	if err := matched(table, names, values); err != nil {
		return err
	}
	cols := append([]string{`"id"`, `"version"`}, fields(names)...)
	args := append([]any{id}, values...)
	query := "INSERT INTO " + relation(table) + " (" + strings.Join(cols, ", ") + ") VALUES (?, 1" + strings.Repeat(", ?", len(values)) + ")"
	_, err := t.tx.Exec(query, args...)
	if fault, ok := errors.AsType[*sqlite.Error](err); ok {
		switch fault.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return ErrDuplicate
		}
	}
	return err
}

// Update writes the fields of a record and advances its version when the record still has the loaded version.
func (t *Tx) Update(table string, id any, version int64, names []string, values []any) error {
	if err := matched(table, names, values); err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("UPDATE ")
	b.WriteString(relation(table))
	b.WriteString(` SET "version" = "version" + 1`)
	for _, f := range fields(names) {
		b.WriteString(", ")
		b.WriteString(f)
		b.WriteString(" = ?")
	}
	b.WriteString(` WHERE "id" = ? AND "version" = ?`)
	args := append(append([]any{}, values...), id, version)
	res, err := t.tx.Exec(b.String(), args...)
	if fault, ok := errors.AsType[*sqlite.Error](err); ok && fault.Code() == sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		return ErrDuplicate
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// Vacate sets fields of a record to NULL and keeps its version when the record still has the loaded version.
func (t *Tx) Vacate(table string, id any, version int64, names []string) error {
	if err := checked(append([]string{table}, names...)...); err != nil {
		return err
	}
	sets := fields(names)
	for i := range sets {
		sets[i] += " = NULL"
	}
	res, err := t.tx.Exec("UPDATE "+relation(table)+" SET "+strings.Join(sets, ", ")+` WHERE "id" = ? AND "version" = ?`, id, version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

// Delete removes a record when the record still has the loaded version, and returns ErrConflict otherwise.
func (t *Tx) Delete(table string, id any, version int64) error {
	if err := checked(table); err != nil {
		return err
	}
	res, err := t.tx.Exec("DELETE FROM "+relation(table)+` WHERE "id" = ? AND "version" = ?`, id, version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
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

// DefineLog creates the tables of the event log, of the consumers, and of the timers.
func (s *Store) DefineLog() error {
	return s.Commit(context.Background(), func(tx *Tx) error {
		for _, statement := range []string{
			`CREATE TABLE IF NOT EXISTS ritchie_events (position INTEGER PRIMARY KEY AUTOINCREMENT, stream TEXT NOT NULL, event TEXT NOT NULL, key TEXT, payload TEXT NOT NULL, accepted INTEGER NOT NULL) STRICT`,
			`CREATE INDEX IF NOT EXISTS ritchie_events_stream ON ritchie_events (stream, position)`,
			`CREATE TABLE IF NOT EXISTS ritchie_consumers (consumer TEXT PRIMARY KEY, position INTEGER NOT NULL, generation INTEGER NOT NULL) STRICT`,
			`CREATE TABLE IF NOT EXISTS ritchie_settled (consumer TEXT NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (consumer, position)) STRICT, WITHOUT ROWID`,
			`CREATE TABLE IF NOT EXISTS ritchie_started (consumer TEXT NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (consumer, position)) STRICT, WITHOUT ROWID`,
			`CREATE TABLE IF NOT EXISTS ritchie_timers (id INTEGER PRIMARY KEY AUTOINCREMENT, due INTEGER NOT NULL, state INTEGER NOT NULL, stream TEXT NOT NULL, event TEXT NOT NULL, key TEXT, payload TEXT NOT NULL, period INTEGER NOT NULL) STRICT`,
			`CREATE INDEX IF NOT EXISTS ritchie_timers_due ON ritchie_timers (state, due)`,
			`CREATE TABLE IF NOT EXISTS ritchie_quarantine (consumer TEXT NOT NULL, position INTEGER NOT NULL, stream TEXT NOT NULL, event TEXT NOT NULL, payload TEXT NOT NULL, failure TEXT NOT NULL, settled INTEGER NOT NULL, PRIMARY KEY (consumer, position)) STRICT`,
		} {
			if _, err := tx.tx.Exec(statement); err != nil {
				return err
			}
		}
		return nil
	})
}

// orderingKey returns the stored value of an ordering key, which is NULL for an event that has none.
func orderingKey(key string, keyed bool) sql.NullString {
	return sql.NullString{String: key, Valid: keyed}
}

// Accept adds an event to the event log inside the transaction and returns its position.
func (t *Tx) Accept(e Event) (int64, error) {
	res, err := t.tx.Exec(`INSERT INTO ritchie_events (stream, event, key, payload, accepted) VALUES (?, ?, ?, ?, ?)`, e.Stream, e.Event, orderingKey(e.Key, e.Keyed), e.Payload, e.Accepted)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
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

// Schedule stores a pending timer inside the transaction.
func (t *Tx) Schedule(timer Timer) error {
	_, err := t.tx.Exec(`INSERT INTO ritchie_timers (due, state, stream, event, key, payload, period) VALUES (?, 0, ?, ?, ?, ?, ?)`, timer.Due, timer.Stream, timer.Event, orderingKey(timer.Key, timer.Keyed), timer.Payload, timer.Period)
	return err
}

// Withdraw marks as cancelled every pending timer of an event of a stream with an ordering key.
func (t *Tx) Withdraw(stream, event, key string) error {
	_, err := t.tx.Exec(`UPDATE ritchie_timers SET state = 2 WHERE state = 0 AND stream = ? AND event = ? AND key = ?`, stream, event, key)
	return err
}

// Fire marks a pending timer as fired inside the transaction and reports whether it was pending.
func (t *Tx) Fire(id int64) (bool, error) {
	res, err := t.tx.Exec(`UPDATE ritchie_timers SET state = 1 WHERE state = 0 AND id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Recur sets the next due time of a pending recurring timer inside the transaction and reports whether it was pending.
func (t *Tx) Recur(id, due int64) (bool, error) {
	res, err := t.tx.Exec(`UPDATE ritchie_timers SET due = ? WHERE state = 0 AND id = ?`, due, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Due returns up to limit pending timers that are due at a time.
func (s *Store) Due(ctx context.Context, now int64, limit int) ([]Timer, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, due, stream, event, key, payload, period FROM ritchie_timers WHERE state = 0 AND due <= ? ORDER BY due, id LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Timer
	for rows.Next() {
		var t Timer
		var key sql.NullString
		if err := rows.Scan(&t.ID, &t.Due, &t.Stream, &t.Event, &key, &t.Payload, &t.Period); err != nil {
			return nil, err
		}
		t.Key, t.Keyed = key.String, key.Valid
		out = append(out, t)
	}
	return out, rows.Err()
}

// End returns the position of the last accepted event that the log retains, or 0 for an empty log.
func (s *Store) End(ctx context.Context) (int64, error) {
	var end sql.NullInt64
	err := s.read.QueryRowContext(ctx, `SELECT max(position) FROM ritchie_events`).Scan(&end)
	return end.Int64, err
}

// Events returns up to limit events of a stream after a position in order of position.
func (s *Store) Events(ctx context.Context, after int64, stream, event string, limit int) ([]Event, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT position, event, key, payload, accepted FROM ritchie_events WHERE stream = ? AND position > ? AND (? = '' OR event = ?) ORDER BY position LIMIT ?`, stream, after, event, event, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{Stream: stream}
		var key sql.NullString
		if err := rows.Scan(&e.Position, &e.Event, &key, &e.Payload, &e.Accepted); err != nil {
			return nil, err
		}
		e.Key, e.Keyed = key.String, key.Valid
		out = append(out, e)
	}
	return out, rows.Err()
}

// Behind returns the count of the retained events of a stream after a position.
func (s *Store) Behind(ctx context.Context, consumer string, after int64, stream, event string) (int64, error) {
	var n int64
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM ritchie_events WHERE stream = ? AND position > ? AND (? = '' OR event = ?) AND position NOT IN (SELECT position FROM ritchie_settled WHERE consumer = ?)`, stream, after, event, event, consumer).Scan(&n)
	return n, err
}

// Hold is a range of positions in which retention keeps the events of one type, or of every type for an empty Event.
type Hold struct {
	After, UpTo int64
	Event       string
}

// unheld returns the condition that an event is outside every hold, with its arguments.
func unheld(holds []Hold) (string, []any) {
	var b strings.Builder
	var args []any
	for _, h := range holds {
		b.WriteString(` AND NOT (position > ? AND position <= ? AND (? = '' OR event = ?))`)
		args = append(args, h.After, h.UpTo, h.Event, h.Event)
	}
	return b.String(), args
}

// Trim removes the events of a stream before its last keep events that no hold keeps, and returns the cut position.
func (s *Store) Trim(ctx context.Context, stream string, keep int, holds []Hold, before func(tx *Tx, cut int64) error) (int64, error) {
	var cut int64
	err := s.Commit(ctx, func(tx *Tx) error {
		cut = 0
		err := tx.tx.QueryRow(`SELECT position FROM ritchie_events WHERE stream = ? ORDER BY position DESC LIMIT 1 OFFSET ?`, stream, keep).Scan(&cut)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if before != nil {
			if err := before(tx, cut); err != nil {
				return err
			}
		}
		outside, args := unheld(holds)
		_, err = tx.tx.Exec(`DELETE FROM ritchie_events WHERE stream = ? AND position <= ?`+outside, append([]any{stream, cut}, args...)...)
		return err
	})
	return cut, err
}

// Unread returns the count of the events of a stream after one position and up to another that no hold keeps.
func (t *Tx) Unread(after, upTo int64, stream, event string, holds []Hold) (int64, error) {
	var n int64
	outside, args := unheld(holds)
	err := t.tx.QueryRow(`SELECT count(*) FROM ritchie_events WHERE stream = ? AND position > ? AND position <= ? AND (? = '' OR event = ?)`+outside, append([]any{stream, after, upTo, event, event}, args...)...).Scan(&n)
	return n, err
}

// Progress is the stored progress of a consumer.
type Progress struct {
	Position   int64
	Generation int64
	Settled    []int64
}

// Position returns the stored progress of a consumer and reports whether the consumer has one.
func (s *Store) Position(ctx context.Context, consumer string) (Progress, bool, error) {
	var p Progress
	err := s.read.QueryRowContext(ctx, `SELECT position, generation FROM ritchie_consumers WHERE consumer = ?`, consumer).Scan(&p.Position, &p.Generation)
	if errors.Is(err, sql.ErrNoRows) {
		return p, false, nil
	}
	if err != nil {
		return p, false, err
	}
	rows, err := s.read.QueryContext(ctx, `SELECT position FROM ritchie_settled WHERE consumer = ? AND position > ? ORDER BY position`, consumer, p.Position)
	if err != nil {
		return p, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var position int64
		if err := rows.Scan(&position); err != nil {
			return p, false, err
		}
		p.Settled = append(p.Settled, position)
	}
	return p, true, rows.Err()
}

// Begin stores the first position of a consumer that has none.
func (s *Store) Begin(ctx context.Context, consumer string, position int64) error {
	return s.Commit(ctx, func(tx *Tx) error {
		_, err := tx.tx.Exec(`INSERT OR IGNORE INTO ritchie_consumers (consumer, position, generation) VALUES (?, ?, 0)`, consumer, position)
		return err
	})
}

// Start stores that a consumer begins the activation of an event, unless the consumer has left the generation.
func (s *Store) Start(ctx context.Context, consumer string, generation, position int64) (current bool, err error) {
	err = s.Commit(ctx, func(tx *Tx) error {
		current = false
		var stored int64
		err := tx.tx.QueryRow(`SELECT generation FROM ritchie_consumers WHERE consumer = ?`, consumer).Scan(&stored)
		if errors.Is(err, sql.ErrNoRows) || err == nil && stored != generation {
			return nil
		}
		if err != nil {
			return err
		}
		current = true
		_, err = tx.tx.Exec(`INSERT OR IGNORE INTO ritchie_started (consumer, position) VALUES (?, ?)`, consumer, position)
		return err
	})
	return current, err
}

// Interrupted returns the events whose activation a consumer began and did not settle, in order of position.
func (s *Store) Interrupted(ctx context.Context, consumer string) ([]Event, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT s.position, coalesce(e.stream, ''), coalesce(e.event, ''), coalesce(e.key, ''), coalesce(e.payload, ''), coalesce(e.accepted, 0) FROM ritchie_started AS s LEFT JOIN ritchie_events AS e ON e.position = s.position WHERE s.consumer = ? ORDER BY s.position`, consumer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.Position, &e.Stream, &e.Event, &e.Key, &e.Payload, &e.Accepted); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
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

// Settle stores the settlement of one activation in one transaction and reports a dropped event.
func (s *Store) Settle(ctx context.Context, m Settlement) (dropped bool, err error) {
	err = s.Commit(ctx, func(tx *Tx) error {
		dropped = false
		var generation int64
		err := tx.tx.QueryRow(`SELECT generation FROM ritchie_consumers WHERE consumer = ?`, m.Consumer).Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) || err == nil && generation != m.Generation {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.tx.Exec(`DELETE FROM ritchie_started WHERE consumer = ? AND position = ?`, m.Consumer, m.Event.Position); err != nil {
			return err
		}
		if m.Failure != "" {
			e := m.Event
			res, err := tx.tx.Exec(`INSERT OR REPLACE INTO ritchie_quarantine (consumer, position, stream, event, payload, failure, settled) SELECT ?, ?, ?, ?, ?, ?, ? WHERE (SELECT count(*) FROM ritchie_quarantine WHERE consumer = ? AND position <> ?) < ?`, m.Consumer, e.Position, e.Stream, e.Event, e.Payload, m.Failure, m.At, m.Consumer, e.Position, m.Capacity)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			dropped = n == 0
		}
		if m.Event.Position > m.Low {
			if _, err := tx.tx.Exec(`INSERT OR IGNORE INTO ritchie_settled (consumer, position) VALUES (?, ?)`, m.Consumer, m.Event.Position); err != nil {
				return err
			}
		}
		if _, err := tx.tx.Exec(`UPDATE ritchie_consumers SET position = max(position, ?) WHERE consumer = ?`, m.Low, m.Consumer); err != nil {
			return err
		}
		_, err = tx.tx.Exec(`DELETE FROM ritchie_settled WHERE consumer = ? AND position <= (SELECT position FROM ritchie_consumers WHERE consumer = ?)`, m.Consumer, m.Consumer)
		return err
	})
	return dropped, err
}

// Rewind sets the position of a consumer before the first retained event and returns its new generation.
func (s *Store) Rewind(ctx context.Context, consumer string) (int64, error) {
	var generation int64
	err := s.Commit(ctx, func(tx *Tx) error {
		for _, table := range []string{"ritchie_settled", "ritchie_started"} {
			if _, err := tx.tx.Exec(`DELETE FROM `+table+` WHERE consumer = ?`, consumer); err != nil {
				return err
			}
		}
		return tx.tx.QueryRow(`UPDATE ritchie_consumers SET position = 0, generation = generation + 1 WHERE consumer = ? RETURNING generation`, consumer).Scan(&generation)
	})
	return generation, err
}

// Quarantined returns the positions of the events in the quarantine of a consumer with the failure of each.
func (s *Store) Quarantined(ctx context.Context, consumer string) (positions []int64, failures []string, err error) {
	rows, err := s.read.QueryContext(ctx, `SELECT position, failure FROM ritchie_quarantine WHERE consumer = ? ORDER BY position`, consumer)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var position int64
		var failure string
		if err := rows.Scan(&position, &failure); err != nil {
			return nil, nil, err
		}
		positions, failures = append(positions, position), append(failures, failure)
	}
	return positions, failures, rows.Err()
}

// Query executes one SELECT statement of a query at one committed snapshot and returns its rows as text.
func (s *Store) Query(ctx context.Context, tables []string, column, statement string, args []any) ([]string, error) {
	statement, err := expand(tables, column, statement)
	if err != nil {
		return nil, err
	}
	rows, err := s.read.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var row string
		if err := rows.Scan(&row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// expand returns the statement of a query with the text {N} replaced by the records of the N-th table.
func expand(tables []string, column, statement string) (string, error) {
	if err := checked(append([]string{column}, tables...)...); err != nil {
		return "", err
	}
	for i, table := range tables {
		source := `(SELECT t."id" AS id, t.` + quote("f_", column) + ` AS s FROM ` + relation(table) + ` AS t)`
		statement = strings.ReplaceAll(statement, "{"+strconv.Itoa(i)+"}", source)
	}
	return statement, nil
}

// Cursor is one executing SELECT statement of a query.
type Cursor struct {
	rows *sql.Rows
	held []string
	next *string
	done bool
}

// Cursor starts the statement of a query as Query does and returns its cursor, where a store in memory.
func (s *Store) Cursor(ctx context.Context, tables []string, column, statement string, args []any) (*Cursor, error) {
	if s.cursors == nil {
		held, err := s.Query(ctx, tables, column, statement, args)
		return &Cursor{held: held}, err
	}
	statement, err := expand(tables, column, statement)
	if err != nil {
		return nil, err
	}
	rows, err := s.cursors.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	return &Cursor{rows: rows}, nil
}

// Next returns the first column of the next rows as text, up to limit bytes and one row at least.
func (c *Cursor) Next(limit int) ([]string, error) {
	var out []string
	size := 0
	take := func(row string) bool {
		if len(out) > 0 && size+len(row) > limit {
			return false
		}
		out, size = append(out, row), size+len(row)
		return true
	}
	if c.rows == nil {
		for len(c.held) > 0 && take(c.held[0]) {
			c.held = c.held[1:]
		}
		c.done = len(c.held) == 0
		return out, nil
	}
	if c.next != nil {
		take(*c.next)
		c.next = nil
	}
	for c.rows.Next() {
		var row string
		if err := c.rows.Scan(&row); err != nil {
			return nil, err
		}
		if !take(row) {
			c.next = &row
			return out, nil
		}
	}
	c.done = c.rows.Err() == nil
	return out, c.rows.Err()
}

// Done reports whether Next has returned the last row of the statement.
func (c *Cursor) Done() bool {
	return c.done
}

// Close ends the statement of the cursor and releases its connection.
func (c *Cursor) Close() error {
	c.held, c.next = nil, nil
	if c.rows == nil {
		return nil
	}
	return c.rows.Close()
}

// Fold is one evaluation of an aggregate function of a statement.
type Fold interface {
	Step(args []any) error
	Final() (any, error)
}

// DefineScalar registers a deterministic SQL function for every store opened afterwards.
func DefineScalar(name string, arity int32, f func(args []any) (any, error)) error {
	return sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: arity, Deterministic: true, Scalar: func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		return f(plain(args))
	}})
}

// DefineAggregate registers a deterministic SQL aggregate function of one argument for every store opened afterwards.
func DefineAggregate(name string, start func() Fold) error {
	return sqlite.RegisterFunction(name, &sqlite.FunctionImpl{NArgs: 1, Deterministic: true, MakeAggregate: func(sqlite.FunctionContext) (sqlite.AggregateFunction, error) {
		return &fold{start()}, nil
	}})
}

// plain returns the arguments of a function call with each BLOB as text.
func plain(args []driver.Value) []any {
	out := make([]any, len(args))
	for i, a := range args {
		if b, ok := a.([]byte); ok {
			a = string(b)
		}
		out[i] = a
	}
	return out
}

// fold adapts a Fold to the aggregate interface of the driver.
type fold struct{ f Fold }

func (a *fold) Step(_ *sqlite.FunctionContext, args []driver.Value) error {
	return a.f.Step(plain(args))
}

func (a *fold) WindowInverse(*sqlite.FunctionContext, []driver.Value) error {
	return errors.New("store: an aggregate function of a query is not a window function")
}

func (a *fold) WindowValue(*sqlite.FunctionContext) (driver.Value, error) { return a.f.Final() }

func (a *fold) Final(*sqlite.FunctionContext) {}
