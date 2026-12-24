package rlr

import (
	"math"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAppendWritesStoredForms(t *testing.T) {
	text := func(b []byte, err error) string {
		if err != nil {
			return "error"
		}
		return string(b)
	}
	cases := []struct {
		name, got, want string
	}{
		{"plain string", text(AppendString(nil, "plain")), `"plain"`},
		{"quote and backslash", text(AppendString(nil, `a"b\c`)), `"a\"b\\c"`},
		{"control characters", text(AppendString(nil, "\x00\x1f\b\f\n\r\t")), `"\u0000\u001f\b\f\n\r\t"`},
		{"characters beyond ASCII", text(AppendString(nil, "é日\U0001F600\u2028<>&\x7f")), "\"é日\U0001F600\u2028<>&\x7f\""},
		{"invalid UTF-8", text(AppendString(nil, "a\xffb")), "error"},
		{"float with fraction", text(AppendFloat(nil, 0.375)), "0.375"},
		{"float without fraction", text(AppendFloat(nil, 3)), "3"},
		{"negative zero", text(AppendFloat(nil, math.Copysign(0, -1))), "-0"},
		{"large float", text(AppendFloat(nil, 1e21)), "1e+21"},
		{"small float", text(AppendFloat(nil, 2.5e-10)), "2.5e-10"},
		{"float below a millionth", text(AppendFloat(nil, 9.5e-7)), "9.5e-7"},
		{"largest float below the exponent form", text(AppendFloat(nil, 123456789012345680000)), "123456789012345680000"},
		{"infinity", text(AppendFloat(nil, math.Inf(1))), `"Infinity"`},
		{"negative infinity", text(AppendFloat(nil, math.Inf(-1))), `"-Infinity"`},
		{"not a number", text(AppendFloat(nil, math.NaN())), `"NaN"`},
		{"bytes", string(AppendBytes(nil, []byte{9, 10, 255})), "[9,10,255]"},
		{"no bytes", string(AppendBytes(nil, nil)), "[]"},
		{"booleans", string(AppendBool(AppendBool(nil, true), false)), "truefalse"},
		{"text", string(AppendText(nil, "12.50")), `"12.50"`},
	}
	for _, c := range cases {
		if c.got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, c.got, c.want)
		}
	}
}

func TestEntryTextsSortByBytes(t *testing.T) {
	cases := []struct {
		name    string
		entries []string
		want    string
	}{
		{"no entry", nil, `[]`},
		{"one entry", []string{`{"key":"k","value":1}`}, `[{"key":"k","value":1}]`},
		{"string keys", []string{`{"key":"web","value":1}`, `{"key":"gift","value":2}`, `{"key":"Zed","value":3}`},
			`[{"key":"Zed","value":3},{"key":"gift","value":2},{"key":"web","value":1}]`},
		{"integer keys", []string{`{"key":9,"value":"a"}`, `{"key":10,"value":"b"}`, `{"key":1,"value":"c"}`, `{"key":-1,"value":"d"}`},
			`[{"key":-1,"value":"d"},{"key":1,"value":"c"},{"key":10,"value":"b"},{"key":9,"value":"a"}]`},
	}
	for _, c := range cases {
		e := NewEntryTexts()
		for _, entry := range c.entries {
			e.B = append(e.B, entry...)
			e.End()
		}
		if got := string(e.AppendSorted(nil)); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestDictionaryHasOneJSONText(t *testing.T) {
	m := map[string]int64{}
	for i := range 40 {
		m["k"+strconv.Itoa(i)] = int64(i)
	}
	want, err := JSON(Entries(m, Plain[string], Plain[int64]))
	if err != nil {
		t.Fatal(err)
	}
	for range 50 {
		got, err := JSON(Entries(m, Plain[string], Plain[int64]))
		if err != nil || string(got) != string(want) {
			t.Fatalf("got %s (%v), want %s", got, err, want)
		}
	}
}

// read returns the fault text of one read of a text, or "ok".
func read(text string, f func(r *Reader)) string {
	r := &Reader{}
	r.Reset(text, nil)
	f(r)
	if err := r.Err(); err != nil {
		return err.Error()
	}
	return "ok"
}

func TestReaderReadsScalars(t *testing.T) {
	check := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s: got %s, want %s", name, got, want)
		}
	}
	var s string
	check("escapes", read(`"a\"\\\/\b\f\n\r\t\u00e9\ud83d\ude00"`, func(r *Reader) { s = r.String() }), "ok")
	check("escapes value", s, "a\"\\/\b\f\n\r\t\u00e9\U0001F600")
	var n int64
	check("least Int", read("-9223372036854775808", func(r *Reader) { n = r.Int() }), "ok")
	check("least Int value", strconv.FormatInt(n, 10), "-9223372036854775808")
	var f float64
	check("float", read("1e+21", func(r *Reader) { f = r.Float() }), "ok")
	check("float value", strconv.FormatFloat(f, 'g', -1, 64), "1e+21")
	for text, want := range map[string]string{`"NaN"`: "NaN", `"Infinity"`: "+Inf", `"-Infinity"`: "-Inf"} {
		check("float "+text, read(text, func(r *Reader) { f = r.Float() }), "ok")
		check("float value of "+text, strconv.FormatFloat(f, 'g', -1, 64), want)
	}
	var i8 int8
	check("Int8", read("-128", func(r *Reader) { i8 = ReadInt[int8](r) }), "ok")
	check("Int8 value", strconv.Itoa(int(i8)), "-128")
	var bs []byte
	check("bytes", read(" [ 9 , 10 ] ", func(r *Reader) { bs = r.Bytes() }), "ok")
	check("bytes value", string(AppendBytes(nil, bs)), "[9,10]")
	var e uint32
	check("enum", read(`"PAID"`, func(r *Reader) { e = ReadEnum[uint32](r, []string{"OPEN", "PAID"}) }), "ok")
	check("enum value", strconv.Itoa(int(e)), "1")
	var d Decimal
	check("decimal", read(`"12.50"`, func(r *Reader) { d = r.Decimal() }), "ok")
	check("decimal value", DecimalText(d), "12.50")
	var set BitSet
	check("bit set", read(`"0x00000000000000ff"`, func(r *Reader) { set = r.BitSet() }), "ok")
	check("bit set value", set.String(), "0x00000000000000ff")
}

func TestReaderRejectsMalformedText(t *testing.T) {
	cases := []struct {
		name, text string
		read       func(r *Reader)
		want       string
	}{
		{"text after the value", `1 2`, func(r *Reader) { r.Int() }, "text follows the JSON value"},
		{"null for a string", `null`, func(r *Reader) { _ = r.String() }, "null is not a value of this type"},
		{"number for a string", `7`, func(r *Reader) { _ = r.String() }, "the JSON value is not a string"},
		{"control character in a string", "\"a\nb\"", func(r *Reader) { _ = r.String() }, "the JSON string is malformed"},
		{"unpaired surrogate", `"\ud800"`, func(r *Reader) { _ = r.String() }, "the JSON string holds a malformed escape or an unpaired surrogate"},
		{"invalid UTF-8", "\"\xff\"", func(r *Reader) { _ = r.String() }, "the text is not valid UTF-8"},
		{"fraction for an integer", `1.5`, func(r *Reader) { r.Int() }, "1.5 is outside the range of the integer type"},
		{"integer beyond Int", `9223372036854775808`, func(r *Reader) { r.Int() }, "9223372036854775808 is outside the range of the integer type"},
		{"integer beyond Int8", `128`, func(r *Reader) { ReadInt[int8](r) }, "128 is outside the range of the integer type"},
		{"integer beyond Byte", `256`, func(r *Reader) { r.Byte() }, "256 is outside the Byte range"},
		{"leading zero", `01`, func(r *Reader) { r.Int() }, "the JSON number is malformed"},
		{"float beyond the range", `1e999`, func(r *Reader) { r.Float() }, "1e999 is outside the Float range"},
		{"string for a float", `"1.5"`, func(r *Reader) { r.Float() }, "the JSON value is not a number"},
		{"string for a boolean", `"x"`, func(r *Reader) { r.Bool() }, "the JSON value is not a boolean"},
		{"member not of the enum", `"GONE"`, func(r *Reader) { ReadEnum[uint32](r, []string{"OPEN"}) }, `"GONE" is not a member of the enum`},
		{"number for an array", `1`, func(r *Reader) { r.Begin('[') }, "the JSON value is not an array"},
	}
	for _, c := range cases {
		if got := read(c.text, c.read); got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

var pointNames = []string{`"x":`, `"y":`, `"tag":`}

// readPoint reads an object with the required members x and y and the optional member tag.
func readPoint(r *Reader) (x, y int64, tag string) {
	var seen Fields
	r.Begin('{')
	for n := 0; r.Next(n, '}'); n++ {
		switch r.Member(pointNames, n, &seen) {
		case 0:
			x = r.Int()
		case 1:
			y = r.Int()
		case 2:
			tag = r.String()
		}
	}
	r.Complete(&seen, pointNames, 2)
	return x, y, tag
}

func TestReaderReadsMembersInAnyOrder(t *testing.T) {
	cases := []struct {
		name, text, want string
	}{
		{"written order", `{"x":1,"y":2,"tag":"t"}`, "1 2 t ok"},
		{"another order", `{"tag":"t","y":2,"x":1}`, "1 2 t ok"},
		{"white space", " { \"x\" : 1 ,\n\"y\" : 2 } ", "1 2  ok"},
		{"escaped name", `{"\u0078":1,"y":2}`, "1 2  ok"},
		{"optional member absent", `{"x":1,"y":2}`, "1 2  ok"},
		{"required member absent", `{"x":1}`, `1 0  missing property "y"`},
		{"unknown member", `{"x":1,"y":2,"z":3}`, `1 2  unknown property "z"`},
		{"member twice", `{"x":1,"x":2,"y":3}`, `1 0  the property "x" occurs twice`},
		{"missing comma", `{"x":1 "y":2}`, "1 0  the JSON text is malformed"},
		{"trailing comma", `{"x":1,"y":2,}`, "1 2  the JSON value is not a string"},
		{"not an object", `[1]`, "0 0  the JSON value is not an object"},
	}
	for _, c := range cases {
		var x, y int64
		var tag string
		fault := read(c.text, func(r *Reader) { x, y, tag = readPoint(r) })
		if got := strconv.FormatInt(x, 10) + " " + strconv.FormatInt(y, 10) + " " + tag + " " + fault; got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

func TestReaderRecordsFieldSpans(t *testing.T) {
	text := `{"tag":"a,b}","x":[1,{"k":"]"}],"y":-2}`
	spans := make([]Span, len(pointNames))
	r := &Reader{}
	if err := r.Spans(text, pointNames, spans); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range spans {
		got = append(got, text[s.Start:s.End])
	}
	if want := `[1,{"k":"]"}] | -2 | "a,b}"`; strings.Join(got, " | ") != want {
		t.Errorf("got %s, want %s", strings.Join(got, " | "), want)
	}
}

func TestReaderReadsTokenFormThroughDecoder(t *testing.T) {
	var got []int64
	fault := read(`[[1,2],[3]]`, func(r *Reader) {
		r.Begin('[')
		for n := 0; r.Next(n, ']'); n++ {
			got = append(got, ReadWith(r, func(in *Tokens) ([]int64, error) { return DecodeArray(in, DecodeInt[int64]) })...)
		}
	})
	if fault != "ok" || len(got) != 3 || got[2] != 3 {
		t.Errorf("got %v with %s, want [1 2 3] with ok", got, fault)
	}
}

func TestAppendedScalarsEqualJSON(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	oracle := func(v any) string {
		t.Helper()
		text, err := JSON(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(text)
	}
	for range 100000 {
		f := math.Float64frombits(rng.Uint64())
		if math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		got, _ := AppendFloat(nil, f)
		if want := oracle(f); string(got) != want {
			t.Fatalf("Float %v: got %s, want %s", f, got, want)
		}
		if back := read(string(got), func(r *Reader) {
			if r.Float() != f {
				r.fail("another Float")
			}
		}); back != "ok" {
			t.Fatalf("Float %v read back: %s", f, back)
		}
	}
	for range 100000 {
		b := make([]byte, rng.IntN(24))
		for i := range b {
			b[i] = byte(rng.IntN(0x90))
		}
		s := string(b)
		if !utf8.ValidString(s) {
			continue
		}
		got, err := AppendString(nil, s)
		if want := oracle(s); err != nil || string(got) != want {
			t.Fatalf("String %q: got %s (%v), want %s", s, got, err, want)
		}
		if back := read(string(got), func(r *Reader) {
			if r.String() != s {
				r.fail("another String")
			}
		}); back != "ok" {
			t.Fatalf("String %q read back: %s", s, back)
		}
	}
	for range 20000 {
		lit := strconv.FormatInt(rng.Int64()>>rng.IntN(60), 10) + "." + strconv.Itoa(rng.IntN(1000000)) + "E" + strconv.Itoa(rng.IntN(200)-100)
		d, fault := ParseDecimal(lit)
		if fault != NoFault {
			continue
		}
		if got, want := string(AppendText(nil, DecimalText(d))), oracle(d); got != want {
			t.Fatalf("Decimal %s: got %s, want %s", lit, got, want)
		}
	}
}

func FuzzReaderString(f *testing.F) {
	for _, seed := range []string{``, `""`, `"a\"b"`, `"\ud83d\ude00"`, `"\ud800"`, `"\u12"`, "\"\x00\"", `"\`, `{"x":1}`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		r := &Reader{}
		r.Reset(text, nil)
		s := r.String()
		if r.Err() != nil {
			return
		}
		if _, err := Decode(Raw(text), DecodeString); err != nil {
			t.Fatalf("the reader accepts %q, which the token decoder rejects: %v", text, err)
		}
		again, err := AppendString(nil, s)
		if err != nil {
			t.Fatalf("the string read from %q has no JSON form: %v", text, err)
		}
		r.Reset(string(again), nil)
		if back := r.String(); r.Err() != nil || back != s {
			t.Fatalf("%q read back as %q (%v)", s, back, r.Err())
		}
	})
}

func FuzzReaderSkip(f *testing.F) {
	for _, seed := range []string{`{"a":[1,2,{"b":"]"}],"c":null}`, `[`, `}`, `"x`, `1,2`, ``} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		r := &Reader{}
		r.Reset(text, nil)
		r.Skip()
		_ = r.Err()
	})
}
