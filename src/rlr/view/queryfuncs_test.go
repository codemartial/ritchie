//go:build !ephemeral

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
}

func TestFaultingArithmeticFailsStatement(t *testing.T) {
	st := open(t)
	insert(t, st, `{}`)
	cases := []struct{ call, want string }{
		{`ritchie_dec('/', '1', '0.00')`, zeroDivision},
		{`ritchie_dec('%', '1', '0')`, zeroDivision},
		{`ritchie_dec('*', '9E6144', '10')`, outOfRange},
		{`ritchie_int('/', 'Int64', 1, 0)`, zeroDivision},
		{`ritchie_int('%', 'Int64', 1, 0)`, zeroDivision},
		{`ritchie_int('+', 'Int64', 9223372036854775807, 1)`, outOfRange},
		{`ritchie_int('-', 'Int64', -9223372036854775807 - 1, 1)`, outOfRange},
		{`ritchie_int('*', 'Int64', 4294967296, 4294967296)`, outOfRange},
		{`ritchie_int('/', 'Int64', -9223372036854775807 - 1, -1)`, outOfRange},
		{`ritchie_int('+', 'Int32', 2147483647, 1)`, outOfRange},
		{`ritchie_int('-', 'Byte', 0, 1)`, outOfRange},
		{`ritchie_isum_int8(value) FROM json_each('[100, 27, 1]')`, outOfRange},
	}
	for _, c := range cases {
		statement := "SELECT " + c.call
		if !strings.Contains(c.call, "FROM") {
			statement += " FROM {0} AS a0"
		}
		_, err := st.Query(context.Background(), []string{accounts}, store.State, statement, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.call, err, c.want)
		}
	}
}

func TestRuntimeFunctionsComputeAsRitchie(t *testing.T) {
	st := open(t)
	insert(t, st, `{}`)
	statement := `SELECT json_array(
		ritchie_int('+', 'Int64', 9223372036854775806, 1), ritchie_int('*', 'Int64', -4294967296, 2147483648), ritchie_int('%', 'Int64', -9223372036854775807 - 1, -1),
		ritchie_int('/', 'Int32', -7, 2), ritchie_int('%', 'Int32', -7, 2), ritchie_int('+', 'Int8', 1, NULL),
		ritchie_flt('/', 3, 2), ritchie_flt('%', 5.5, 2.5), ritchie_fjson(ritchie_flt('/', 1.0, 0), 0), ritchie_fjson(ritchie_flt('/', 0, 0), 0),
		ritchie_fjson(ritchie_flt('+', 'NaN', 1), 1), ritchie_fjson(ritchie_f('-Infinity'), 0), ritchie_f('NaN'), ritchie_f(3) / 2,
		ritchie_text('endsWith', 'other', char(0) || 'b'), ritchie_text('startsWith', 'a' || char(0) || 'b', 'a' || char(0) || 'b'), ritchie_text('contains', 'abc', NULL),
		(SELECT ritchie_isum_int8(value) FROM json_each('[100, 27, -128]')))
		FROM {0} AS a0`
	rows, err := st.Query(context.Background(), []string{accounts}, store.State, statement, nil)
	want := []string{`[9223372036854775807,-9223372036854775808,0,-3,-1,null,1.5,0.5,"\"Infinity\"","\"NaN\"","null","\"-Infinity\"",null,1.5,0,1,null,-1]`}
	if err != nil || !slices.Equal(rows, want) {
		t.Errorf("rows = %v, %v, want %v", rows, err, want)
	}
}

func TestKeyFunctionOrdersStoredValues(t *testing.T) {
	st := open(t)
	for _, took := range []string{"10s", "2s", "-1.5s"} {
		insert(t, st, `{"took":"`+took+`"}`)
	}
	insert(t, st, `{"took":null}`)
	rows, err := st.Query(context.Background(), []string{accounts}, store.State, `SELECT json_quote(a0.s ->> '$.took') FROM {0} AS a0 ORDER BY ritchie_key('?u', a0.s -> '$.took')`, nil)
	if want := []string{`null`, `"-1.5s"`, `"2s"`, `"10s"`}; err != nil || !slices.Equal(rows, want) {
		t.Errorf("rows = %v, %v, want %v", rows, err, want)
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
		{"2026-01-01T00:00:00.7Z", "0.5s", "DateTime", "2026-01-01T00:00:00.5Z"},
		{"1969-12-31T23:59:59.9Z", "0.25s", "DateTime", "1969-12-31T23:59:59.75Z"},
		{"2026-01-01T00:00:01.2Z", "1.5s", "DateTime", "2026-01-01T00:00:00Z"},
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
