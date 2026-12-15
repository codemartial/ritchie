package view

import (
	"context"
	"slices"
	"strings"
	"testing"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const accounts = "Account"

// open returns a store in memory with the table of accounts.
func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open("", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	if err := st.Define(accounts, []store.Column{{Name: store.State, Type: "TEXT"}}); err != nil {
		t.Fatal(err)
	}
	return st
}

// insert stores an account with a state.
func insert(t *testing.T, st *store.Store, state string) {
	t.Helper()
	err := st.Commit(context.Background(), func(tx *store.Tx) error {
		return tx.Insert(accounts, rlr.NewUUId().String(), []string{store.State}, []any{state})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestDecimalKeysCompareAsDecimals(t *testing.T) {
	texts := []string{"-12345678901234567890.12", "-123", "-12.5", "-12", "-0.0001", "0", "0.00", "0.0001", "0.1", "0.10", "1", "1.0", "9.99", "10", "12", "12.5", "123", "12345678901234567890.12", "12345678901234567890.13"}
	for _, a := range texts {
		for _, b := range texts {
			da, _ := rlr.ReadDecimal(a)
			db, _ := rlr.ReadDecimal(b)
			ka, errA := decimalKey([]any{a})
			kb, errB := decimalKey([]any{b})
			if errA != nil || errB != nil {
				t.Fatalf("decimalKey(%s), decimalKey(%s): %v, %v", a, b, errA, errB)
			}
			if got, want := strings.Compare(ka.(string), kb.(string)), rlr.CompareDecimal(da, db); got != want {
				t.Errorf("keys of %s and %s compare as %d, want %d", a, b, got, want)
			}
		}
	}
	if key, err := decimalKey([]any{nil}); key != nil || err != nil {
		t.Errorf("decimalKey(nil) = %v, %v, want no value", key, err)
	}
}

func TestDecimalSumKeepsDigits(t *testing.T) {
	st := open(t)
	for _, total := range []string{"12345678901234567890.12", "0.01", "0.10", "0.20"} {
		insert(t, st, `{"total":"`+total+`","region":"West"}`)
	}
	insert(t, st, `{"region":"West"}`)
	insert(t, st, `{"total":null,"region":"East"}`)
	rows, err := st.Query(context.Background(), []string{accounts}, store.State, `SELECT json_array(a0.s ->> '$.region', ritchie_dsum(a0.s ->> '$.total'), ritchie_davg(a0.s ->> '$.total'), ritchie_dmin(a0.s ->> '$.total'), ritchie_dmax(a0.s ->> '$.total'), ritchie_dec('+', '0.10', '0.20')) FROM {0} AS a0 GROUP BY a0.s ->> '$.region' ORDER BY a0.s ->> '$.region'`, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`["East","0",null,null,null,"0.30"]`, `["West","12345678901234567890.43","3086419725308641972.6075","0.01","12345678901234567890.12","0.30"]`}
	if !slices.Equal(rows, want) {
		t.Errorf("rows = %v, want %v", rows, want)
	}
	rows, err = st.Query(context.Background(), []string{accounts}, store.State, `SELECT json_array(ritchie_dec('/', '1', '0.00'), ritchie_dec('%', '1', '0'), ritchie_nonzero(2), ritchie_nonzero('0.5')) FROM {0} AS a0 LIMIT 1`, nil)
	if want := []string{`[null,null,2,"0.5"]`}; err != nil || !slices.Equal(rows, want) {
		t.Errorf("rows = %v, %v, want %v", rows, err, want)
	}
	for _, divisor := range []string{"0", "0.0", "'0.00'"} {
		if _, err := st.Query(context.Background(), []string{accounts}, store.State, `SELECT ritchie_nonzero(`+divisor+`) FROM {0} AS a0`, nil); err == nil {
			t.Errorf("ritchie_nonzero(%s) returned a row, want a failure of the statement", divisor)
		}
	}
}

func TestBucketStartsAtStepMultiple(t *testing.T) {
	cases := []struct{ value, step, kind, want string }{
		{"2026-11-03", "86400s", "Date", "2026-11-03"},
		{"2026-11-03", "604800s", "Date", "2026-10-29"},
		{"1969-12-31", "604800s", "Date", "1969-12-25"},
		{"1970-01-01", "604800s", "Date", "1970-01-01"},
		{"2026-11-29T23:30:00+05:30", "86400s", "DateTime", "2026-11-29T00:00:00Z"},
		{"2026-11-30T00:10:00-03:00", "86400s", "DateTime", "2026-11-30T00:00:00Z"},
		{"2026-11-29T23:59:59.999Z", "3600s", "DateTime", "2026-11-29T23:00:00Z"},
		{"1969-12-31T23:59:59Z", "3600s", "DateTime", "1969-12-31T23:00:00Z"},
		{"13:47:10", "900s", "Time", "13:45:00"},
	}
	for _, c := range cases {
		got, err := bucket([]any{c.value, c.step, c.kind})
		if err != nil || got != c.want {
			t.Errorf("bucket(%s, %s, %s) = %v, %v, want %s", c.value, c.step, c.kind, got, err, c.want)
		}
	}
	if got, err := bucket([]any{nil, "60s", "Date"}); got != nil || err != nil {
		t.Errorf("bucket of an absent value = %v, %v, want no value", got, err)
	}
	for _, c := range [][]any{{"2026-11-03", "3600s", "Date"}, {"2026-11-03", "0s", "Date"}, {"2026-11-03", "-86400s", "Date"}} {
		if got, err := bucket(c); err == nil {
			t.Errorf("bucket(%v) = %v, want an error", c, got)
		}
	}
}
