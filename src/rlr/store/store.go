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
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

var ErrConflict = errors.New("store: the record changed after it was loaded")

var ErrDuplicate = errors.New("store: another record holds the identifier or a unique value")

var ErrUnknown = errors.New("store: the commit failed and its outcome is unknown")

// Mismatch reports that the database was written by a build whose declarations differ from those of the opening build, at the first line that differs.
type Mismatch struct {
	Line   int
	Stored string
	Built  string
}

func (m *Mismatch) Error() string {
	return fmt.Sprintf("the database was written by a build with different declarations: line %d is %q in the database and %q in this build", m.Line, m.Stored, m.Built)
}

// Column describes one field of a table, whose Type is INTEGER, REAL, TEXT, or BLOB.
type Column struct {
	Name   string
	Type   string
	Unique bool
}

// Store is an open database, where write holds the single writing connection and read holds the connections that read committed snapshots, and whose tables are strict, so that a value that its column's type cannot hold without loss is an error and a floating-point NaN is stored as an absent value.
type Store struct {
	write   *sql.DB
	read    *sql.DB
	cursors *sql.DB
}

const (
	pragmas  = "_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)"
	readers  = 8
	cursors  = 64
	openWait = 10 * time.Second
)

// Open opens the database file at path, creating it when absent, or a database in memory for an empty path, and records the declaration lines of the build in a new database or compares them with the recorded lines of an existing one, returning a *Mismatch when they differ.
func Open(path string, declarations []string) (*Store, error) {
	if strings.ContainsRune(path, 0) {
		return nil, errors.New("store: the database path contains a NUL byte")
	}
	s := &Store{}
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

// busy reports whether err is the refusal of a lock that another connection holds, which the change of a new file to WAL mode returns without waiting.
func busy(err error) bool {
	fault, ok := errors.AsType[*sqlite.Error](err)
	return ok && fault.Code()&0xff == sqlite3.SQLITE_BUSY
}

// reconcile stores the declaration lines in a database that holds none and compares them with the stored lines otherwise.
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
	err := s.write.Close()
	if s.read != s.write {
		err = errors.Join(err, s.read.Close())
	}
	if s.cursors != nil {
		err = errors.Join(err, s.cursors.Close())
	}
	return err
}

// quote returns the SQL identifier of a table or field name under a prefix, in which an ASCII capital becomes an underscore and its small letter and an underscore is doubled, because SQLite compares identifiers without regard to ASCII case and Ritchie names are case-sensitive.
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

// Define creates the table of a record type when the database has none, with an identifier, a version, and the columns, and returns an error when the database has a table of that type with other columns.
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
		if !slices.Contains([]string{"INTEGER", "REAL", "TEXT", "BLOB"}, c.Type) {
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

// load reads the version of a record and the values of the requested fields through q, where each column is qualified by the table so that SQLite reports an absent column and does not read its quoted name as text.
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

// Load reads the version of a record and the values of the requested fields from one committed snapshot, and reports whether the record exists.
func (s *Store) Load(ctx context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	return load(ctx, s.read, table, id, names)
}

// LoadAll reads the versions and the requested fields of several records from one committed snapshot, in the order of the identifiers, and reports the first identifier that has no record.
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

// Load reads a record inside the transaction, so that it observes the transaction's own changes and every commit that preceded the transaction.
func (t *Tx) Load(ctx context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	return load(ctx, t.tx, table, id, names)
}

// Member returns the JSON path of a member of a document.
func Member(name string) string { return `$."` + strings.ReplaceAll(name, `"`, ``) + `"` }

// Unique requires that no two records of a table hold the same value in a member of the JSON document of a column.
func (s *Store) Unique(table, column, member string) error {
	if err := checked(table, column, member); err != nil {
		return err
	}
	index := quote("u_", table+"."+column+"."+member)
	return s.Commit(context.Background(), func(tx *Tx) error {
		_, err := tx.tx.Exec("CREATE UNIQUE INDEX IF NOT EXISTS " + index + " ON " + relation(table) + " (json_extract(" + quote("f_", column) + ", '" + strings.ReplaceAll(Member(member), "'", "''") + "'))")
		return err
	})
}

// find returns the identifier of the record whose document holds, in a member, the value that a path selects in a given JSON text.
func find(ctx context.Context, q row, table, column, member, doc, path string) (id string, found bool, err error) {
	if err := checked(table, column, member); err != nil {
		return "", false, err
	}
	query := `SELECT "id" FROM ` + relation(table) + " WHERE json_extract(" + quote("f_", column) + ", '" + strings.ReplaceAll(Member(member), "'", "''") + "') = json_extract(?, ?)"
	err = q.QueryRowContext(ctx, query, doc, path).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return id, err == nil, err
}

// Find returns the identifier of the record whose document holds, in a member, the value that a path selects in a given JSON text, from one committed snapshot.
func (s *Store) Find(ctx context.Context, table, column, member, doc, path string) (id string, found bool, err error) {
	return find(ctx, s.read, table, column, member, doc, path)
}

// Find returns the identifier of such a record inside the transaction.
func (t *Tx) Find(ctx context.Context, table, column, member, doc, path string) (id string, found bool, err error) {
	return find(ctx, t.tx, table, column, member, doc, path)
}

// Tx is one write transaction, whose changes become durable together or not at all, where a body reads through the Tx and calls neither Commit nor Store.Load because the single writing connection is in use until the body returns, and where the version check covers the records the transaction updates, so that the transaction is serializable when it updates every record whose loaded values it depends on.
type Tx struct{ tx *sql.Tx }

// Commit executes body in one write transaction and commits it when body returns no error, and otherwise discards every change of body and returns its error, where an error that wraps ErrUnknown reports that the commit statement itself failed, so that the store cannot state whether the changes are durable.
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

// Insert adds a record at version 1 and returns ErrDuplicate when its identifier or one of its unique values is taken, which a caller that loaded the record as absent treats as a conflict.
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

// Update writes the fields of a record and advances its version when the record still has the loaded version, and returns ErrConflict, after which the caller executes the transaction again, otherwise, or ErrDuplicate when a written unique value is taken.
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

// Retry executes attempt until it returns an error other than ErrConflict or none, and returns the error of ctx when ctx ends between attempts.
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

// Publication is an event between its publication statement and its acceptance, where Key is the ordering key and is empty for an event without one, Identity is derived by the publishing unit from its cause and is fresh when empty, Payload is JSON, a positive After is the delay in nanoseconds after which the log accepts the event, a positive Every is the period in nanoseconds of a recurring event, which the log accepts once per period from one period after its publication, and Cancel marks a cancellation of the pending delayed events of the stream, the event name, and the key.
type Publication struct {
	Stream   string          `json:"stream"`
	Event    string          `json:"event"`
	Key      string          `json:"key,omitempty"`
	Identity string          `json:"identity,omitempty"`
	Payload  json.RawMessage `json:"payload"`
	After    int64           `json:"after,omitempty"`
	Every    int64           `json:"every,omitempty"`
	Cancel   bool            `json:"cancel,omitempty"`
}

// Event is one accepted event of the event log, where Position is assigned by the accepting commit in commit order, Key is its ordering key, Payload is JSON text, Accepted is its acceptance time in nanoseconds of the Unix epoch, and Generation is not stored and holds, for an activation, the generation of the consumer, which each rewind advances.
type Event struct {
	Position int64
	Stream   string
	Event    string
	Key      string
	Identity string
	Payload  string
	Accepted int64

	Generation int64
}

// DefineLog creates the event log with a unique index on the identity of an event, the table of the receipts of mutating entity calls, the table of the stored responses of requests with an idempotency key, the table of consumer positions, the table of the settled positions above them, the table of timers, and the quarantine table when the database has none, and adds the generation of a consumer and the period of a timer to a table that a build without the column created.
func (s *Store) DefineLog() error {
	return s.Commit(context.Background(), func(tx *Tx) error {
		for _, statement := range []string{
			`CREATE TABLE IF NOT EXISTS ritchie_events (position INTEGER PRIMARY KEY AUTOINCREMENT, stream TEXT NOT NULL, event TEXT NOT NULL, key TEXT NOT NULL, identity TEXT NOT NULL, payload TEXT NOT NULL, accepted INTEGER NOT NULL) STRICT`,
			`CREATE INDEX IF NOT EXISTS ritchie_events_stream ON ritchie_events (stream, position)`,
			`CREATE UNIQUE INDEX IF NOT EXISTS ritchie_events_identity ON ritchie_events (identity)`,
			`CREATE TABLE IF NOT EXISTS ritchie_receipts (identity TEXT PRIMARY KEY, entity TEXT NOT NULL, outcome TEXT NOT NULL, at INTEGER NOT NULL) STRICT, WITHOUT ROWID`,
			`CREATE TABLE IF NOT EXISTS ritchie_responses (identity TEXT PRIMARY KEY, status INTEGER NOT NULL, media TEXT NOT NULL, body BLOB NOT NULL, at INTEGER NOT NULL) STRICT, WITHOUT ROWID`,
			`CREATE TABLE IF NOT EXISTS ritchie_consumers (consumer TEXT PRIMARY KEY, position INTEGER NOT NULL, generation INTEGER NOT NULL DEFAULT 0) STRICT`,
			`CREATE TABLE IF NOT EXISTS ritchie_settled (consumer TEXT NOT NULL, position INTEGER NOT NULL, PRIMARY KEY (consumer, position)) STRICT, WITHOUT ROWID`,
			`CREATE TABLE IF NOT EXISTS ritchie_timers (id INTEGER PRIMARY KEY AUTOINCREMENT, due INTEGER NOT NULL, state INTEGER NOT NULL, stream TEXT NOT NULL, event TEXT NOT NULL, key TEXT NOT NULL, identity TEXT NOT NULL UNIQUE, payload TEXT NOT NULL, period INTEGER NOT NULL DEFAULT 0) STRICT`,
			`CREATE INDEX IF NOT EXISTS ritchie_timers_due ON ritchie_timers (state, due)`,
			`CREATE TABLE IF NOT EXISTS ritchie_quarantine (consumer TEXT NOT NULL, position INTEGER NOT NULL, stream TEXT NOT NULL, event TEXT NOT NULL, payload TEXT NOT NULL, failure TEXT NOT NULL, settled INTEGER NOT NULL, PRIMARY KEY (consumer, position)) STRICT`,
		} {
			if _, err := tx.tx.Exec(statement); err != nil {
				return err
			}
		}
		for _, c := range [][2]string{{"ritchie_consumers", "generation"}, {"ritchie_timers", "period"}} {
			var columns int
			if err := tx.tx.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name = ?`, c[0], c[1]).Scan(&columns); err != nil {
				return err
			}
			if columns > 0 {
				continue
			}
			if _, err := tx.tx.Exec(`ALTER TABLE ` + c[0] + ` ADD COLUMN ` + c[1] + ` INTEGER NOT NULL DEFAULT 0`); err != nil {
				return err
			}
		}
		return nil
	})
}

// Accept adds an event to the event log inside the transaction and returns its position, which is durable and visible to readers when the transaction commits, where an event whose identity the log already holds is not added and has the position of the held event.
func (t *Tx) Accept(e Event) (int64, error) {
	res, err := t.tx.Exec(`INSERT OR IGNORE INTO ritchie_events (stream, event, key, identity, payload, accepted) VALUES (?, ?, ?, ?, ?, ?)`, e.Stream, e.Event, e.Key, e.Identity, e.Payload, e.Accepted)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	var position int64
	err = t.tx.QueryRow(`SELECT position FROM ritchie_events WHERE identity = ?`, e.Identity).Scan(&position)
	return position, err
}

// Timer is one delayed event: the time at which it is due, in nanoseconds of the Unix epoch, the event that the log accepts then, and the period in nanoseconds after which a recurring timer is due again, which is zero for a timer that fires once.
type Timer struct {
	ID       int64
	Due      int64
	Stream   string
	Event    string
	Key      string
	Identity string
	Payload  string
	Period   int64
}

// Schedule stores a pending timer inside the transaction, unless the table holds a timer with its identity in any state, so that a repeated publication schedules nothing.
func (t *Tx) Schedule(timer Timer) error {
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO ritchie_timers (due, state, stream, event, key, identity, payload, period) VALUES (?, 0, ?, ?, ?, ?, ?, ?)`, timer.Due, timer.Stream, timer.Event, timer.Key, timer.Identity, timer.Payload, timer.Period)
	return err
}

// Withdraw marks as cancelled, inside the transaction, every pending timer of an event of a stream with an ordering key.
func (t *Tx) Withdraw(stream, event, key string) error {
	_, err := t.tx.Exec(`UPDATE ritchie_timers SET state = 2 WHERE state = 0 AND stream = ? AND event = ? AND key = ?`, stream, event, key)
	return err
}

// Fire marks a pending timer as fired inside the transaction and reports whether it was pending, so that a timer which a committed transaction cancelled or fired is not fired again.
func (t *Tx) Fire(id int64) (bool, error) {
	res, err := t.tx.Exec(`UPDATE ritchie_timers SET state = 1 WHERE state = 0 AND id = ?`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Recur sets the next due time of a pending recurring timer inside the transaction and reports whether it was pending, so that a recurring timer which a committed transaction cancelled is not due again.
func (t *Tx) Recur(id, due int64) (bool, error) {
	res, err := t.tx.Exec(`UPDATE ritchie_timers SET due = ? WHERE state = 0 AND id = ?`, due, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// Due returns up to limit pending timers that are due at a time, in the order of their due times and then of their scheduling.
func (s *Store) Due(ctx context.Context, now int64, limit int) ([]Timer, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT id, due, stream, event, key, identity, payload, period FROM ritchie_timers WHERE state = 0 AND due <= ? ORDER BY due, id LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Timer
	for rows.Next() {
		var t Timer
		if err := rows.Scan(&t.ID, &t.Due, &t.Stream, &t.Event, &t.Key, &t.Identity, &t.Payload, &t.Period); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Receipt stores, inside the transaction, the outcome of a mutating call under the identity of the call, with the entity and the operation of the call, and keeps the stored outcome of an identity that has one.
func (t *Tx) Receipt(identity, entity, outcome string, at int64) error {
	_, err := t.tx.Exec(`INSERT OR IGNORE INTO ritchie_receipts (identity, entity, outcome, at) VALUES (?, ?, ?, ?)`, identity, entity, outcome, at)
	return err
}

// Receipt returns the stored outcome of the mutating call with an identity, with the entity and the operation that stored it, and reports whether the call has one.
func (s *Store) Receipt(ctx context.Context, identity string) (outcome, entity string, found bool, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT outcome, entity FROM ritchie_receipts WHERE identity = ?`, identity).Scan(&outcome, &entity)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	return outcome, entity, err == nil, err
}

// Response returns the stored response of the request with an identity and reports whether the request has one.
func (s *Store) Response(ctx context.Context, identity string) (status int, media string, body []byte, found bool, err error) {
	err = s.read.QueryRowContext(ctx, `SELECT status, media, body FROM ritchie_responses WHERE identity = ?`, identity).Scan(&status, &media, &body)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil, false, nil
	}
	return status, media, body, err == nil, err
}

// KeepResponse stores the response of the request with an identity, and keeps the stored response of an identity that has one.
func (s *Store) KeepResponse(ctx context.Context, identity string, status int, media string, body []byte, at int64) error {
	if body == nil {
		body = []byte{}
	}
	return s.Commit(ctx, func(tx *Tx) error {
		_, err := tx.tx.Exec(`INSERT OR IGNORE INTO ritchie_responses (identity, status, media, body, at) VALUES (?, ?, ?, ?, ?)`, identity, status, media, body, at)
		return err
	})
}

// End returns the position of the last accepted event that the log retains, or 0 for an empty log.
func (s *Store) End(ctx context.Context) (int64, error) {
	var end sql.NullInt64
	err := s.read.QueryRowContext(ctx, `SELECT max(position) FROM ritchie_events`).Scan(&end)
	return end.Int64, err
}

// Events returns up to limit events of a stream after a position in order of position, of one event name or of every event name when event is empty.
func (s *Store) Events(ctx context.Context, after int64, stream, event string, limit int) ([]Event, error) {
	rows, err := s.read.QueryContext(ctx, `SELECT position, event, key, identity, payload, accepted FROM ritchie_events WHERE stream = ? AND position > ? AND (? = '' OR event = ?) ORDER BY position LIMIT ?`, stream, after, event, event, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		e := Event{Stream: stream}
		if err := rows.Scan(&e.Position, &e.Event, &e.Key, &e.Identity, &e.Payload, &e.Accepted); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Behind returns the count of the retained events of a stream after a position, of one event name or of every event name when event is empty, without the positions that the consumer has settled above it.
func (s *Store) Behind(ctx context.Context, consumer string, after int64, stream, event string) (int64, error) {
	var n int64
	err := s.read.QueryRowContext(ctx, `SELECT count(*) FROM ritchie_events WHERE stream = ? AND position > ? AND (? = '' OR event = ?) AND position NOT IN (SELECT position FROM ritchie_settled WHERE consumer = ?)`, stream, after, event, event, consumer).Scan(&n)
	return n, err
}

// Trim removes the events of a stream before its last keep events and returns the position of the last removed event, which is 0 when the stream holds keep events or fewer, where before, when set, receives that position inside the transaction and before the removal.
func (s *Store) Trim(ctx context.Context, stream string, keep int, before func(tx *Tx, cut int64) error) (int64, error) {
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
		_, err = tx.tx.Exec(`DELETE FROM ritchie_events WHERE stream = ? AND position <= ?`, stream, cut)
		return err
	})
	return cut, err
}

// Unread returns, inside the transaction, the count of the events of a stream after one position and up to another, of one event name or of every event name when event is empty.
func (t *Tx) Unread(after, upTo int64, stream, event string) (int64, error) {
	var n int64
	err := t.tx.QueryRow(`SELECT count(*) FROM ritchie_events WHERE stream = ? AND position > ? AND position <= ? AND (? = '' OR event = ?)`, stream, after, upTo, event, event).Scan(&n)
	return n, err
}

// Progress is the stored progress of a consumer, where Position is the position up to which every event of the consumer is settled, Settled holds the settled positions above it, and each rewind advances Generation.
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

// Settlement is the stored outcome of one activation of a consumer at a generation, where Low is the position up to which every event of the consumer is settled after it, Failure is empty for a completed activation, At is the time of the settlement, and Capacity is the capacity of the quarantine of the consumer.
type Settlement struct {
	Consumer   string
	Generation int64
	Event      Event
	Low        int64
	Failure    string
	At         int64
	Capacity   int
}

// Settle stores the settlement of one activation in one transaction and reports whether the quarantine dropped the event, for which it records the position as settled, raises the position of the consumer to the low position, removes the settled positions at or below it, and places an event with a failure in the quarantine of the consumer while the quarantine holds fewer events than its capacity, where a settlement of an earlier generation of the consumer stores nothing.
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

// Rewind sets the position of a consumer before the first retained event, removes its settled positions, and advances its generation, which it returns.
func (s *Store) Rewind(ctx context.Context, consumer string) (int64, error) {
	var generation int64
	err := s.Commit(ctx, func(tx *Tx) error {
		if _, err := tx.tx.Exec(`DELETE FROM ritchie_settled WHERE consumer = ?`, consumer); err != nil {
			return err
		}
		return tx.tx.QueryRow(`UPDATE ritchie_consumers SET position = 0, generation = generation + 1 WHERE consumer = ? RETURNING generation`, consumer).Scan(&generation)
	})
	return generation, err
}

// Quarantined returns the positions of the events in the quarantine of a consumer with the failure of each, in order of position.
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

// Query executes one SELECT statement of a query over the records of its tables at one committed snapshot and returns the first column of each row as text, where the text {N} in the statement stands for the records of the N-th table with the columns id and s, s being the value of a column of the table, and each argument is bound to the parameter of its position.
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

// expand returns the statement of a query with the text {N} replaced by the records of the N-th table with the columns id and s.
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

// Cursor is one executing SELECT statement of a query, whose rows a caller reads in batches at the one committed snapshot at which the statement started, and which holds a connection until Close or until its context ends.
type Cursor struct {
	rows *sql.Rows
	held []string
	next *string
	done bool
}

// Cursor starts the statement of a query as Query does and returns its cursor, where a store in memory, which has one connection, reads every row at once so that the caller can use the store between two batches.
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

// Next returns the first column of the next rows as text, as many as hold at most limit bytes together and one row at least, and returns no row after the last one.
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

// Done reports whether Next has returned the last row of the statement, which Next knows because it reads one row past each batch.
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

// Fold is one evaluation of an aggregate function of a statement: Step receives the arguments of each row of a group, and Final returns the value of the group.
type Fold interface {
	Step(args []any) error
	Final() (any, error)
}

// DefineScalar registers a deterministic SQL function for every store opened afterwards, where an argument and the result are nil, an int64, a float64, or a string.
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
