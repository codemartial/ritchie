// This file reads the stored form of values from one JSON text in a single pass,
// which is the form that the generated state methods of entities call.
package rlr

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

const FieldLimit = 256

// Fields is a set of member indexes below FieldLimit.
type Fields [FieldLimit / 64]uint64

// Set adds the index k.
func (f *Fields) Set(k int) { f[k>>6] |= 1 << (k & 63) }

// Has reports whether the set holds the index k.
func (f *Fields) Has(k int) bool { return f[k>>6]&(1<<(k&63)) != 0 }

// Any reports whether the set holds an index.
func (f *Fields) Any() bool { return f[0]|f[1]|f[2]|f[3] != 0 }

// Meets reports whether the set and g hold a common index.
func (f *Fields) Meets(g *Fields) bool {
	return f[0]&g[0]|f[1]&g[1]|f[2]&g[2]|f[3]&g[3] != 0
}

// FieldsOf returns the set of the given indexes.
func FieldsOf(ks ...int) (f Fields) {
	for _, k := range ks {
		f.Set(k)
	}
	return f
}

// Span is the byte range of the value of one member in a text.
type Span struct{ Start, End int }

var EntryNames = []string{`"key":`, `"value":`}

const depthLimit = 10000

// Reader reads one JSON text, and after its first fault every read returns a zero value.
type Reader struct {
	s     string
	i     int
	err   error
	depth int
	spans []Span
	field int
}

// Reset starts the reader on a text, whose top-level member spans go to spans when it is not nil.
func (r *Reader) Reset(text string, spans []Span) {
	clear(spans)
	*r = Reader{s: text, spans: spans, field: -1}
	if !utf8.ValidString(text) {
		r.fail("the text is not valid UTF-8")
	}
}

// Err returns the first fault, which is also raised by text after the value.
func (r *Reader) Err() error {
	if r.err == nil && r.peek() != 0 {
		r.fail("text follows the JSON value")
	}
	return r.err
}

// fail records the first fault and ends the text.
func (r *Reader) fail(msg string) {
	if r.err == nil {
		r.err = errors.New(msg)
	}
	r.i = len(r.s)
}

// peek skips white space and returns the next byte, or 0 at the end of the text.
func (r *Reader) peek() byte {
	for r.i < len(r.s) {
		c := r.s[r.i]
		if c > ' ' {
			return c
		}
		if c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			r.fail("the JSON text is malformed")
			return 0
		}
		r.i++
	}
	return 0
}

// Begin reads the byte that opens an object or an array.
func (r *Reader) Begin(open byte) {
	if r.peek() != open {
		if open == '{' {
			r.fail("the JSON value is not an object")
		} else {
			r.fail("the JSON value is not an array")
		}
		return
	}
	if r.depth++; r.depth > depthLimit {
		r.fail("the JSON value is nested too deeply")
		return
	}
	r.i++
}

// Next reports whether the composite that Begin opened has an element after its first n, and reads its end otherwise.
func (r *Reader) Next(n int, closing byte) bool {
	c := r.peek()
	switch {
	case c == closing:
		r.i++
		r.depth--
		return false
	case n == 0 && c != 0:
		return true
	case c == ',' && n > 0:
		r.i++
		return true
	}
	r.fail("the JSON text is malformed")
	return false
}

// Member reads a member name and returns its index in names, each of which is the quoted name with a colon.
func (r *Reader) Member(names []string, hint int, seen *Fields) int {
	r.peek()
	rest := r.s[r.i:]
	k := -1
	if hint < len(names) && strings.HasPrefix(rest, names[hint]) {
		k = hint
	} else {
		for j, name := range names {
			if strings.HasPrefix(rest, name) {
				k = j
				break
			}
		}
	}
	if k >= 0 {
		r.i += len(names[k])
	} else if k = r.named(names); k < 0 {
		return -1
	}
	if seen.Has(k) {
		r.fail("the property " + names[k][:len(names[k])-1] + " occurs twice")
		return -1
	}
	seen.Set(k)
	return k
}

// named reads a member name that is not in the written form and returns its index in names.
func (r *Reader) named(names []string) int {
	name := r.String()
	if r.peek() != ':' {
		r.fail("the JSON text is malformed")
		return -1
	}
	r.i++
	for j, lit := range names {
		if lit[1:len(lit)-2] == name {
			return j
		}
	}
	r.fail("unknown property " + strconv.Quote(name))
	return -1
}

// Field is Member for the object of a state, and it starts the span of the value.
func (r *Reader) Field(names []string, hint int, seen *Fields) int {
	k := r.Member(names, hint, seen)
	if k >= 0 {
		r.peek()
		r.field = k
		r.spans[k].Start = r.i
	}
	return k
}

// NextField is Next for the object of a state, and it ends the span of the value before it.
func (r *Reader) NextField(n int) bool {
	if r.field >= 0 {
		r.spans[r.field].End = r.i
		r.field = -1
	}
	return r.Next(n, '}')
}

// Complete raises a fault when a member other than the one at the index optional is not in seen.
func (r *Reader) Complete(seen *Fields, names []string, optional int) {
	if r.err != nil {
		return
	}
	for k, lit := range names {
		if k != optional && !seen.Has(k) {
			r.fail("missing property " + lit[:len(lit)-1])
			return
		}
	}
}

// Fixed raises a fault when an array that was read has another length than its type.
func (r *Reader) Fixed(got, want int) {
	if got != want && r.err == nil {
		r.fail("the array holds " + strconv.Itoa(got) + " elements, not " + strconv.Itoa(want))
	}
}

// Null reads a null when one is next and reports whether it did.
func (r *Reader) Null() bool {
	if r.peek() == 'n' && strings.HasPrefix(r.s[r.i:], "null") {
		r.i += len("null")
		return true
	}
	return false
}

// raw returns the content of the next JSON string, which is a part of the text when it holds no escape.
func (r *Reader) raw() string {
	if r.peek() != '"' {
		if r.Null() {
			r.fail("null is not a value of this type")
		} else {
			r.fail("the JSON value is not a string")
		}
		return ""
	}
	start := r.i + 1
	for i := start; i < len(r.s); i++ {
		c := r.s[i]
		if c >= 0x20 && c != '"' && c != '\\' {
			continue
		}
		switch c {
		case '"':
			r.i = i + 1
			return r.s[start:i]
		case '\\':
			return r.unescape(start, i)
		}
		r.fail("the JSON string is malformed")
		return ""
	}
	r.fail("the JSON string is malformed")
	return ""
}

// unescape returns the content of a JSON string from its first escape at position i on.
func (r *Reader) unescape(start, i int) string {
	b := append([]byte(nil), r.s[start:i]...)
	for i < len(r.s) {
		c := r.s[i]
		switch {
		case c == '"':
			r.i = i + 1
			return string(b)
		case c < 0x20:
			r.fail("the JSON string is malformed")
			return ""
		case c != '\\':
			b = append(b, c)
			i++
			continue
		}
		if i+1 >= len(r.s) {
			break
		}
		i += 2
		switch r.s[i-1] {
		case '"', '\\', '/':
			b = append(b, r.s[i-1])
		case 'b':
			b = append(b, '\b')
		case 'f':
			b = append(b, '\f')
		case 'n':
			b = append(b, '\n')
		case 'r':
			b = append(b, '\r')
		case 't':
			b = append(b, '\t')
		case 'u':
			c, n := r.escaped(i)
			if n == 0 {
				r.fail("the JSON string holds a malformed escape or an unpaired surrogate")
				return ""
			}
			b = utf8.AppendRune(b, c)
			i += n
		default:
			r.fail("the JSON string is malformed")
			return ""
		}
	}
	r.fail("the JSON string is malformed")
	return ""
}

// escaped returns the character of the escape whose four digits start at position i and the bytes read from i, or 0.
func (r *Reader) escaped(i int) (rune, int) {
	hi, ok := r.hex4(i)
	switch {
	case !ok || hi >= 0xdc00 && hi <= 0xdfff:
		return 0, 0
	case hi < 0xd800 || hi > 0xdbff:
		return rune(hi), 4
	}
	if i+6 > len(r.s) || r.s[i+4] != '\\' || r.s[i+5] != 'u' {
		return 0, 0
	}
	lo, ok := r.hex4(i + 6)
	if !ok || lo < 0xdc00 || lo > 0xdfff {
		return 0, 0
	}
	return 0x10000 + (rune(hi)-0xd800)<<10 + (rune(lo) - 0xdc00), 10
}

// hex4 returns the number of the four hexadecimal digits at position i.
func (r *Reader) hex4(i int) (uint16, bool) {
	if i+4 > len(r.s) {
		return 0, false
	}
	n, err := strconv.ParseUint(r.s[i:i+4], 16, 16)
	return uint16(n), err == nil
}

// String reads a JSON string into a value that holds no part of the text.
func (r *Reader) String() string { return strings.Clone(r.raw()) }

// number returns the text of the next JSON number and whether it has neither a fraction nor an exponent.
func (r *Reader) number() (text string, integer bool) {
	c := r.peek()
	if c != '-' && (c < '0' || c > '9') {
		if r.Null() {
			r.fail("null is not a value of this type")
		} else {
			r.fail("the JSON value is not a number")
		}
		return "", false
	}
	s, i := r.s, r.i
	if c == '-' {
		i++
	}
	digits := func() int {
		from := i
		for i < len(s) && s[i] >= '0' && s[i] <= '9' {
			i++
		}
		return i - from
	}
	lead := i
	if n := digits(); n == 0 || n > 1 && s[lead] == '0' {
		r.fail("the JSON number is malformed")
		return "", false
	}
	integer = true
	if i < len(s) && s[i] == '.' {
		i++
		integer = false
		if digits() == 0 {
			r.fail("the JSON number is malformed")
			return "", false
		}
	}
	if i < len(s) && (s[i] == 'e' || s[i] == 'E') {
		i++
		integer = false
		if i < len(s) && (s[i] == '+' || s[i] == '-') {
			i++
		}
		if digits() == 0 {
			r.fail("the JSON number is malformed")
			return "", false
		}
	}
	text = s[r.i:i]
	r.i = i
	return text, integer
}

// Int reads a JSON integer number within the Int range.
func (r *Reader) Int() int64 {
	text, integer := r.number()
	if r.err != nil {
		return 0
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if !integer || err != nil {
		r.fail(text + " is outside the range of the integer type")
		return 0
	}
	return n
}

// ReadInt reads a JSON integer number within the range of T.
func ReadInt[T Integer](r *Reader) T {
	n := r.Int()
	if int64(T(n)) != n {
		r.fail(strconv.FormatInt(n, 10) + " is outside the range of the integer type")
		return 0
	}
	return T(n)
}

// Byte reads a JSON integer number within the Byte range.
func (r *Reader) Byte() uint8 {
	n := r.Int()
	if n < 0 || n > math.MaxUint8 {
		r.fail(strconv.FormatInt(n, 10) + " is outside the Byte range")
		return 0
	}
	return uint8(n)
}

// Bytes reads an array of integer numbers as a byte sequence.
func (r *Reader) Bytes() []byte {
	out := []byte{}
	r.Begin('[')
	for n := 0; r.Next(n, ']'); n++ {
		out = append(out, r.Byte())
	}
	return out
}

// Float reads a JSON number, or the string of a NaN or an infinity, and rejects a number beyond the Float range.
func (r *Reader) Float() float64 {
	if r.peek() == '"' {
		f, ok := NonFinite(r.raw())
		if !ok {
			r.fail("the JSON value is not a number")
		}
		return f
	}
	text, _ := r.number()
	if r.err != nil {
		return 0
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		r.fail(text + " is outside the Float range")
		return 0
	}
	return f
}

// Bool reads a JSON boolean.
func (r *Reader) Bool() bool {
	c := r.peek()
	rest := r.s[r.i:]
	switch {
	case c == 't' && strings.HasPrefix(rest, "true"):
		r.i += len("true")
		return true
	case c == 'f' && strings.HasPrefix(rest, "false"):
		r.i += len("false")
		return false
	case r.Null():
		r.fail("null is not a value of this type")
	default:
		r.fail("the JSON value is not a boolean")
	}
	return false
}

// parsed reads a JSON string through a parser of its content.
func parsed[T any](r *Reader, parse func(string) (T, error)) (v T) {
	s := r.raw()
	if r.err != nil {
		return v
	}
	v, err := parse(s)
	if err != nil {
		r.fail(err.Error())
	}
	return v
}

// Decimal reads the stored text of a Decimal.
func (r *Reader) Decimal() Decimal {
	return parsed(r, func(s string) (Decimal, error) {
		d, fault := ReadDecimal(s)
		if fault != NoFault {
			return Decimal{}, errors.New(s + " is not a Decimal value")
		}
		return d, nil
	})
}

// Date reads the stored text of a Date.
func (r *Reader) Date() Date { return parsed(r, ReadDate) }

// Time reads the stored text of a Time.
func (r *Reader) Time() Time { return parsed(r, ReadTime) }

// Duration reads the stored text of a Duration.
func (r *Reader) Duration() Duration { return parsed(r, ReadDuration) }

// DateTime reads the stored text of a DateTime.
func (r *Reader) DateTime() DateTime {
	return parsed(r, func(s string) (DateTime, error) {
		dt, _, err := ReadDateTime(s)
		return dt, err
	})
}

// BitSet reads the stored text of a BitSet.
func (r *Reader) BitSet() BitSet { return parsed(r, readBitSet) }

// UUId reads the stored text of a UUId.
func (r *Reader) UUId() UUId {
	return parsed(r, func(s string) (UUId, error) {
		id, fault := UUIdFromString(s)
		if fault != NoFault {
			return UUId{}, errors.New(s + " is not a UUId value")
		}
		return id, nil
	})
}

// ReadEnum reads the member-name string of an enum.
func ReadEnum[T ~uint32](r *Reader, names []string) T {
	s := r.raw()
	if r.err != nil {
		return 0
	}
	for i, n := range names {
		if n == s {
			return T(i)
		}
	}
	r.fail(strconv.Quote(s) + " is not a member of the enum")
	return 0
}

// Skip reads one JSON value without its content.
func (r *Reader) Skip() {
	depth := 0
	for {
		switch c := r.peek(); c {
		case 0:
			r.fail("the JSON text is malformed")
			return
		case '{', '[':
			depth++
			r.i++
		case '}', ']':
			depth--
			r.i++
		case '"':
			r.skipString()
		case ',', ':':
			if depth == 0 {
				r.fail("the JSON text is malformed")
				return
			}
			r.i++
			continue
		default:
			for r.i < len(r.s) && !ends(r.s[r.i]) {
				r.i++
			}
		}
		if depth <= 0 || r.err != nil {
			if depth < 0 {
				r.fail("the JSON text is malformed")
			}
			return
		}
	}
}

// ends reports whether a byte ends a JSON number or literal.
func ends(c byte) bool {
	return c == ',' || c == ':' || c == ']' || c == '}' || c <= ' '
}

// skipString reads a JSON string without its content.
func (r *Reader) skipString() {
	for i := r.i + 1; i < len(r.s); i++ {
		switch r.s[i] {
		case '\\':
			i++
		case '"':
			r.i = i + 1
			return
		}
	}
	r.fail("the JSON string is malformed")
}

// ReadWith reads one JSON value through a decoder of the token form.
func ReadWith[T any](r *Reader, d Decoder[T]) (v T) {
	r.peek()
	start := r.i
	r.Skip()
	if r.err != nil {
		return v
	}
	v, err := Decode(Raw(r.s[start:r.i]), d)
	if err != nil {
		r.fail(err.Error())
	}
	return v
}

// Spans records in spans the span of each member of the object of a state, whose names are given as for Member.
func (r *Reader) Spans(text string, names []string, spans []Span) error {
	var seen Fields
	r.Reset(text, spans)
	r.Begin('{')
	hint := 0
	for n := 0; r.NextField(n); n++ {
		hint = r.Field(names, hint, &seen) + 1
		r.Skip()
	}
	return r.Err()
}
