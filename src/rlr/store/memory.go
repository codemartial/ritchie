//go:build ephemeral

// This file implements the store of a program in the memory of its process, where
// one writer at a time changes the tables in place and reverts a failed body.
package store

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Store is the tables and the event log of one process.
type Store struct {
	loop
	mu     sync.RWMutex
	closed bool
	tables map[string]*table
	log    ledger
	plans  sync.Map
}

// table is the records of one type under their identifiers, with the holders of each unique value.
type table struct {
	columns []Column
	rows    map[any]*record
	holders []map[any]any
}

// record is one version of a record, which no write changes.
type record struct {
	id      any
	version int64
	values  []any
}

// blob is a stored byte string, which differs from the text of the same bytes.
type blob string

// Open opens an empty store and returns an error for a path, because the build has no database.
func Open(path string, _ []string) (*Store, error) {
	if path != "" {
		return nil, errors.New("store: this build of the runtime keeps data in memory only and opens no database file")
	}
	return &Store{
		loop:   newLoop(),
		tables: map[string]*table{},
		log:    ledger{events: map[string][]Event{}, timers: map[int64]Timer{}, consumers: map[string]*consumer{}},
	}, nil
}

// Close ends the commit loop and refuses every later operation.
func (s *Store) Close() error {
	s.halt()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// reading takes the read lock of an open store and returns its release.
func (s *Store) reading(ctx context.Context) (release func(), err error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, ErrClosed
	}
	return s.mu.RUnlock, nil
}

// Define creates the table of a record type when the store has none.
func (s *Store) Define(name string, columns []Column) error {
	if err := checked(name); err != nil {
		return err
	}
	t := &table{columns: slices.Clone(columns), rows: map[any]*record{}, holders: make([]map[any]any, len(columns))}
	for i, c := range columns {
		if err := checked(c.Name); err != nil {
			return err
		}
		if !slices.Contains(columnTypes, c.Type) {
			return fmt.Errorf("store: column %s of table %s has the unknown type %q", c.Name, name, c.Type)
		}
		if c.Unique {
			t.holders[i] = map[any]any{}
		}
	}
	return s.Commit(context.Background(), func(*Tx) error {
		existing := s.tables[name]
		if existing == nil {
			s.tables[name] = t
			return nil
		}
		if !slices.Equal(existing.columns, columns) {
			return fmt.Errorf("store: the store has a table for %s with other columns", name)
		}
		return nil
	})
}

// table returns a table with the indexes of the fields.
func (s *Store) table(name string, fields []string) (*table, []int, error) {
	t := s.tables[name]
	if t == nil {
		return nil, nil, fmt.Errorf("store: the store has no table for %s", name)
	}
	at := make([]int, len(fields))
	for i, f := range fields {
		at[i] = slices.IndexFunc(t.columns, func(c Column) bool { return c.Name == f })
		if at[i] < 0 {
			return nil, nil, fmt.Errorf("store: the table for %s has no column %s", name, f)
		}
	}
	return t, at, nil
}

// stored returns the form in which a table holds a value.
func stored(v any) (any, error) {
	switch v := v.(type) {
	case nil, int64, string, blob:
		return v, nil
	case []byte:
		if v == nil {
			return nil, nil
		}
		return blob(v), nil
	case float64:
		if v != v {
			return nil, nil
		}
		return v, nil
	case int:
		return int64(v), nil
	case bool:
		if v {
			return int64(1), nil
		}
		return int64(0), nil
	}
	return nil, fmt.Errorf("store: a value of type %T has no stored form", v)
}

// loaded returns the form in which a caller receives a stored value.
func loaded(v any) any {
	if b, ok := v.(blob); ok {
		return []byte(b)
	}
	return v
}

// identity returns the form in which two equal stored values are equal in Go.
func identity(v any) any {
	if f, ok := v.(float64); ok && f == math.Trunc(f) && f >= -1<<63 && f < 1<<63 {
		return int64(f)
	}
	return v
}

// admit returns the stored form of a value of a column, or an error when the column has another type.
func (c Column) admit(value any) (any, error) {
	v, err := stored(value)
	if err != nil || v == nil || c.Type == "ANY" {
		return v, err
	}
	kind := ""
	switch n := v.(type) {
	case int64:
		if c.Type == "REAL" {
			return float64(n), nil
		}
		kind = "INTEGER"
	case float64:
		if whole, ok := identity(n).(int64); ok && c.Type == "INTEGER" {
			return whole, nil
		}
		kind = "REAL"
	case string:
		kind = "TEXT"
	case blob:
		kind = "BLOB"
	}
	if kind != c.Type {
		return nil, fmt.Errorf("store: the column %s has the type %s and not %s", c.Name, c.Type, kind)
	}
	return v, nil
}

// load reads the version of a record and the values of the requested fields.
func (s *Store) load(name string, id any, fields []string) (version int64, values []any, found bool, err error) {
	t, at, err := s.table(name, fields)
	if err != nil {
		return 0, nil, false, err
	}
	key, err := stored(id)
	if err != nil {
		return 0, nil, false, err
	}
	r := t.rows[identity(key)]
	if r == nil {
		return 0, nil, false, nil
	}
	values = make([]any, len(at))
	for i, k := range at {
		values[i] = loaded(r.values[k])
	}
	return r.version, values, true, nil
}

// find returns the identifier and the version of the record that holds a value in a field.
func (s *Store) find(name, field string, value any) (id string, version int64, found bool, err error) {
	t, at, err := s.table(name, []string{field})
	if err != nil {
		return "", 0, false, err
	}
	v, err := stored(value)
	if err != nil || v == nil {
		return "", 0, false, err
	}
	v = identity(v)
	var r *record
	if holders := t.holders[at[0]]; holders != nil {
		if key, taken := holders[v]; taken {
			r = t.rows[key]
		}
	} else {
		for _, candidate := range t.rows {
			if identity(candidate.values[at[0]]) == v && (r == nil || compare(candidate.id, r.id) < 0) {
				r = candidate
			}
		}
	}
	if r == nil {
		return "", 0, false, nil
	}
	return fmt.Sprint(r.id), r.version, true, nil
}

// Load reads the version and the requested fields of a record from one committed snapshot.
func (s *Store) Load(ctx context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	release, err := s.reading(ctx)
	if err != nil {
		return 0, nil, false, err
	}
	defer release()
	return s.load(table, id, names)
}

// LoadAll reads the versions and the requested fields of several records from one committed snapshot.
func (s *Store) LoadAll(ctx context.Context, table string, ids []string, names []string) (versions []int64, values [][]any, absent string, err error) {
	release, err := s.reading(ctx)
	if err != nil {
		return nil, nil, "", err
	}
	defer release()
	for _, id := range ids {
		version, row, found, err := s.load(table, id, names)
		if err != nil || !found {
			return nil, nil, id, err
		}
		versions, values = append(versions, version), append(values, row)
	}
	return versions, values, "", nil
}

// Find returns the identifier and the version of the record that holds a value in a field.
func (s *Store) Find(ctx context.Context, table, field string, value any) (id string, version int64, found bool, err error) {
	release, err := s.reading(ctx)
	if err != nil {
		return "", 0, false, err
	}
	defer release()
	return s.find(table, field, value)
}

// Tx is one write transaction with the functions that revert its changes, whose last one runs first.
type Tx struct {
	s    *Store
	undo []func()
}

// revert reverts the changes after the first kept ones.
func (t *Tx) revert(kept int) {
	for i := len(t.undo) - 1; i >= kept; i-- {
		t.undo[i]()
	}
	t.undo = t.undo[:kept]
}

// Load reads a record inside the transaction.
func (t *Tx) Load(_ context.Context, table string, id any, names []string) (version int64, values []any, found bool, err error) {
	return t.s.load(table, id, names)
}

// Find returns the identifier and the version of such a record inside the transaction.
func (t *Tx) Find(_ context.Context, table, field string, value any) (id string, version int64, found bool, err error) {
	return t.s.find(table, field, value)
}

// Commit executes body in one write transaction and keeps its changes when body returns no error.
func (s *Store) Commit(ctx context.Context, body func(*Tx) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.guarded(ctx, body)
}

// guarded executes body under the write lock and reverts its changes unless it succeeds before the context ends.
func (s *Store) guarded(ctx context.Context, body func(*Tx) error) error {
	tx := &Tx{s: s}
	kept := false
	defer func() {
		if !kept {
			tx.revert(0)
		}
	}()
	if err := body(tx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	kept = true
	return nil
}

// together executes the work of a batch under one write lock, where the failure of a piece reverts that piece alone.
func (s *Store) together(batch []*work) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range batch {
		if w.err = w.ctx.Err(); w.err == nil {
			w.err = s.guarded(context.Background(), w.do)
		}
	}
	return nil
}

// replace puts one version of a record in the place of another, where nil stands for no record.
func (t *table) replace(key any, old, next *record) {
	for i, holders := range t.holders {
		if holders == nil {
			continue
		}
		if old != nil && old.values[i] != nil {
			delete(holders, identity(old.values[i]))
		}
		if next != nil && next.values[i] != nil {
			holders[identity(next.values[i])] = key
		}
	}
	if next == nil {
		delete(t.rows, key)
		return
	}
	t.rows[key] = next
}

// put replaces a record inside the transaction and returns ErrDuplicate when another record holds one of its unique values.
func (t *Tx) put(tab *table, key any, old, next *record) error {
	if next != nil {
		for i, holders := range tab.holders {
			if holders == nil || next.values[i] == nil {
				continue
			}
			if holder, taken := holders[identity(next.values[i])]; taken && holder != key {
				return ErrDuplicate
			}
		}
	}
	tab.replace(key, old, next)
	t.undo = append(t.undo, func() { tab.replace(key, next, old) })
	return nil
}

// Insert adds a record at version 1 and returns ErrDuplicate when its identifier or one of its unique values is taken.
func (t *Tx) Insert(table string, id any, names []string, values []any) error {
	if err := matched(table, names, values); err != nil {
		return err
	}
	tab, at, err := t.s.table(table, names)
	if err != nil {
		return err
	}
	own, err := stored(id)
	if err != nil {
		return err
	}
	if own == nil {
		return fmt.Errorf("store: a record of %s has no identifier", table)
	}
	next := &record{id: own, version: 1, values: make([]any, len(tab.columns))}
	for i, k := range at {
		if next.values[k], err = tab.columns[k].admit(values[i]); err != nil {
			return err
		}
	}
	key := identity(own)
	if tab.rows[key] != nil {
		return ErrDuplicate
	}
	return t.put(tab, key, nil, next)
}

// loaded returns the table and the record that an operation changes, or ErrConflict when the record has left the loaded version.
func (t *Tx) loaded(table string, id any, version int64, names []string) (*table, []int, any, *record, error) {
	tab, at, err := t.s.table(table, names)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	key, err := stored(id)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	key = identity(key)
	r := tab.rows[key]
	if r == nil || r.version != version {
		return nil, nil, nil, nil, ErrConflict
	}
	return tab, at, key, r, nil
}

// Update writes the fields of a record and advances its version when the record still has the loaded version.
func (t *Tx) Update(table string, id any, version int64, names []string, values []any) error {
	if err := matched(table, names, values); err != nil {
		return err
	}
	tab, at, key, r, err := t.loaded(table, id, version, names)
	if err != nil {
		return err
	}
	next := &record{id: r.id, version: r.version + 1, values: slices.Clone(r.values)}
	for i, k := range at {
		if next.values[k], err = tab.columns[k].admit(values[i]); err != nil {
			return err
		}
	}
	return t.put(tab, key, r, next)
}

// Vacate sets fields of a record to NULL and keeps its version when the record still has the loaded version.
func (t *Tx) Vacate(table string, id any, version int64, names []string) error {
	tab, at, key, r, err := t.loaded(table, id, version, names)
	if err != nil {
		return err
	}
	next := &record{id: r.id, version: r.version, values: slices.Clone(r.values)}
	for _, k := range at {
		next.values[k] = nil
	}
	return t.put(tab, key, r, next)
}

// Delete removes a record when the record still has the loaded version, and returns ErrConflict otherwise.
func (t *Tx) Delete(table string, id any, version int64) error {
	tab, _, key, r, err := t.loaded(table, id, version, nil)
	if err != nil {
		return err
	}
	return t.put(tab, key, r, nil)
}

// snapshot returns the identifier and one column of every record of a table in the order of the identifiers.
func (s *Store) snapshot(name, column string) ([][]any, error) {
	t, at, err := s.table(name, []string{column})
	if err != nil {
		return nil, err
	}
	rows := make([][]any, 0, len(t.rows))
	for _, r := range t.rows {
		rows = append(rows, []any{r.id, r.values[at[0]]})
	}
	return rows, nil
}

// Query executes one SELECT statement of a query at one committed snapshot and returns its rows as text.
func (s *Store) Query(ctx context.Context, tables []string, column, statement string, args []any) ([]string, error) {
	held, known := s.plans.Load(statement)
	if !known {
		p, err := prepare(statement, len(tables))
		if err != nil {
			return nil, err
		}
		held, _ = s.plans.LoadOrStore(statement, p)
	}
	e := &execution{ctx: ctx, args: make([]any, len(args)), tables: make([][][]any, len(tables))}
	for i, a := range args {
		var err error
		if e.args[i], err = stored(a); err != nil {
			return nil, err
		}
	}
	release, err := s.reading(ctx)
	if err != nil {
		return nil, err
	}
	for i, name := range tables {
		if first := slices.Index(tables, name); first < i {
			e.tables[i] = e.tables[first]
		} else if e.tables[i], err = s.snapshot(name, column); err != nil {
			break
		}
	}
	release()
	if err != nil {
		return nil, err
	}
	for i, rows := range e.tables {
		if slices.Index(tables, tables[i]) == i {
			slices.SortFunc(rows, func(a, b []any) int { return compare(a[0], b[0]) })
		}
	}
	return held.(*plan).texts(e)
}

// Cursor is the result of one SELECT statement of a query.
type Cursor struct {
	held []string
	done bool
}

// Cursor executes the statement of a query as Query does and returns a cursor over its rows.
func (s *Store) Cursor(ctx context.Context, tables []string, column, statement string, args []any) (*Cursor, error) {
	held, err := s.Query(ctx, tables, column, statement, args)
	return &Cursor{held: held}, err
}

// Next returns the next rows, up to limit bytes and one row at least.
func (c *Cursor) Next(limit int) ([]string, error) {
	n, size := 0, 0
	for n < len(c.held) && (n == 0 || size+len(c.held[n]) <= limit) {
		size += len(c.held[n])
		n++
	}
	out := c.held[:n:n]
	c.held = c.held[n:]
	c.done = len(c.held) == 0
	return out, nil
}

// Done reports whether Next has returned the last row of the statement.
func (c *Cursor) Done() bool { return c.done }

// Close releases the rows of the cursor.
func (c *Cursor) Close() error {
	c.held = nil
	return nil
}

// rank returns the position of the type of a stored value in the order of all values.
func rank(v any) int {
	switch v.(type) {
	case nil:
		return 0
	case int64, float64:
		return 1
	case string:
		return 2
	}
	return 3
}

// compare orders two stored values: absent values, numbers, texts, and byte strings.
func compare(a, b any) int {
	if c := cmp.Compare(rank(a), rank(b)); c != 0 {
		return c
	}
	switch a := a.(type) {
	case int64:
		if b, ok := b.(int64); ok {
			return cmp.Compare(a, b)
		}
		return -against(b.(float64), a)
	case float64:
		if b, ok := b.(float64); ok {
			return cmp.Compare(a, b)
		}
		return against(a, b.(int64))
	case string:
		return strings.Compare(a, b.(string))
	case blob:
		return strings.Compare(string(a), string(b.(blob)))
	}
	return 0
}

// against orders a number against an integer without a loss of digits.
func against(f float64, n int64) int {
	switch {
	case f < -1<<63:
		return -1
	case f >= 1<<63:
		return 1
	}
	whole := math.Trunc(f)
	return cmp.Or(cmp.Compare(int64(whole), n), cmp.Compare(f, whole))
}

// text returns the text of a stored value.
func text(v any) string {
	switch v := v.(type) {
	case string:
		return v
	case blob:
		return string(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'g', -1, 64)
	}
	return ""
}
