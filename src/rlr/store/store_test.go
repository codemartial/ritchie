package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"

	"ritchie.dev/rlr"
)

var account = []Column{{Name: "balance", Type: "INTEGER"}, {Name: "email", Type: "TEXT", Unique: true}}

// open opens a store at path with the declarations, defines the Account table, and closes the store when the test ends.
func open(t *testing.T, path string, declarations ...string) *Store {
	t.Helper()
	s, err := Open(path, declarations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if err := s.Define("Account", account); err != nil {
		t.Fatal(err)
	}
	return s
}

// create inserts an account.
func create(t *testing.T, s *Store, id, email string, balance int64) {
	t.Helper()
	err := s.Commit(context.Background(), func(tx *Tx) error {
		return tx.Insert("Account", id, []string{"balance", "email"}, []any{balance, email})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// balance returns the version and the balance of an account.
func balance(t *testing.T, s *Store, id string) (int64, int64) {
	t.Helper()
	version, values, found, err := s.Load(context.Background(), "Account", id, []string{"balance"})
	if err != nil || !found {
		t.Fatalf("load %s: found %v, error %v", id, found, err)
	}
	return version, values[0].(int64)
}

// deposit adds amount to the balance of an account in one transaction and returns the number of executions.
func deposit(s *Store, id string, amount int64, loaded func()) (int, error) {
	ctx := context.Background()
	executions := 0
	err := Retry(ctx, func() error {
		executions++
		version, values, found, err := s.Load(ctx, "Account", id, []string{"balance"})
		if err != nil || !found {
			return errors.Join(err, errors.New("absent"))
		}
		if loaded != nil && executions == 1 {
			loaded()
		}
		return s.Commit(ctx, func(tx *Tx) error {
			return tx.Update("Account", id, version, []string{"balance"}, []any{values[0].(int64) + amount})
		})
	})
	return executions, err
}

// file returns the path of a new database file, or an empty path for a runtime that has no database.
func file(t *testing.T) string {
	if rlr.Ephemeral {
		return ""
	}
	return filepath.Join(t.TempDir(), "program.db")
}

// stores returns the paths of a file-backed and an in-memory store by mode name.
func stores(t *testing.T) map[string]string {
	return map[string]string{"file": file(t), "memory": ""}
}

func TestStaleTransactionReexecutes(t *testing.T) {
	for name, path := range stores(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t, path)
			create(t, s, "a", "a@example.com", 100)
			executions, err := deposit(s, "a", 5, func() {
				if n, err := deposit(s, "a", 7, nil); err != nil || n != 1 {
					t.Fatalf("inner deposit: %d executions, error %v", n, err)
				}
			})
			if err != nil || executions != 2 {
				t.Fatalf("outer deposit: %d executions, error %v", executions, err)
			}
			if version, got := balance(t, s, "a"); got != 112 || version != 3 {
				t.Fatalf("balance %d at version %d, want 112 at version 3", got, version)
			}
		})
	}
}

func TestConcurrentDepositsAllStored(t *testing.T) {
	for name, path := range stores(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t, path)
			ids := []string{"a", "b", "c"}
			for _, id := range ids {
				create(t, s, id, id+"@example.com", 0)
			}
			const workers, rounds = 8, 25
			var wg sync.WaitGroup
			for w := range workers {
				wg.Go(func() {
					for r := range rounds {
						if _, err := deposit(s, ids[(w+r)%len(ids)], 1, nil); err != nil {
							t.Error(err)
							return
						}
					}
				})
			}
			wg.Wait()
			var total int64
			for _, id := range ids {
				_, b := balance(t, s, id)
				total += b
			}
			if total != workers*rounds {
				t.Fatalf("total %d, want %d", total, workers*rounds)
			}
		})
	}
}

func TestRepeatedIdentifierIsDuplicate(t *testing.T) {
	s := open(t, "")
	create(t, s, "a", "a@example.com", 1)
	for _, c := range []struct{ id, email string }{{"a", "other@example.com"}, {"b", "a@example.com"}} {
		err := s.Commit(context.Background(), func(tx *Tx) error {
			return tx.Insert("Account", c.id, []string{"balance", "email"}, []any{int64(0), c.email})
		})
		if !errors.Is(err, ErrDuplicate) {
			t.Fatalf("insert %v: %v, want ErrDuplicate", c, err)
		}
	}
	create(t, s, "b", "b@example.com", 1)
	err := s.Commit(context.Background(), func(tx *Tx) error {
		return tx.Update("Account", "b", 1, []string{"email"}, []any{"a@example.com"})
	})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("update to a taken unique value: %v, want ErrDuplicate", err)
	}
}

func TestFailedBodyStoresNothing(t *testing.T) {
	s := open(t, "")
	create(t, s, "a", "a@example.com", 10)
	failure := errors.New("domain error")
	err := s.Commit(context.Background(), func(tx *Tx) error {
		if err := tx.Update("Account", "a", 1, []string{"balance"}, []any{int64(99)}); err != nil {
			return err
		}
		if err := tx.Insert("Account", "b", []string{"balance", "email"}, []any{int64(1), "b@example.com"}); err != nil {
			return err
		}
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if version, got := balance(t, s, "a"); got != 10 || version != 1 {
		t.Fatalf("balance %d at version %d, want 10 at version 1", got, version)
	}
	if _, _, found, _ := s.Load(context.Background(), "Account", "b", nil); found {
		t.Fatal("the insertion of a failed transaction is stored")
	}
}

func TestAnUpdateOfAnAbsentRecordIsAConflict(t *testing.T) {
	s := open(t, "")
	err := s.Commit(context.Background(), func(tx *Tx) error {
		return tx.Update("Account", "nobody", 1, []string{"balance"}, []any{int64(1)})
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("%v, want ErrConflict", err)
	}
}

func TestVacatedUniqueValuesCanBeExchanged(t *testing.T) {
	s := open(t, "")
	create(t, s, "a", "a@example.com", 1)
	create(t, s, "b", "b@example.com", 2)
	ctx := context.Background()
	exchange := func(vacate bool) error {
		return s.Commit(ctx, func(tx *Tx) error {
			for _, id := range []string{"a", "b"} {
				if !vacate {
					continue
				}
				if err := tx.Vacate("Account", id, 1, []string{"email"}); err != nil {
					return err
				}
			}
			if err := tx.Update("Account", "a", 1, []string{"email"}, []any{"b@example.com"}); err != nil {
				return err
			}
			return tx.Update("Account", "b", 1, []string{"email"}, []any{"a@example.com"})
		})
	}
	if err := exchange(false); !errors.Is(err, ErrDuplicate) {
		t.Errorf("an exchange without Vacate = %v, want ErrDuplicate", err)
	}
	if err := exchange(true); err != nil {
		t.Fatalf("an exchange after Vacate = %v, want no error", err)
	}
	for id, want := range map[string]string{"a": "b@example.com", "b": "a@example.com"} {
		version, values, _, err := s.Load(ctx, "Account", id, []string{"email"})
		if err != nil || version != 2 || values[0] != want {
			t.Errorf("load %s = version %d, email %v, error %v, want version 2 and %s", id, version, values, err, want)
		}
	}
	err := s.Commit(ctx, func(tx *Tx) error { return tx.Vacate("Account", "a", 1, []string{"email"}) })
	if !errors.Is(err, ErrConflict) {
		t.Errorf("Vacate at a version that the record has left = %v, want ErrConflict", err)
	}
}

func TestRetryStopsWhenItsContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	attempts := 0
	err := Retry(ctx, func() error {
		attempts++
		if attempts == 3 {
			cancel()
		}
		return ErrConflict
	})
	if !errors.Is(err, context.Canceled) || attempts != 3 {
		t.Fatalf("%v after %d attempts", err, attempts)
	}
}

func TestCaseDistinctNamesAreSeparate(t *testing.T) {
	s := open(t, "")
	ctx := context.Background()
	for _, table := range []string{"Order", "order", "ORDER", "o_rder"} {
		if err := s.Define(table, []Column{{Name: "name", Type: "TEXT"}, {Name: "Name", Type: "TEXT"}, {Name: "n_ame", Type: "TEXT"}}); err != nil {
			t.Fatal(err)
		}
		err := s.Commit(ctx, func(tx *Tx) error {
			return tx.Insert(table, "k", []string{"name", "Name", "n_ame"}, []any{table + "1", table + "2", table + "3"})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"Order", "order", "ORDER", "o_rder"} {
		_, values, found, err := s.Load(ctx, table, "k", []string{"name", "Name", "n_ame"})
		if err != nil || !found || values[0] != table+"1" || values[1] != table+"2" || values[2] != table+"3" {
			t.Fatalf("%s: %v, found %v, error %v", table, values, found, err)
		}
	}
}

func TestMisuseIsAnError(t *testing.T) {
	s := open(t, "")
	ctx := context.Background()
	create(t, s, "a", "a@example.com", 1)
	if _, _, _, err := s.Load(ctx, "Account", "a", []string{"absent"}); err == nil {
		t.Error("a load of a field that the table lacks returned no error")
	}
	if err := s.Define("Account", []Column{{Name: "balance", Type: "TEXT"}}); err == nil {
		t.Error("a second definition with other columns returned no error")
	}
	if err := s.Define("Account", account); err != nil {
		t.Errorf("a second definition with the same columns: %v", err)
	}
	if err := s.Define("a\x00b", nil); err == nil {
		t.Error("a table name with a NUL byte returned no error")
	}
	for name, change := range map[string]func(*Tx) error{
		"surplus values": func(tx *Tx) error { return tx.Update("Account", "a", 1, nil, []any{"b", int64(1)}) },
		"text in an integer column": func(tx *Tx) error {
			return tx.Update("Account", "a", 1, []string{"balance"}, []any{"twelve"})
		},
	} {
		if err := s.Commit(ctx, change); err == nil || errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v, want an error other than a conflict", name, err)
		}
	}
}

func TestATransactionReadsItsOwnChanges(t *testing.T) {
	for name, path := range stores(t) {
		t.Run(name, func(t *testing.T) {
			s := open(t, path)
			create(t, s, "a", "a@example.com", 1)
			err := s.Commit(context.Background(), func(tx *Tx) error {
				if err := tx.Update("Account", "a", 1, []string{"balance"}, []any{int64(2)}); err != nil {
					return err
				}
				version, values, found, err := tx.Load(context.Background(), "Account", "a", []string{"balance"})
				if err != nil || !found || version != 2 || values[0] != int64(2) {
					t.Errorf("version %d, values %v, found %v, error %v", version, values, found, err)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestQueryReadsOneSnapshot(t *testing.T) {
	s, err := Open(file(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.Define("Account", []Column{{Name: "state", Type: "TEXT"}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const accounts, each = 8, 100
	balances := make([]int, accounts)
	err = s.Commit(ctx, func(tx *Tx) error {
		for i := range accounts {
			balances[i] = each
			if err := tx.Insert("Account", fmt.Sprint(i), []string{"state"}, []any{fmt.Sprintf(`{"n":%d,"name":"a'; DROP TABLE x; --","balance":%d}`, i, each)}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var writers sync.WaitGroup
	writers.Go(func() {
		for round := 0; ; round++ {
			select {
			case <-stop:
				return
			default:
			}
			from, to := round%accounts, (round+3)%accounts
			err := s.Commit(ctx, func(tx *Tx) error {
				for id, delta := range map[int]int{from: -1, to: 1} {
					version, values, _, err := tx.Load(ctx, "Account", fmt.Sprint(id), []string{"state"})
					if err != nil {
						return err
					}
					var state struct {
						N       int    `json:"n"`
						Name    string `json:"name"`
						Balance int    `json:"balance"`
					}
					if err := json.Unmarshal([]byte(values[0].(string)), &state); err != nil {
						return err
					}
					state.Balance += delta
					text, _ := json.Marshal(state)
					if err := tx.Update("Account", fmt.Sprint(id), version, []string{"state"}, []any{string(text)}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Errorf("a writer failed: %v", err)
				return
			}
		}
	})
	statement := `SELECT json_object('id', id, 'n', s ->> '$.n') FROM {0} WHERE ((s ->> '$.n') >= (?1 ->> '$')) AND ((s ->> '$.name') = (?2 ->> '$')) ORDER BY (s ->> '$.n') DESC, id`
	for range 200 {
		rows, err := s.Query(ctx, []string{"Account"}, "state", statement, []any{"2", `"a'; DROP TABLE x; --"`})
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != accounts-2 {
			t.Fatalf("the query returned %d rows, want %d", len(rows), accounts-2)
		}
		last := accounts
		for _, row := range rows {
			var state struct {
				ID string `json:"id"`
				N  int    `json:"n"`
			}
			if err := json.Unmarshal([]byte(row), &state); err != nil {
				t.Fatal(err)
			}
			if state.N >= last || state.N < 2 || state.ID != fmt.Sprint(state.N) {
				t.Fatalf("the row %s is out of order or outside the predicate", row)
			}
			last = state.N
		}
		all, err := s.Query(ctx, []string{"Account"}, "state", `SELECT s ->> '$.balance' FROM {0}`, nil)
		if err != nil {
			t.Fatal(err)
		}
		sum := 0
		for _, b := range all {
			n, _ := strconv.Atoi(b)
			sum += n
		}
		if sum != accounts*each {
			t.Fatalf("the balances of one result sum to %d, want %d", sum, accounts*each)
		}
	}
	close(stop)
	writers.Wait()
}

func TestLogAcceptsEveryEventAtItsOwnPosition(t *testing.T) {
	s := open(t, file(t))
	if err := s.DefineLog(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var positions []int64
	for range 3 {
		err := s.Commit(ctx, func(tx *Tx) error {
			position, err := tx.Accept(Event{Stream: "orders", Event: "Placed", Payload: "1"})
			positions = append(positions, position)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if end, err := s.End(ctx); err != nil || end != 3 || !slices.Equal(positions, []int64{1, 2, 3}) {
		t.Errorf("three equal events have the positions %v and the end is %d, %v, want the positions 1, 2, and 3", positions, end, err)
	}
}

func TestStartedActivationIsListedUntilSettledOrRewound(t *testing.T) {
	s := open(t, file(t))
	if err := s.DefineLog(); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for range 3 {
		if err := s.Commit(ctx, func(tx *Tx) error {
			_, err := tx.Accept(Event{Stream: "orders", Event: "Placed", Payload: "1"})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Begin(ctx, "c", 0); err != nil {
		t.Fatal(err)
	}
	started := func() []int64 {
		t.Helper()
		events, err := s.Interrupted(ctx, "c")
		if err != nil {
			t.Fatal(err)
		}
		var positions []int64
		for _, e := range events {
			if e.Stream != "orders" || e.Event != "Placed" || e.Payload != "1" {
				t.Errorf("the started event at position %d is %+v, want the accepted event", e.Position, e)
			}
			positions = append(positions, e.Position)
		}
		return positions
	}
	for _, position := range []int64{2, 1, 3} {
		if current, err := s.Start(ctx, "c", 0, position); err != nil || !current {
			t.Fatalf("the start at position %d reported current=%t, %v, want a stored start", position, current, err)
		}
	}
	if current, err := s.Start(ctx, "c", 1, 3); err != nil || current {
		t.Errorf("a start at another generation reported current=%t, %v, want no stored start", current, err)
	}
	if got := started(); !slices.Equal(got, []int64{1, 2, 3}) {
		t.Errorf("the started positions are %v, want 1, 2, and 3", got)
	}
	if _, err := s.Settle(ctx, Settlement{Consumer: "c", Event: Event{Position: 2}, Low: 0}); err != nil {
		t.Fatal(err)
	}
	if got := started(); !slices.Equal(got, []int64{1, 3}) {
		t.Errorf("the started positions after one settlement are %v, want 1 and 3", got)
	}
	if _, err := s.Rewind(ctx, "c"); err != nil {
		t.Fatal(err)
	}
	if got := started(); len(got) != 0 {
		t.Errorf("the started positions after a rewind are %v, want none", got)
	}
}

func TestCursorBatchesFitByteLimit(t *testing.T) {
	for _, path := range []string{file(t), ""} {
		s, err := Open(path, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if err := s.Define("Item", []Column{{Name: "state", Type: "TEXT"}}); err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		insert := func(from, to int) {
			t.Helper()
			err := s.Commit(ctx, func(tx *Tx) error {
				for i := from; i < to; i++ {
					if err := tx.Insert("Item", fmt.Sprint(i), []string{"state"}, []any{fmt.Sprintf(`{"n":%d}`, 1000+i)}); err != nil {
						return err
					}
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		insert(0, 100)
		c, err := s.Cursor(ctx, []string{"Item"}, "state", `SELECT s FROM {0} ORDER BY s ->> '$.n'`, nil)
		if err != nil {
			t.Fatal(err)
		}
		const row = len(`{"n":1000}`)
		total, batches := 0, 0
		for {
			rows, err := c.Next(3*row + 1)
			if err != nil {
				t.Fatal(err)
			}
			if len(rows) == 0 {
				break
			}
			if batches == 0 {
				insert(100, 200)
			}
			if len(rows) > 3 {
				t.Fatalf("a batch holds %d rows, want 3 at most under the limit", len(rows))
			}
			if last := total+len(rows) == 100; c.Done() != last {
				t.Fatalf("after %d rows the cursor reports done = %t, want %t", total+len(rows), c.Done(), last)
			}
			for _, r := range rows {
				if want := fmt.Sprintf(`{"n":%d}`, 1000+total); r != want {
					t.Fatalf("row %d = %s, want %s", total, r, want)
				}
				total++
			}
			batches++
		}
		if total != 100 || batches != 34 {
			t.Fatalf("the cursor of the store %q returned %d rows in %d batches, want the 100 rows of its snapshot in 34 batches", path, total, batches)
		}
		one, err := s.Cursor(ctx, []string{"Item"}, "state", `SELECT s FROM {0}`, nil)
		if err != nil {
			t.Fatal(err)
		}
		if rows, err := one.Next(1); err != nil || len(rows) != 1 {
			t.Fatalf("a limit below the size of a row gave %d rows and the error %v, want one row", len(rows), err)
		}
		if err := errors.Join(one.Close(), c.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueryGivesRowsOfStatement(t *testing.T) {
	s, err := Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	records := map[string][]string{
		"Shop": {`{"city":"Pune","n":1}`, `{"city":"Oslo","n":2}`, `{"city":null,"n":3}`},
		"Sale": {`{"shop":1,"k":1.0,"v":5}`, `{"shop":1,"k":1,"v":9}`, `{"shop":2,"k":2.50,"v":7}`, `{"shop":2,"k":2.5,"v":3}`, `{"shop":1,"k":1.00,"v":9}`},
	}
	for table, states := range records {
		if err := s.Define(table, []Column{{Name: "state", Type: "TEXT"}}); err != nil {
			t.Fatal(err)
		}
		err := s.Commit(ctx, func(tx *Tx) error {
			for i, state := range states {
				if err := tx.Insert(table, fmt.Sprint(i+1), []string{"state"}, []any{state}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name, statement string
		args            []any
		want            []string
	}{
		{"absent values order first", `SELECT s ->> '$.n' FROM {0} ORDER BY (s ->> '$.city'), id`, nil, []string{"3", "2", "1"}},
		{"a comparison with an absent value admits no row", `SELECT id FROM {0} WHERE ((s ->> '$.city') <> (?1 ->> '$'))`, []any{`"Pune"`}, []string{"2"}},
		{"an order and a limit", `SELECT id FROM {0} ORDER BY (s ->> '$.n') DESC LIMIT 2`, nil, []string{"3", "2"}},
		{"a count of no rows", `SELECT count(*) FROM {0} WHERE ((s ->> '$.n') > (?1 ->> '$'))`, []any{"9"}, []string{"0"}},
		{"the first row represents a group", `SELECT json_object('k', s ->> '$.k', 'n', count(*)) FROM {1} GROUP BY (s ->> '$.k') ORDER BY (s ->> '$.k')`, nil,
			[]string{`{"k":1.0,"n":3}`, `{"k":2.5,"n":2}`}},
		{"the row of the greatest value represents a group", `SELECT json_object('k', s ->> '$.k', 'v', max(s ->> '$.v')) FROM {1} GROUP BY (s ->> '$.k') ORDER BY (s ->> '$.k')`, nil,
			[]string{`{"k":1,"v":9}`, `{"k":2.5,"v":7}`}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := s.Query(ctx, []string{"Shop", "Sale"}, "state", c.statement, c.args)
			if err != nil || !slices.Equal(got, c.want) {
				t.Errorf("got %q, error %v, want %q", got, err, c.want)
			}
		})
	}
}
