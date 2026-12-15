// This file defines the SQL functions that the statement of a query calls for
// the values that SQLite does not compute as Ritchie does: Decimal arithmetic,
// ordering, and aggregates, and time buckets.
package view

import (
	"errors"
	"fmt"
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
		{"ritchie_dkey", 1, decimalKey},
		{"ritchie_dec", 3, decimalArithmetic},
		{"ritchie_bucket", 3, bucket},
		{"ritchie_nonzero", 1, nonzero},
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
}

// letterCase returns a String value in lower case or in upper case, by the function of Ritchie that its first argument states, and no value for an absent one.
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

// decimalOf returns the Decimal of an argument of a function call, which is the external text of a Decimal or an integer, and reports whether the argument is present.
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

// decimalKey returns a text for a Decimal such that the keys of two Decimals compare bytewise as the Decimals compare, and two Decimals of one numeric value have one key.
func decimalKey(args []any) (any, error) {
	d, present, err := decimalOf(args[0])
	if err != nil || !present {
		return nil, err
	}
	digits := strings.TrimRight(strings.TrimLeft(d.Coefficient(), "0"), "0")
	if digits == "" {
		return "O", nil
	}
	leading := len(strings.TrimLeft(d.Coefficient(), "0")) - 1 + int(d.Exponent())
	key := fmt.Sprintf("%07d", leading+1_000_000) + digits
	if !d.Negative() {
		return "P" + key, nil
	}
	inverted := []byte(key)
	for i, b := range inverted {
		inverted[i] = '9' - (b - '0')
	}
	return "N" + string(inverted) + "~", nil
}

// decimalArithmetic applies an arithmetic operator to two Decimals and returns the external text of the result, or no value when an operand is absent or a divisor is zero, and every other fault of the operation fails the statement.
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
		return nil, nil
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
		return nil, fmt.Errorf("the Decimal arithmetic %s %s %s faults", rlr.DecimalText(a), op, rlr.DecimalText(b))
	}
	return rlr.DecimalText(out), nil
}

const zeroDivisor = "a constant divisor of a query is zero"

// nonzero returns its argument, which is a divisor that a constant gives, and fails the statement when the argument is zero, with the text by which the call of the query raises Rejected!.
func nonzero(args []any) (any, error) {
	isZero := false
	switch v := args[0].(type) {
	case int64:
		isZero = v == 0
	case float64:
		isZero = v == 0
	case string:
		d, _, err := decimalOf(v)
		if err != nil {
			return nil, err
		}
		isZero = rlr.CompareDecimal(d, rlr.DecimalFromInt(0)) == 0
	}
	if isZero {
		return nil, errors.New(zeroDivisor)
	}
	return args[0], nil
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
			return errors.New("the sum of a Decimal aggregate is beyond the range of a Decimal")
		}
		f.value = sum
	}
	return nil
}

// Final returns the external text of the aggregate: a sum over no value is zero, and every other aggregate over no value is absent.
func (f *decimalFold) Final() (any, error) {
	switch {
	case f.count == 0 && f.op == "sum":
		return "0", nil
	case f.count == 0:
		return nil, nil
	case f.op == "avg":
		avg, fault := rlr.DivDecimal(f.value, rlr.DecimalFromInt(f.count))
		if fault != rlr.NoFault {
			return nil, errors.New("the average of a Decimal aggregate is beyond the range of a Decimal")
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

// bucket returns the start of the interval that holds a temporal value, where the intervals have the length of a step and are aligned to the epoch of the type, which is 1970-01-01 for a Date, that day at 00:00:00 UTC for a DateTime, and midnight for a Time, where the arguments are the external text of the value, the external text of the step, and the name of the type, and the start of a DateTime interval has the offset zero.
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
		if nanos != 0 {
			return nil, errors.New("the step of a time bucket over a DateTime is a whole number of seconds")
		}
		sec, _ := dt.Unix()
		return rlr.DateTimeText(rlr.DateTimeFromParts(floor(sec, seconds), 0, 0)), nil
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
