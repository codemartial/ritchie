// This file derives the copy class and the order class of a type from the capability
// table of the built-ins and from the parts of a declared type.
package check

import (
	"slices"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// structOf returns the declaration of a struct type, of an event, whose values are structs, or of a view.
func (p *Program) structOf(t syntax.Type) *resolve.Entry {
	n, ok := t.(*syntax.Named)
	if !ok {
		return nil
	}
	if e := p.Table.Lookup(n.Module, n.Name); e != nil && e.Decl != nil && (e.Kind == resolve.StructKind || e.Kind == resolve.ViewKind || e.Kind == resolve.EventKind) {
		return e
	}
	return nil
}

// Fields returns the fields of a declared type.
func (p *Program) Fields(e *resolve.Entry) []*syntax.Field {
	if e.Kind == resolve.ViewKind {
		return p.columns[e]
	}
	return resolve.FieldsOf(e.Decl)
}

// Recursive reports whether a type is a struct that contains itself through its fields and nullables.
func (p *Program) Recursive(t syntax.Type) bool {
	e := p.structOf(t)
	if e == nil || e.Kind == resolve.ViewKind {
		return false
	}
	r, ok := p.cyclic[e]
	if !ok {
		r = p.contains(e, e.Decl, map[syntax.Node]bool{})
		p.cyclic[e] = r
	}
	return r
}

// Settle derives the facts that Recursive, Creates, and Loads otherwise derive on demand.
func (p *Program) Settle() {
	for _, f := range p.Files {
		for _, d := range f.Decls {
			if fn, ok := d.(*syntax.Func); ok {
				p.extentOf(fn)
			}
		}
	}
	for _, e := range p.Table.Types() {
		p.Recursive(e)
	}
	p.mutators = p.receiverChanges()
}

// contains reports whether a declaration holds a value of a struct type by value, through its fields and nullables.
func (p *Program) contains(target *resolve.Entry, decl syntax.Node, seen map[syntax.Node]bool) bool {
	if seen[decl] {
		return false
	}
	seen[decl] = true
	for _, f := range resolve.FieldsOf(decl) {
		t := p.Table.Type(f.Type)
		if n, ok := t.(*syntax.Nullable); ok {
			t = n.Elem
		}
		if e := p.structOf(t); e != nil && e.Kind == resolve.StructKind && (e == target || p.contains(target, e.Decl, seen)) {
			return true
		}
	}
	return false
}

// Copy returns the copy class of a type.
func (p *Program) Copy(t syntax.Type) builtin.Copy {
	return p.copy(t, map[*resolve.Entry]bool{})
}

// comparable reports whether == applies to values of a type.
func (p *Program) comparable(t syntax.Type) bool { return p.compares(t, map[*resolve.Entry]bool{}) }

// compares reports whether a type holds no function or runtime value, visiting each struct and error type once.
func (p *Program) compares(t syntax.Type, seen map[*resolve.Entry]bool) bool {
	switch t := t.(type) {
	case *syntax.Named:
		if t.Module == "r" {
			return false
		}
		e := p.Table.Lookup(t.Module, t.Name)
		if e == nil || e.Kind != resolve.StructKind && !isError(t) || seen[e] {
			return true
		}
		seen[e] = true
		return !slices.ContainsFunc(p.Fields(e), func(f *syntax.Field) bool { return !p.compares(p.Table.Type(f.Type), seen) })
	case *syntax.Array:
		return p.compares(t.Elem, seen)
	case *syntax.Dict:
		return p.compares(t.Value, seen)
	case *syntax.Nullable:
		return p.compares(t.Elem, seen)
	}
	return false
}

// copy returns the copy class of a type, visiting each struct once.
func (p *Program) copy(t syntax.Type, seen map[*resolve.Entry]bool) builtin.Copy {
	if c, ok := builtin.Of(t); ok {
		return c.Copy
	}
	switch t := t.(type) {
	case *syntax.Array, *syntax.Dict:
		return builtin.Deep
	case *syntax.Nullable:
		if p.Recursive(t.Elem) {
			return builtin.Deep
		}
		return p.copy(t.Elem, seen)
	case *syntax.Named:
		if e := p.structOf(t); e != nil && !seen[e] {
			seen[e] = true
			for _, f := range p.Fields(e) {
				if p.copy(p.Table.Type(f.Type), seen) == builtin.Deep {
					return builtin.Deep
				}
			}
		}
	}
	return builtin.Flat
}

// order returns the order class of a type, which only the capability table gives.
func order(t syntax.Type) builtin.Order {
	c, _ := builtin.Of(t)
	return c.Order
}
