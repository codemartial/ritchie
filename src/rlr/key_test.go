package rlr_test

import (
	"bytes"
	"cmp"
	"strings"
	"testing"

	"ritchie.dev/rlr"
)

// compareKeys orders two keys of one type as a store orders them.
func compareKeys(t *testing.T, a, b any) int {
	t.Helper()
	switch x := a.(type) {
	case int64:
		return cmp.Compare(x, b.(int64))
	case float64:
		return cmp.Compare(x, b.(float64))
	case string:
		return strings.Compare(x, b.(string))
	case []byte:
		return bytes.Compare(x, b.([]byte))
	}
	t.Fatalf("the key %v of type %T is not ordered", a, a)
	return 0
}

// key returns the key of a JSON text under a descriptor and fails the test on an error.
func key(t *testing.T, desc, text string) any {
	t.Helper()
	k, err := rlr.Key(desc, text)
	if err != nil {
		t.Fatalf("Key(%q, %s): %v", desc, text, err)
	}
	return k
}

func TestKeysOrderAsTheirValues(t *testing.T) {
	cases := []struct {
		desc      string
		ascending []string
	}{
		{"i", []string{`-9223372036854775808`, `-1`, `9`, `10`, `9223372036854775807`}},
		{"b", []string{`false`, `true`}},
		{"f", []string{`"-Infinity"`, `-1.5`, `0`, `3`, `1e300`, `"Infinity"`}},
		{"d", []string{`"-12.5"`, `"-0.0001"`, `"0"`, `"0.0001"`, `"1"`, `"9.99"`, `"10"`, `"12345678901234567890.12"`}},
		{"s", []string{`""`, `"A"`, `"a"`, `"a\u0000b"`, `"ab"`}},
		{"D", []string{`"-000001-12-31"`, `"0000-01-01"`, `"2026-01-01"`, `"+010000-01-01"`}},
		{"t", []string{`"00:00:00"`, `"09:00:00"`, `"09:00:00.25"`, `"09:00:00.5"`}},
		{"T", []string{`"0000-01-01T00:00:00+14:00"`, `"2027-01-15T08:00:00Z"`, `"2027-01-15T08:00:00.0001Z"`, `"2027-01-15T08:00:00.0002Z"`, `"9999-12-31T23:59:59-08:00"`}},
		{"u", []string{`"-90s"`, `"-1.5s"`, `"-1s"`, `"0s"`, `"0.000000001s"`, `"2s"`, `"10s"`}},
		{"y", []string{`[]`, `[9]`, `[9,0]`, `[10]`, `[255]`}},
	}
	for _, c := range cases {
		for i := 1; i < len(c.ascending); i++ {
			a, b := c.ascending[i-1], c.ascending[i]
			if got := compareKeys(t, key(t, c.desc, a), key(t, c.desc, b)); got != -1 {
				t.Errorf("the keys of %s and %s under %q compare as %d, want -1", a, b, c.desc, got)
			}
		}
	}
}

func TestEqualValuesHaveOneKey(t *testing.T) {
	cases := []struct{ desc, a, b string }{
		{"d", `"1.0"`, `"1.00"`},
		{"d", `"0"`, `"0.00"`},
		{"f", `0`, `-0`},
		{"T", `"2026-01-01T12:00:00Z"`, `"2026-01-01T13:00:00+01:00"`},
		{"[d", `["1.0","2"]`, `["1.00","2.0"]`},
		{"(sd)", `{"name":"a","amount":"1.5"}`, `{"name":"a","amount":"1.50"}`},
		{"<si", `[{"key":"a","value":1},{"key":"b","value":0}]`, `[{"key":"b","value":0},{"key":"a","value":1}]`},
		{"<di", `[{"key":"1.0","value":1}]`, `[{"key":"1.00","value":1}]`},
		{"?[?T", `[null,"2026-01-01T12:00:00Z"]`, `[null,"2026-01-01T11:00:00-01:00"]`},
	}
	for _, c := range cases {
		if got := compareKeys(t, key(t, c.desc, c.a), key(t, c.desc, c.b)); got != 0 {
			t.Errorf("the keys of %s and %s under %q compare as %d, want 0", c.a, c.b, c.desc, got)
		}
	}
}

func TestUnequalValuesHaveTwoKeys(t *testing.T) {
	cases := []struct{ desc, a, b string }{
		{"[i", `[1,2]`, `[2,1]`},
		{"[s", `["ab","c"]`, `["a","bc"]`},
		{"(ss)", `{"a":"ab","b":"c"}`, `{"a":"a","b":"bc"}`},
		{"[?i", `[null]`, `[0]`},
		{"[[i", `[[1],[]]`, `[[],[1]]`},
		{"<si", `[{"key":"a","value":1}]`, `[{"key":"a","value":2}]`},
		{"[f", `["NaN"]`, `["-Infinity"]`},
		{"r", `{"a":1}`, `{"a":2}`},
	}
	for _, c := range cases {
		if got := compareKeys(t, key(t, c.desc, c.a), key(t, c.desc, c.b)); got == 0 {
			t.Errorf("%s and %s under %q have one key, want two", c.a, c.b, c.desc)
		}
	}
}

func TestAbsentValueAndNaNLackKey(t *testing.T) {
	cases := []struct{ desc, text string }{
		{"?i", `null`},
		{"?(sd)", `null`},
		{"?[<si", `null`},
		{"f", `"NaN"`},
		{"?f", `"NaN"`},
	}
	for _, c := range cases {
		if got := key(t, c.desc, c.text); got != nil {
			t.Errorf("Key(%q, %s) = %v, want nil", c.desc, c.text, got)
		}
	}
}

func TestKeyRejectsOtherTextThanItsType(t *testing.T) {
	cases := []struct{ desc, text string }{
		{"i", `"1"`},
		{"i", `null`},
		{"d", `1.5`},
		{"(si)", `{"a":"x"}`},
		{"(s)", `{"a":"x","b":1}`},
		{"[i", `[1,"2"]`},
		{"x", `1`},
		{"", `1`},
	}
	for _, c := range cases {
		if got, err := rlr.Key(c.desc, c.text); err == nil {
			t.Errorf("Key(%q, %s) = %v, want an error", c.desc, c.text, got)
		}
	}
}
