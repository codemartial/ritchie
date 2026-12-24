// This file writes the stored form of values as JSON text by appending to a byte slice,
// which is the form that the generated state methods of entities call.
package rlr

import (
	"bytes"
	"errors"
	"math"
	"slices"
	"strconv"
	"sync"
	"unicode/utf8"
)

const (
	lowerHex   = "0123456789abcdef"
	pooledSize = 4 << 10
)

// AppendString appends the JSON string of s.
func AppendString(b []byte, s string) ([]byte, error) {
	b = append(b, '"')
	start := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c >= 0x20 && c < utf8.RuneSelf && c != '"' && c != '\\' {
			i++
			continue
		}
		if c >= utf8.RuneSelf {
			r, n := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && n == 1 {
				return b, errors.New("a String that is not valid UTF-8 has no JSON form")
			}
			i += n
			continue
		}
		b = append(b, s[start:i]...)
		switch c {
		case '"', '\\':
			b = append(b, '\\', c)
		case '\b':
			b = append(b, '\\', 'b')
		case '\f':
			b = append(b, '\\', 'f')
		case '\n':
			b = append(b, '\\', 'n')
		case '\r':
			b = append(b, '\\', 'r')
		case '\t':
			b = append(b, '\\', 't')
		default:
			b = append(b, '\\', 'u', '0', '0', lowerHex[c>>4], lowerHex[c&15])
		}
		i++
		start = i
	}
	b = append(b, s[start:]...)
	return append(b, '"'), nil
}

// AppendText appends, as a JSON string, a text that holds no byte with an escape.
func AppendText(b []byte, s string) []byte {
	b = append(b, '"')
	b = append(b, s...)
	return append(b, '"')
}

// NonFiniteText returns the text that stands for a NaN or an infinity in JSON, or the empty text for another value.
func NonFiniteText(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	}
	return ""
}

// NonFinite returns the Float of a text that NonFiniteText returns.
func NonFinite(text string) (float64, bool) {
	switch text {
	case "NaN":
		return math.NaN(), true
	case "Infinity":
		return math.Inf(1), true
	case "-Infinity":
		return math.Inf(-1), true
	}
	return 0, false
}

// AppendFloat appends the JSON number of f in the ECMAScript number form, or the JSON string of a NaN or an infinity.
func AppendFloat(b []byte, f float64) ([]byte, error) {
	if text := NonFiniteText(f); text != "" {
		return AppendText(b, text), nil
	}
	abs := math.Abs(f)
	if abs == 0 || abs >= 1e-6 && abs < 1e21 {
		return strconv.AppendFloat(b, f, 'f', -1, 64), nil
	}
	b = strconv.AppendFloat(b, f, 'e', -1, 64)
	if n := len(b); n >= 4 && b[n-4] == 'e' && b[n-3] == '-' && b[n-2] == '0' {
		b[n-2] = b[n-1]
		b = b[:n-1]
	}
	return b, nil
}

// AppendInt appends the JSON number of n.
func AppendInt(b []byte, n int64) []byte { return strconv.AppendInt(b, n, 10) }

// AppendBool appends the JSON boolean of v.
func AppendBool(b []byte, v bool) []byte {
	if v {
		return append(b, "true"...)
	}
	return append(b, "false"...)
}

// AppendBytes appends a byte sequence as a JSON array of integer numbers.
func AppendBytes(b, v []byte) []byte {
	b = append(b, '[')
	for i, c := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = strconv.AppendUint(b, uint64(c), 10)
	}
	return append(b, ']')
}

// AppendValue appends the JSON text of a value given in its display form.
func AppendValue(b []byte, v any) ([]byte, error) {
	text, err := JSON(v)
	return append(b, text...), err
}

// EntryTexts collects the texts of the entries of one dictionary and writes them in byte order.
type EntryTexts struct {
	B    []byte
	ends []int
	idx  []int
}

var entryPool = sync.Pool{New: func() any { return new(EntryTexts) }}

// NewEntryTexts returns an empty collection, which AppendSorted or Drop releases.
func NewEntryTexts() *EntryTexts { return entryPool.Get().(*EntryTexts) }

// End marks the end of the entry text that the caller appended to B.
func (e *EntryTexts) End() { e.ends = append(e.ends, len(e.B)) }

// at returns the text of entry i.
func (e *EntryTexts) at(i int) []byte {
	start := 0
	if i > 0 {
		start = e.ends[i-1]
	}
	return e.B[start:e.ends[i]]
}

// AppendSorted appends the JSON array of the entries in the byte order of their texts and releases e.
func (e *EntryTexts) AppendSorted(b []byte) []byte {
	e.idx = e.idx[:0]
	for i := range e.ends {
		e.idx = append(e.idx, i)
	}
	if len(e.idx) > 1 {
		slices.SortFunc(e.idx, func(x, y int) int { return bytes.Compare(e.at(x), e.at(y)) })
	}
	b = append(b, '[')
	for n, i := range e.idx {
		if n > 0 {
			b = append(b, ',')
		}
		b = append(b, e.at(i)...)
	}
	e.Drop()
	return append(b, ']')
}

// Drop releases e without writing its entries, and keeps it for another use when its buffer is at most 4 KiB.
func (e *EntryTexts) Drop() {
	if cap(e.B) > pooledSize {
		return
	}
	clear(e.B[:cap(e.B)])
	e.B, e.ends = e.B[:0], e.ends[:0]
	entryPool.Put(e)
}
