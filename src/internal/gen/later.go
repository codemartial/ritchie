// This file finds whether an invocation may read an instance after a call that changes
// it, so that the response of the call carries the new state of the instance.
package gen

import (
	"slices"

	"ritchie.dev/internal/syntax"
)

// variable is a local, which is its declaration and its name.
type variable struct {
	decl syntax.Node
	name string
}

// use is a place in a routine that may read an instance, with the loops around it.
type use struct {
	at    syntax.Origin
	loops []syntax.Origin
}

// within reports whether one origin lies inside another.
func within(at, outer syntax.Origin) bool {
	return at.File == outer.File && outer.Start <= at.Start && at.End <= outer.End
}

// variables returns the local that an expression reads an instance from and the collections that a loop took it from.
func (e *emitter) variables(x syntax.Expr) []variable {
	var out []variable
	for {
		switch y := x.(type) {
		case *syntax.FieldRead:
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		case *syntax.Name:
			d := e.p.Local(y)
			if d == nil {
				return out
			}
			out = append(out, variable{d, y.Name})
			loop, ok := d.(*syntax.IterFor)
			if !ok {
				return out
			}
			x = loop.Source
		default:
			return out
		}
	}
}

// uses records the places of a routine that may read an instance of each local.
func (e *emitter) uses(fn *syntax.Func) {
	var loops []syntax.Origin
	record := func(at syntax.Origin, x syntax.Expr) {
		var around []syntax.Origin
		for _, l := range loops {
			if within(at, l) {
				around = append(around, l)
			}
		}
		for _, v := range e.variables(x) {
			e.later[v] = append(e.later[v], use{at, around})
		}
	}
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		var args []*syntax.Arg
		switch n := n.(type) {
		case *syntax.For, *syntax.CondFor, *syntax.IterFor:
			loops = append(loops, n.Where())
			return true
		case *syntax.MethodCall:
			if k := e.p.CalleeOf(n); k != nil && k.Func() != nil && e.reader(k.Func()) && !n.Message {
				record(n.Where(), n.Receiver)
			}
			args = n.Args
		case *syntax.Call:
			args = n.Args
		default:
			return true
		}
		k := e.p.CalleeOf(n.(syntax.Expr))
		if k == nil || k.Func() == nil || k.Remote() && !e.reader(k.Func()) {
			return true
		}
		for _, a := range args {
			if e.references(e.p.TypeOf(a.Value)) {
				record(n.Where(), a.Value)
			}
		}
		return true
	})
}

// readLater reports whether the invocation may read an instance of an expression after a call that receives it.
func (e *emitter) readLater(call syntax.Origin, x syntax.Expr) bool {
	vars := e.variables(x)
	fresh := func(loop syntax.Origin) bool {
		return slices.ContainsFunc(vars, func(v variable) bool { return within(v.decl.Where(), loop) })
	}
	return slices.ContainsFunc(vars, func(v variable) bool {
		return slices.ContainsFunc(e.later[v], func(u use) bool {
			return u.at.File == call.File && u.at.Start >= call.End ||
				slices.ContainsFunc(u.loops, func(l syntax.Origin) bool { return within(call, l) && !fresh(l) })
		})
	})
}
