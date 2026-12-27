// This file records the resolved form of each built-in call, which every stage after
// the typer reads in place of deriving it from the types of the arguments.
package check

import (
	"slices"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/syntax"
)

// ConversionKind is what a built-in call does to one argument before its function takes it.
type ConversionKind uint8

const (
	Unconverted ConversionKind = iota
	Widening
	KeyProjection
	Display
	Address
)

// Conversion is the conversion of one argument of the type From.
type Conversion struct {
	Kind     ConversionKind
	From, To syntax.Type
}

// Operation is the resolved form of one built-in call.
type Operation struct {
	Row       *builtin.Row
	Bindings  map[string]syntax.Type
	Variant   builtin.Variant
	Arguments []Conversion
}

// Input returns the type that the signature of the row gives an argument, where the last parameter of a row can repeat.
func (o *Operation) Input(i int) syntax.Type {
	if len(o.Row.Inputs) == 0 {
		return nil
	}
	return o.Row.Inputs[min(i, len(o.Row.Inputs)-1)]
}

// Stores reports whether the in-place function of the row puts an argument into the collection that it changes.
func (o *Operation) Stores(i int) bool {
	_, letter := builtin.Letter(o.Input(i))
	return letter && o.Row.InPlace != nil && slices.Contains(o.Row.InPlaceExtra, builtin.Clone)
}

// Element returns the type of the values that the collection of the call holds.
func (o *Operation) Element() syntax.Type {
	if v := o.Bindings["V"]; v != nil {
		return v
	}
	return o.Bindings["T"]
}

// resolved returns the operation of a row selected for argument types under its letters and array forms.
func (c *checker) resolved(row *builtin.Row, bind map[string]syntax.Type, types []syntax.Type) *Operation {
	op := &Operation{Row: row, Bindings: map[string]syntax.Type{}, Arguments: make([]Conversion, len(types))}
	for letter, t := range bind {
		if len(letter) == 1 {
			op.Bindings[letter] = t
		}
	}
	if elem := op.Element(); elem != nil {
		op.Variant = row.Select(c.p.Copy(elem), order(elem))
	}
	formatting := slices.Contains(row.Extra, builtin.Formatting)
	for i, t := range types {
		c := Conversion{From: t}
		param := row.Inputs[min(i, len(row.Inputs)-1)]
		letter, isLetter := builtin.Letter(param)
		to := instantiate(param, bind, t)
		switch {
		case i == 0 && row.Ref:
			c.Kind = Address
		case isLetter && formatting:
			c.Kind = Display
		case letter == "K":
			c.Kind, c.To = KeyProjection, to
		case !Same(t, to):
			c.Kind, c.To = Widening, to
		}
		op.Arguments[i] = c
	}
	return op
}

// indexed returns the operation of an index operator on an array or a dictionary.
func (c *checker) indexed(name string, container syntax.Type, rest ...syntax.Type) *Operation {
	rows := builtin.Lookup(builtin.Operator, name)
	types := append([]syntax.Type{container}, rest...)
	switch t := container.(type) {
	case *syntax.Array:
		return c.resolved(rows[0], map[string]syntax.Type{"T": t.Elem, "[N": t}, types)
	case *syntax.Dict:
		return c.resolved(rows[1], map[string]syntax.Type{"K": t.Key, "V": t.Value}, types)
	}
	return nil
}
