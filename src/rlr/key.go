// This file computes the key of a stored value, which is the form in which a store
// compares two values as the language compares them, from the JSON text of the value
// and a descriptor of its type.
package rlr

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
)

const (
	KeyBool     = 'b'
	KeyInt      = 'i'
	KeyFloat    = 'f'
	KeyDecimal  = 'd'
	KeyText     = 's'
	KeyDate     = 'D'
	KeyTime     = 't'
	KeyDateTime = 'T'
	KeyDuration = 'u'
	KeyBytes    = 'y'
	KeyNullable = '?'
	KeyArray    = '['
	KeyStruct   = '('
	KeyEnd      = ')'
	KeyDict     = '<'
	KeyRaw      = 'r'
	KeyPart     = '='
)

// Key returns the key of the value of a JSON text, which is nil for an absent value and for a NaN.
func Key(desc, text string) (any, error) {
	k := keyer{desc: desc}
	k.r.Reset(text, nil)
	v := k.top()
	if err := k.r.Err(); err != nil {
		return nil, err
	}
	if k.fault != nil || k.i != len(desc) {
		return nil, errors.Join(k.fault, fmt.Errorf("the key descriptor %q is malformed", desc))
	}
	return v, nil
}

// keyer reads one JSON text under a key descriptor.
type keyer struct {
	desc  string
	i     int
	r     Reader
	fault error
}

// letter returns the next letter of the descriptor, or 0 at its end.
func (k *keyer) letter() byte {
	if k.i >= len(k.desc) {
		k.fault = errors.New("the key descriptor ends early")
		return 0
	}
	k.i++
	return k.desc[k.i-1]
}

// top returns the key of a value that is not a part of another value.
func (k *keyer) top() any {
	switch c := k.letter(); c {
	case KeyNullable:
		if k.r.Null() {
			k.skip()
			return nil
		}
		return k.top()
	case KeyBool:
		if k.r.Bool() {
			return int64(1)
		}
		return int64(0)
	case KeyInt:
		return k.r.Int()
	case KeyFloat:
		f := k.r.Float()
		if f != f {
			return nil
		}
		return f
	case KeyDecimal:
		return DecimalKeyText(k.r.Decimal())
	case KeyText:
		return k.r.String()
	case KeyDate:
		return int64(k.r.Date().day)
	case KeyTime:
		return k.r.Time().ns
	case KeyBytes:
		return k.r.Bytes()
	case KeyRaw:
		return k.raw()
	case KeyPart:
		return k.part(nil)
	case 0:
		return nil
	default:
		k.i--
		return k.part(nil)
	}
}

// raw returns the JSON text of the next value.
func (k *keyer) raw() string {
	r := &k.r
	r.peek()
	start := r.i
	r.Skip()
	return strings.Clone(r.s[start:r.i])
}

// skip passes the descriptor of one type without a value.
func (k *keyer) skip() {
	switch k.letter() {
	case KeyNullable, KeyArray:
		k.skip()
	case KeyDict:
		k.skip()
		k.skip()
	case KeyStruct:
		for k.i < len(k.desc) && k.desc[k.i] != KeyEnd {
			k.skip()
		}
		k.letter()
	}
}

// part appends the bytes of a value, from which the length of the value follows.
func (k *keyer) part(b []byte) []byte {
	r := &k.r
	switch c := k.letter(); c {
	case KeyNullable:
		if r.Null() {
			k.skip()
			return append(b, 0)
		}
		return k.part(append(b, 1))
	case KeyBool:
		if r.Bool() {
			return append(b, 1)
		}
		return append(b, 0)
	case KeyInt:
		return AppendIntKey(b, r.Int())
	case KeyFloat:
		return AppendFloatKey(b, r.Float())
	case KeyDecimal:
		return appendSized(b, DecimalKeyText(r.Decimal()))
	case KeyText:
		return appendSized(b, r.raw())
	case KeyDate:
		return AppendIntKey(b, int64(r.Date().day))
	case KeyTime:
		return AppendIntKey(b, r.Time().ns)
	case KeyDateTime:
		dt := r.DateTime()
		return AppendInstantKey(b, dt.sec, uint32(dt.nsec))
	case KeyDuration:
		sec, nsec := spanParts(r.Duration())
		return AppendInstantKey(b, sec, nsec)
	case KeyBytes:
		v := r.Bytes()
		return append(binary.AppendUvarint(b, uint64(len(v))), v...)
	case KeyArray:
		at := k.i
		var elems []byte
		n := 0
		r.Begin('[')
		for ; r.Next(n, ']'); n++ {
			k.i = at
			elems = k.part(elems)
		}
		if n == 0 {
			k.skip()
		}
		return append(binary.AppendUvarint(b, uint64(n)), elems...)
	case KeyStruct:
		r.Begin('{')
		for n := 0; r.Next(n, '}') && k.member(); n++ {
			b = k.part(b)
		}
		if k.letter() != KeyEnd {
			k.fault = errors.New("a struct of the JSON text has other members than its key descriptor")
		}
		return b
	case KeyDict:
		return k.entries(b)
	case KeyRaw:
		return appendSized(b, k.raw())
	default:
		k.fault = fmt.Errorf("the key descriptor holds the unknown letter %q", c)
		r.Skip()
		return b
	}
}

// member reads the name of a member with its colon and reports whether the text had one.
func (k *keyer) member() bool {
	r := &k.r
	if r.peek() != '"' {
		r.fail("the JSON text is malformed")
		return false
	}
	r.skipString()
	if r.peek() != ':' {
		r.fail("the JSON text is malformed")
		return false
	}
	r.i++
	return true
}

// entries appends the entries of a dictionary in the byte order of the keys of their keys.
func (k *keyer) entries(b []byte) []byte {
	r := &k.r
	at := k.i
	var all []byte
	var ends []int
	r.Begin('[')
	n := 0
	for ; r.Next(n, ']'); n++ {
		k.i = at
		r.Begin('{')
		for m := 0; r.Next(m, '}') && k.member(); m++ {
			all = k.part(all)
		}
		ends = append(ends, len(all))
	}
	if n == 0 {
		k.skip()
		k.skip()
	}
	order := make([]int, n)
	entry := func(j int) []byte {
		start := 0
		if j > 0 {
			start = ends[j-1]
		}
		return all[start:ends[j]]
	}
	for j := range order {
		order[j] = j
	}
	slices.SortFunc(order, func(x, y int) int { return bytes.Compare(entry(x), entry(y)) })
	b = binary.AppendUvarint(b, uint64(n))
	for _, j := range order {
		b = append(b, entry(j)...)
	}
	return b
}

// appendSized appends a text after its length.
func appendSized(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

// AppendIntKey appends v so that the byte order of the keys is the order of the integers.
func AppendIntKey(b []byte, v int64) []byte {
	return binary.BigEndian.AppendUint64(b, uint64(v)^(1<<63))
}

// AppendInstantKey appends floor seconds and the nanoseconds above them, for a DateTime and a Duration.
func AppendInstantKey(b []byte, sec int64, nsec uint32) []byte {
	return binary.BigEndian.AppendUint32(AppendIntKey(b, sec), nsec)
}

// AppendFloatKey appends f with every NaN before every other value and the two zeros as one key.
func AppendFloatKey(b []byte, f float64) []byte {
	if f != f {
		return append(b, 0, 0, 0, 0, 0, 0, 0, 0)
	}
	if f == 0 {
		f = 0
	}
	bits := math.Float64bits(f)
	if bits>>63 == 1 {
		bits = ^bits
	} else {
		bits |= 1 << 63
	}
	return binary.BigEndian.AppendUint64(b, bits)
}

// spanParts returns the floor seconds of a Duration and the nanoseconds above them.
func spanParts(d Duration) (sec int64, nsec uint32) {
	neg, mag := nanos(d)
	secs, frac := newWordDivisor(nanosPerSecond).div128(mag)
	sec = int64(secs.lo)
	switch {
	case !neg:
	case frac == 0:
		sec = -sec
	default:
		sec, frac = -sec-1, nanosPerSecond-frac
	}
	return sec, uint32(frac)
}

// DecimalKeyText returns a text for a Decimal such that the byte order of the texts is the order of the Decimals.
func DecimalKeyText(d Decimal) string {
	coefficient := strings.TrimLeft(d.Coefficient(), "0")
	digits := strings.TrimRight(coefficient, "0")
	if digits == "" {
		return "O"
	}
	leading := len(coefficient) - 1 + int(d.Exponent())
	key := fmt.Sprintf("%07d", leading+1_000_000) + digits
	if !d.Negative() {
		return "P" + key
	}
	inverted := []byte(key)
	for i, c := range inverted {
		inverted[i] = '9' - (c - '0')
	}
	return "N" + string(inverted) + "~"
}
