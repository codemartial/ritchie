// This file defines the SQL functions that the statement of a query calls for
// the values that SQLite does not compute as Ritchie does: the key of a value,
// integer, Float, and Decimal arithmetic and aggregates, text tests, and time buckets.
package view

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"strconv"
	"strings"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

func init() {
	scalars := []struct {
		name  string
		arity int32
		f     func([]any) (any, error)
	}{
		{"ritchie_key", 2, key},
		{"ritchie_dec", 3, decimalArithmetic},
		{"ritchie_int", 4, intArithmetic},
		{"ritchie_f", 1, float},
		{"ritchie_flt", 3, floatArithmetic},
		{"ritchie_fjson", 2, floatJSON},
		{"ritchie_text", 3, textTest},
		{"ritchie_bucket", 3, bucket},
		{"ritchie_case", 2, letterCase},
	}
	for _, s := range scalars {
		if err := store.DefineScalar(s.name, s.arity, s.f); err != nil {
			panic(err)
		}
	}
	for _, op := range []string{"sum", "avg", "min", "max"} {
		err := store.DefineAggregate("ritchie_d"+op, func() store.Fold { return &decimalFold{op: op} })
		if err != nil {
			panic(err)
		}
	}
	for name, r := range intRanges {
		err := store.DefineAggregate("ritchie_isum_"+strings.ToLower(name), func() store.Fold { return &intSum{bounds: r} })
		if err != nil {
			panic(err)
		}
	}
}

const (
	zeroDivision = "ritchie fault: division by zero"
	outOfRange   = "ritchie fault: result out of range"
)

// bounds is the range of an integer type.
type bounds struct{ min, max int64 }

var intRanges = map[string]bounds{
	"Int8": {math.MinInt8, math.MaxInt8}, "Int16": {math.MinInt16, math.MaxInt16}, "Int32": {math.MinInt32, math.MaxInt32},
	"Int64": {math.MinInt64, math.MaxInt64}, "Byte": {0, math.MaxUint8},
}

// key returns the key of the value of a JSON text under a key descriptor, and NULL for an absent text.
func key(args []any) (any, error) {
	desc, _ := args[0].(string)
	text, ok := args[1].(string)
	if !ok {
		return nil, nil
	}
	return rlr.Key(desc, text)
}

// floatOf returns the Float of an argument, where a NaN and an absent value are both absent.
func floatOf(arg any) (float64, bool, error) {
	switch v := arg.(type) {
	case nil:
		return 0, false, nil
	case int64:
		return float64(v), true, nil
	case float64:
		return v, v == v, nil
	case string:
		f, ok := rlr.NonFinite(v)
		if !ok {
			return 0, false, fmt.Errorf("the text %q is not a Float", v)
		}
		return f, f == f, nil
	}
	return 0, false, fmt.Errorf("a %T is not a Float", arg)
}

// float returns the number of a stored Float, and NULL for a NaN.
func float(args []any) (any, error) {
	f, present, err := floatOf(args[0])
	if err != nil || !present {
		return nil, err
	}
	return f, nil
}

// floatArithmetic applies an arithmetic operator to two Floats, and returns NULL for a NaN.
func floatArithmetic(args []any) (any, error) {
	op, _ := args[0].(string)
	a, left, err := floatOf(args[1])
	if err != nil {
		return nil, err
	}
	b, right, err := floatOf(args[2])
	if err != nil || !left || !right {
		return nil, err
	}
	var out float64
	switch op {
	case "+":
		out = a + b
	case "-":
		out = a - b
	case "*":
		out = a * b
	case "/":
		out = a / b
	case "%":
		out = math.Mod(a, b)
	default:
		return nil, fmt.Errorf("the operator %q is not Float arithmetic", op)
	}
	if out != out {
		return nil, nil
	}
	return out, nil
}

// floatJSON returns the JSON text of a computed Float, whose absent value is a NaN unless the second argument is 1.
func floatJSON(args []any) (any, error) {
	f, present, err := floatOf(args[0])
	switch {
	case err != nil:
		return nil, err
	case !present && args[1] == int64(1):
		return "null", nil
	case !present:
		f = math.NaN()
	}
	text, err := rlr.AppendFloat(nil, f)
	return string(text), err
}

// intArithmetic applies an operator to two integers of a type and fails for a zero divisor or a result out of range.
func intArithmetic(args []any) (any, error) {
	op, _ := args[0].(string)
	name, _ := args[1].(string)
	r, known := intRanges[name]
	a, left := args[2].(int64)
	b, right := args[3].(int64)
	switch {
	case !known:
		return nil, fmt.Errorf("%q is not an integer type", name)
	case !left || !right:
		return nil, nil
	}
	var out int64
	fits := true
	switch op {
	case "+":
		out = a + b
		fits = (out > a) == (b > 0)
	case "-":
		out = a - b
		fits = (out < a) == (b > 0)
	case "*":
		hi, lo := bits.Mul64(magnitude(a), magnitude(b))
		negative := (a < 0) != (b < 0)
		fits = hi == 0 && (lo <= math.MaxInt64 || negative && lo == 1<<63)
		out = a * b
	case "/", "%":
		if b == 0 {
			return nil, errors.New(zeroDivision)
		}
		if a == math.MinInt64 && b == -1 {
			if op == "/" {
				return nil, errors.New(outOfRange)
			}
			return int64(0), nil
		}
		if out = a / b; op == "%" {
			out = a % b
		}
	default:
		return nil, fmt.Errorf("the operator %q is not integer arithmetic", op)
	}
	if !fits || out < r.min || out > r.max {
		return nil, errors.New(outOfRange)
	}
	return out, nil
}

// magnitude returns the absolute value of n.
func magnitude(n int64) uint64 {
	if n < 0 {
		return -uint64(n)
	}
	return uint64(n)
}

// intSum is one evaluation of the sum of the present integers of a group within the range of a type.
type intSum struct {
	bounds
	sum int64
}

// Step adds one value of the group to the sum.
func (s *intSum) Step(args []any) error {
	v, present := args[0].(int64)
	if !present {
		return nil
	}
	sum := s.sum + v
	if (sum > s.sum) != (v > 0) || sum < s.min || sum > s.max {
		return errors.New(outOfRange)
	}
	s.sum = sum
	return nil
}

// Final returns the sum.
func (s *intSum) Final() (any, error) { return s.sum, nil }

// textTest reports as 1 or 0 whether a String value starts with, ends with, or contains a part.
func textTest(args []any) (any, error) {
	op, _ := args[0].(string)
	value, present := args[1].(string)
	part, given := args[2].(string)
	if !present || !given {
		return nil, nil
	}
	holds := false
	switch op {
	case "startsWith":
		holds = strings.HasPrefix(value, part)
	case "endsWith":
		holds = strings.HasSuffix(value, part)
	case "contains":
		holds = strings.Contains(value, part)
	default:
		return nil, fmt.Errorf("%q is not a text test", op)
	}
	if holds {
		return int64(1), nil
	}
	return int64(0), nil
}

// letterCase returns a String value in lower case or in upper case, and no value for an absent one.
func letterCase(args []any) (any, error) {
	text, ok := args[1].(string)
	if !ok {
		return nil, nil
	}
	fold := rlr.ToLower
	if args[0] == "toUpper" {
		fold = rlr.ToUpper
	}
	out, fault := fold(text)
	if fault != rlr.NoFault {
		return nil, errors.New("the case mapping of a String value failed")
	}
	return out, nil
}

// decimalOf returns the Decimal of an argument of a function call.
func decimalOf(arg any) (d rlr.Decimal, present bool, err error) {
	switch v := arg.(type) {
	case nil:
		return d, false, nil
	case int64:
		return rlr.DecimalFromInt(v), true, nil
	case string:
		d, fault := rlr.ReadDecimal(v)
		if fault != rlr.NoFault {
			return d, false, fmt.Errorf("the text %q is not a Decimal", v)
		}
		return d, true, nil
	}
	return d, false, fmt.Errorf("a %T is not a Decimal", arg)
}

// decimalArithmetic applies an arithmetic operator to two Decimals and returns the external text of the result.
func decimalArithmetic(args []any) (any, error) {
	op, _ := args[0].(string)
	a, left, err := decimalOf(args[1])
	if err != nil {
		return nil, err
	}
	b, right, err := decimalOf(args[2])
	if err != nil || !left || !right {
		return nil, err
	}
	if (op == "/" || op == "%") && rlr.CompareDecimal(b, rlr.DecimalFromInt(0)) == 0 {
		return nil, errors.New(zeroDivision)
	}
	var out rlr.Decimal
	var fault rlr.Fault
	switch op {
	case "+":
		out, fault = rlr.AddDecimal(a, b)
	case "-":
		out, fault = rlr.SubDecimal(a, b)
	case "*":
		out, fault = rlr.MulDecimal(a, b)
	case "/":
		out, fault = rlr.DivDecimal(a, b)
	case "%":
		out, fault = rlr.RemDecimal(a, b)
	default:
		return nil, fmt.Errorf("the operator %q is not Decimal arithmetic", op)
	}
	if fault != rlr.NoFault {
		return nil, errors.New(outOfRange)
	}
	return rlr.DecimalText(out), nil
}

// decimalFold is one evaluation of a Decimal aggregate over the present values of a group.
type decimalFold struct {
	op    string
	value rlr.Decimal
	count int64
}

// Step folds one value of the group into the aggregate.
func (f *decimalFold) Step(args []any) error {
	d, present, err := decimalOf(args[0])
	if err != nil || !present {
		return err
	}
	f.count++
	switch {
	case f.count == 1:
		f.value = d
	case f.op == "min":
		f.value = rlr.MinDecimal(f.value, d)
	case f.op == "max":
		f.value = rlr.MaxDecimal(f.value, d)
	default:
		sum, fault := rlr.AddDecimal(f.value, d)
		if fault != rlr.NoFault {
			return errors.New(outOfRange)
		}
		f.value = sum
	}
	return nil
}

// Final returns the external text of the aggregate.
func (f *decimalFold) Final() (any, error) {
	switch {
	case f.count == 0 && f.op == "sum":
		return "0", nil
	case f.count == 0:
		return nil, nil
	case f.op == "avg":
		avg, fault := rlr.DivDecimal(f.value, rlr.DecimalFromInt(f.count))
		if fault != rlr.NoFault {
			return nil, errors.New(outOfRange)
		}
		return rlr.DecimalText(avg), nil
	}
	return rlr.DecimalText(f.value), nil
}

const (
	nanosPerSecond = 1_000_000_000
	secondsPerDay  = 86_400
)

// floor returns the largest multiple of step that is not above n.
func floor(n, step int64) int64 {
	r := n % step
	if r < 0 {
		r += step
	}
	return n - r
}

// bucket returns the start of the interval that holds a temporal value.
func bucket(args []any) (any, error) {
	text, present := args[0].(string)
	if !present {
		return nil, nil
	}
	stepText, _ := args[1].(string)
	step, err := rlr.ReadDuration(stepText)
	if err != nil {
		return nil, err
	}
	seconds, nanos := step.Payload()/nanosPerSecond, step.Payload()%nanosPerSecond
	if step.Coarse() {
		seconds, nanos = step.Payload()/1000, step.Payload()%1000*1_000_000
	}
	if seconds < 0 || nanos < 0 || seconds == 0 && nanos == 0 {
		return nil, errors.New("the step of a time bucket is a positive Duration")
	}
	kind, _ := args[2].(string)
	switch kind {
	case "Date":
		d, err := rlr.ReadDate(text)
		if err != nil {
			return nil, err
		}
		if seconds%secondsPerDay != 0 || nanos != 0 {
			return nil, errors.New("the step of a time bucket over a Date is a whole number of days")
		}
		return rlr.DateText(rlr.DateFromDays(floor(d.Days(), seconds/secondsPerDay))), nil
	case "DateTime":
		dt, _, err := rlr.ReadDateTime(text)
		if err != nil {
			return nil, err
		}
		sec, nsec := dt.Unix()
		if nanos == 0 {
			return rlr.DateTimeText(rlr.DateTimeFromParts(floor(sec, seconds), 0, 0)), nil
		}
		second := big.NewInt(nanosPerSecond)
		at := new(big.Int).Mul(big.NewInt(sec), second)
		at.Add(at, big.NewInt(nsec))
		step := big.NewInt(seconds*nanosPerSecond + nanos)
		at.Sub(at, new(big.Int).Mod(at, step))
		whole, part := new(big.Int).DivMod(at, second, new(big.Int))
		return rlr.DateTimeText(rlr.DateTimeFromParts(whole.Int64(), part.Int64(), 0)), nil
	case "Time":
		t, err := rlr.ReadTime(text)
		if err != nil {
			return nil, err
		}
		if seconds >= secondsPerDay {
			return nil, errors.New("the step of a time bucket over a Time is shorter than one day")
		}
		return rlr.TimeText(rlr.TimeFromNanos(floor(t.Nanos(), seconds*nanosPerSecond+nanos))), nil
	}
	return nil, errors.New("a time bucket has a Date, DateTime, or Time value, and the type is " + strconv.Quote(kind))
}
