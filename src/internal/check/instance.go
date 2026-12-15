// This file describes the instances of the transaction of an entity method: self
// and the participants, which are the parameters whose type is the entity of the
// method or an array of it. It finds the expressions that denote an instance,
// the lifecycle transitions, whether a method ends with a commit, and the fields
// that a method reads, which the commit compares after a conflict.
package check

import (
	"slices"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

const InvariantMethod = resolve.InvariantMethod

// Transition returns the lifecycle state that a built-in transition of an instance moves it to, or zero for any other name.
func Transition(name string) int {
	switch name {
	case "freeze":
		return 1
	case "archive":
		return 2
	}
	return 0
}

// participant records a parameter of an entity method whose type is the entity of the method or an array of it.
func (c *checker) participant(p *syntax.Param, t syntax.Type, owner *resolve.Entry) {
	if a, ok := t.(*syntax.Array); ok && a.Length == nil {
		t = a.Elem
	}
	if n, ok := t.(*syntax.Named); ok && owner != nil && owner.Kind == resolve.EntityKind && c.p.Table.Lookup(n.Module, n.Name) == owner {
		c.p.parts[p] = true
	}
}

// entityMethod reports a method of an entity that declares the name of a lifecycle transition, and an invariant whose declaration is not the one that a commit calls.
func (c *checker) entityMethod(fn *syntax.Func) {
	switch {
	case fn.Name == syntax.LookupMethod && c.p.Table.Of(fn).Level == resolve.TypeLevel:
		c.faultAt(fn, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is the lookup of every entity type, and a method without self has another name")
	case Transition(fn.Name) != 0:
		c.faultAt(fn, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is a lifecycle transition of every entity, and a method of an entity has another name")
	case fn.Name == InvariantMethod && (len(fn.Params) > 0 || len(fn.Results) != 1 || syntax.Print(c.p.Table.Type(fn.Results[0])) != "Bool" || len(fn.Raises) > 0 || fn.Body != nil && c.stores(fn.Body, true)):
		c.faultAt(fn, diagnostics.UnsupportedSyntax, "the invariant of an entity takes no parameter, returns Bool, declares no error, and changes no instance")
	}
}

// Participant reports whether a parameter is a participant of its entity method.
func (p *Program) Participant(d *syntax.Param) bool { return p.parts[d] }

// Instances reports whether an expression is the name of a participant that is an array of instances.
func (p *Program) Instances(x syntax.Expr) bool {
	n, ok := x.(*syntax.Name)
	if !ok {
		return false
	}
	d, ok := p.Local(n).(*syntax.Param)
	if !ok || !p.parts[d] {
		return false
	}
	_, array := p.locals[d].(*syntax.Array)
	return array
}

// Instance reports whether an expression of the body of an entity method denotes an instance of the transaction of the method: self, the name of a participant that is one instance, an element of a participant that is an array, or the variable of a loop over such a participant.
func (p *Program) Instance(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Self:
		n, ok := p.types[x].(*syntax.Named)
		if !ok {
			return false
		}
		e := p.Table.Lookup(n.Module, n.Name)
		return e != nil && e.Kind == resolve.EntityKind && !e.Identity
	case *syntax.Name:
		switch d := p.Local(x).(type) {
		case *syntax.Param:
			return p.parts[d] && !p.Instances(x)
		case *syntax.IterFor:
			return len(d.Vars) == 1 && p.Instances(d.Source)
		}
	case *syntax.IndexRead:
		return p.Instances(x.X)
	}
	return false
}

// transition types a call of a lifecycle transition, which stands in a method of an entity on an instance of its transaction, takes no argument, and has no result, and reports whether the call is one.
func (c *checker) transition(x *syntax.MethodCall, recv syntax.Type, r *routine) bool {
	if Transition(x.Name) == 0 || r.entry == nil || r.entry.Routine != resolve.EntityMethod || r.closure != nil || !c.p.Instance(x.Receiver) {
		return false
	}
	if n, ok := recv.(*syntax.Named); !ok || c.p.Table.Lookup(n.Module, n.Name) != r.entry.Owner {
		return false
	}
	if len(x.Args) > 0 {
		c.faultAt(x.Args[0], diagnostics.CallExtraArgument, diagnostics.Code(x.Name)+" takes no argument")
	}
	c.p.results[x] = nil
	return true
}

// stores reports whether the body of an entity method holds a statement that can change an instance of its transaction, where a call of a struct method on a place inside a field of an instance may store to its receiver, and where events selects whether a publication and a cancellation count as a change.
func (c *checker) stores(body *syntax.Block, events bool) bool {
	p := c.p
	rooted := func(x syntax.Expr) bool {
		for {
			switch y := x.(type) {
			case *syntax.FieldRead:
				if p.Instance(y.X) {
					return true
				}
				x = y.X
			case *syntax.IndexRead:
				x = y.X
			default:
				return false
			}
		}
	}
	found := false
	syntax.Inspect(body, func(n syntax.Node) bool {
		switch s := n.(type) {
		case *syntax.Store:
			found = found || slices.ContainsFunc(s.Targets, rooted)
		case *syntax.CompoundStore:
			found = found || rooted(s.Target)
		case *syntax.Publish:
			found = found || events
		case *syntax.Call:
			found = found || events && p.cancellations[s] != nil
		case *syntax.MethodCall:
			k := p.callees[s]
			switch {
			case k != nil:
				found = found || k.kind == syntax.StructMethod && rooted(s.Receiver)
			case Transition(s.Name) != 0:
				found = found || p.Instance(s.Receiver)
			}
		}
		return !found
	})
	return found
}

// declaresParticipant reports whether an entity method has a participant, with which its execution loads several instances at one point between two commits and ends with a commit that compares them.
func (p *Program) declaresParticipant(fn *syntax.Func) bool {
	return slices.ContainsFunc(fn.Params, p.Participant)
}

// Reads returns, in order, the fields of an instance that an execution of an entity method can read or store to through self or a participant, in its body and in every method of its entity that it calls in its own transaction, which are the fields that a commit compares when it meets an instance at a later version than the loaded one.
func (p *Program) Reads(fn *syntax.Func) []string {
	set := map[string]bool{}
	seen := map[*syntax.Func]bool{}
	var visit func(fn *syntax.Func)
	visit = func(fn *syntax.Func) {
		if fn == nil || seen[fn] || fn.Body == nil {
			return
		}
		seen[fn] = true
		syntax.Inspect(fn.Body, func(n syntax.Node) bool {
			switch x := n.(type) {
			case *syntax.FieldRead:
				if p.Instance(x.X) {
					set[x.Name] = true
				}
			case *syntax.MethodCall:
				visit(p.joined(x))
			case *syntax.Call:
				visit(p.joined(x))
			}
			return true
		})
	}
	visit(fn)
	var out []string
	if e := p.Table.Of(fn); e != nil && e.Owner != nil {
		for _, f := range resolve.FieldsOf(e.Owner.Decl) {
			if set[f.Name] {
				out = append(out, f.Name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// joined returns the method of an entity that a call executes in the transaction of the method that holds the call, or nil for any other call.
func (p *Program) joined(x syntax.Expr) *syntax.Func {
	if k := p.callees[x]; k != nil && k.fn != nil && !k.remote && k.kind == syntax.EntityMethod {
		return k.fn
	}
	return nil
}

// creations returns the expressions of a body that create an instance in the transaction of their method: each creation and each call of a method that creates one.
func (p *Program) creations(body syntax.Node) []syntax.Expr {
	var out []syntax.Expr
	syntax.Inspect(body, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Create:
			if k := p.callees[x]; k != nil && !k.remote {
				out = append(out, x)
			}
		case *syntax.Call:
			if fn := p.joined(x); fn != nil && p.Creates(fn) {
				out = append(out, x)
			}
		}
		return true
	})
	return out
}

// Creates reports whether a routine is a method of an entity that creates an instance in its transaction, where a call cycle creates none of itself.
func (p *Program) Creates(fn *syntax.Func) bool {
	if made, seen := p.creates[fn]; seen || fn.Body == nil {
		return made
	}
	p.creates[fn] = false
	p.creates[fn] = len(p.creations(fn.Body)) > 0
	return p.creates[fn]
}
