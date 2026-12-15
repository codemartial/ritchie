// This file finds, in a checked source program, the types and built-in calls that the
// backend does not map, by the same predicates that generation uses, the forms of views
// and queries, which the backend does not emit, and the uses of an entity that the
// backend does not emit.
package gen

import (
	"fmt"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// Limits returns a source diagnostic for each type without a Go type and each built-in call without an rlr function in a checked source program, at the first construct that uses it, for each declaration and each expression of a view or a query, which the lowering passes through and the backend does not emit, for each field of an entity that is reached through another expression than an instance of the transaction of its method, and for each use of such an instance that the backend does not emit.
func Limits(p *check.Program) []diagnostics.Record {
	e := &emitter{p: p, t: p.Table, decoding: map[*resolve.Entry]bool{}}
	seen := map[string]bool{}
	var out []diagnostics.Record
	typ := func(n syntax.Node, t syntax.Type) {
		if t == nil || seen[syntax.Print(t)] || e.service(t) || e.archetype(t) {
			return
		}
		seen[syntax.Print(t)] = true
		before := len(e.diags)
		e.at = n
		e.goType(e.under(t))
		if len(e.diags) > before {
			e.diags = e.diags[:before]
			o := n.Where()
			out = append(out, o.File.Record(diagnostics.UnsupportedSyntax, o.Start, o.End, fmt.Sprintf("the type %s is not supported", syntax.Print(t))))
		}
	}
	row := func(x syntax.Expr) {
		op := p.Operation(x)
		if op == nil {
			return
		}
		if name, _ := e.rowFunction(op); name == "" {
			o := x.Where()
			out = append(out, o.File.Record(diagnostics.UnsupportedSyntax, o.Start, o.End, fmt.Sprintf("%s is not supported for arguments of these types", diagnostics.Code(op.Row.Name))))
		}
	}
	report := func(n syntax.Node, message string) {
		o := n.Where()
		out = append(out, o.File.Record(diagnostics.UnsupportedSyntax, o.Start, o.End, message))
	}
	for _, f := range p.Files {
		syntax.Inspect(f, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.Call:
				row(n)
			case *syntax.MethodCall:
				row(n)
			case *syntax.FieldRead:
				if !p.Instance(n.X) && e.entityField(p.TypeOf(n.X), n.Name) {
					report(n, "a field of an entity is supported through self and through a participant of the method alone")
				}
			case *syntax.Func:
				if en := e.t.Of(n); en != nil && en.Routine == resolve.EntityMethod && n.Body != nil {
					e.transactionLimits(n, report)
				}
			}
			if x, ok := n.(syntax.Expr); ok {
				typ(n, p.TypeOf(x))
				for _, t := range p.Results(x) {
					typ(n, t)
				}
			}
			if t := p.LocalType(n); t != nil {
				typ(n, t)
			}
			if w, ok := n.(syntax.Type); ok {
				typ(n, p.Table.Type(w))
			}
			return true
		})
	}
	diagnostics.Sort(out)
	return out
}

// transactionLimits reports the parameters of an entity method and the uses of the instances of its transaction that the backend does not emit, where an array of participants is emitted as the source of a loop and as the operand of an index, of count, and of a call in the transaction.
func (e *emitter) transactionLimits(m *syntax.Func, report func(syntax.Node, string)) {
	p := e.p
	for _, param := range m.Params {
		if !p.Participant(param) && e.references(e.t.Type(param.Type)) {
			report(param, "an entity method takes instances of its own type as an entity or an array of entities, and the identifier of any other instance")
		}
	}
	whole := map[syntax.Expr]bool{}
	target := func(t syntax.Expr) {
		if p.Instance(t) || p.Instances(t) {
			if _, element := t.(*syntax.IndexRead); !element {
				report(t, "an assignment to self or to a participant is not supported in a method of an entity")
			}
		}
		if ix, ok := t.(*syntax.IndexRead); ok && p.Instances(ix.X) {
			report(t, "an assignment to an element of an array of participants is not supported")
		}
	}
	joined := func(call syntax.Expr, args []*syntax.Arg) {
		k := p.CalleeOf(call)
		if k == nil || k.Func() == nil || k.Remote() || k.Kind() != syntax.EntityMethod {
			return
		}
		for i, a := range argValues(args) {
			if i >= len(k.Func().Params) || !p.Participant(k.Func().Params[i]) {
				continue
			}
			_, array := e.t.Type(k.Func().Params[i].Type).(*syntax.Array)
			switch {
			case array && p.Instances(a):
				whole[a] = true
			case !array && p.Instance(a):
			default:
				report(a, "the argument of a participant of a method that executes in the transaction of its caller is self, a participant, or an array of participants that the caller received")
			}
		}
	}
	syntax.Inspect(m.Body, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Closure:
			syntax.Inspect(n, func(inner syntax.Node) bool {
				if x, ok := inner.(*syntax.Name); ok && (p.Instance(x) || p.Instances(x)) {
					report(x, "a participant is not supported in a closure")
				}
				return true
			})
			return false
		case *syntax.Store:
			for _, t := range n.Targets {
				target(t)
			}
		case *syntax.CompoundStore:
			target(n.Target)
		case *syntax.IterFor:
			whole[n.Source] = true
		case *syntax.IndexRead:
			whole[n.X] = true
		case *syntax.Call:
			if op := p.Operation(n); op != nil && op.Row.Name == "count" && len(n.Args) == 1 {
				whole[n.Args[0].Value] = true
			}
			joined(n, n.Args)
		case *syntax.MethodCall:
			joined(n, n.Args)
		case *syntax.Name:
			if p.Instances(n) && !whole[n] {
				report(n, "an array of participants is supported as the source of a loop, with an index, as the argument of count, and as the argument of a method of its entity")
			}
		}
		return true
	})
}

// references reports whether a type holds an entity.
func (e *emitter) references(t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.Named:
		return e.entityOf(t) != nil
	case *syntax.Array:
		return e.references(t.Elem)
	case *syntax.Nullable:
		return e.references(t.Elem)
	case *syntax.Dict:
		return e.references(t.Key) || e.references(t.Value)
	}
	return false
}

// entityField reports whether a name is a declared field of the entity type that a type is.
func (e *emitter) entityField(t syntax.Type, name string) bool {
	en := e.entityOf(t)
	if en == nil {
		return false
	}
	for _, f := range resolve.FieldsOf(en.Decl) {
		if f.Name == name {
			return true
		}
	}
	return false
}

// service reports whether a type names a service, which a program uses only as the receiver of a remote call and which has no Go value.
func (e *emitter) service(t syntax.Type) bool {
	en := e.entry(t)
	return en != nil && en.Kind == resolve.ServiceKind
}

// archetype reports whether a type names an entity, the identity of an entity, or a view, whose declaration is the construct that the limits report.
func (e *emitter) archetype(t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.Named:
		en := e.entry(t)
		return en != nil && (en.Kind == resolve.EntityKind || en.Kind == resolve.ViewKind)
	case *syntax.Array:
		return e.archetype(t.Elem)
	case *syntax.Nullable:
		return e.archetype(t.Elem)
	case *syntax.Dict:
		return e.archetype(t.Key) || e.archetype(t.Value)
	}
	return false
}

// under returns a canonical type with each distinct type replaced by its representation, which is the type that the lowering leaves for generation.
func (e *emitter) under(t syntax.Type) syntax.Type {
	switch t := t.(type) {
	case *syntax.Named:
		if en := e.entry(t); en != nil && en.Kind == resolve.DistinctKind {
			return e.under(e.t.Type(en.Decl.(*syntax.Distinct).Repr))
		}
	case *syntax.Array:
		return &syntax.Array{Origin: t.Origin, Elem: e.under(t.Elem), Length: t.Length}
	case *syntax.Dict:
		return &syntax.Dict{Origin: t.Origin, Key: e.under(t.Key), Value: e.under(t.Value)}
	case *syntax.Nullable:
		return &syntax.Nullable{Origin: t.Origin, Elem: e.under(t.Elem)}
	}
	return t
}
