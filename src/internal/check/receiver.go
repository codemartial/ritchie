// This file finds the struct methods that can change their receiver, which decides
// whether a call on a field of an entity instance counts as a store to that field.
package check

import (
	"slices"

	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// onSelf reports whether a path of fields and elements starts at self.
func onSelf(x syntax.Expr) bool {
	for {
		switch y := x.(type) {
		case *syntax.Self:
			return true
		case *syntax.FieldRead:
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		default:
			return false
		}
	}
}

// receiverChanges returns the struct methods that can change their receiver, by a store, a built-in, or a method call.
func (p *Program) receiverChanges() map[*syntax.Func]bool {
	out := map[*syntax.Func]bool{}
	calls := map[*syntax.Func][]*syntax.Func{}
	for _, f := range p.Files {
		for _, d := range f.Decls {
			fn, ok := d.(*syntax.Func)
			if e := p.Table.Of(d); !ok || fn.Body == nil || e == nil || e.Routine != resolve.StructMethod {
				continue
			}
			syntax.Inspect(fn.Body, func(n syntax.Node) bool {
				switch n := n.(type) {
				case *syntax.Store:
					out[fn] = out[fn] || slices.ContainsFunc(n.Targets, onSelf)
				case *syntax.CompoundStore:
					out[fn] = out[fn] || onSelf(n.Target)
				case *syntax.MethodCall:
					k := p.callees[n]
					out[fn] = out[fn] || k != nil && k.op != nil && k.op.Row.Ref && onSelf(n.Receiver)
					if k != nil && k.kind == syntax.StructMethod && k.fn != nil && onSelf(n.Receiver) {
						calls[k.fn] = append(calls[k.fn], fn)
					}
				}
				return true
			})
		}
	}
	var spread func(fn *syntax.Func)
	spread = func(fn *syntax.Func) {
		for _, caller := range calls[fn] {
			if !out[caller] {
				out[caller] = true
				spread(caller)
			}
		}
	}
	for fn, changes := range out {
		if changes {
			spread(fn)
		}
	}
	return out
}

// Mutator reports whether a struct method can change its receiver, which Settle derives.
func (p *Program) Mutator(fn *syntax.Func) bool { return p.mutators[fn] }
