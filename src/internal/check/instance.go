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

// Transition returns the lifecycle state that a built-in transition moves an instance to, or zero.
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

// entityMethod reports an entity method with the name of a lifecycle transition, and a misdeclared invariant.
func (c *checker) entityMethod(fn *syntax.Func) {
	switch {
	case fn.Name == syntax.LookupMethod && c.p.Table.Of(fn).Level == resolve.TypeLevel:
		c.faultAt(fn, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is the lookup of every entity type, and a method without self has another name")
	case Transition(fn.Name) != 0:
		c.faultAt(fn, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is a lifecycle transition of every entity, and a method of an entity has another name")
	case fn.Name == InvariantMethod && (len(fn.Params) > 0 || len(fn.Results) != 1 || syntax.Print(c.p.Table.Type(fn.Results[0])) != "Bool" || len(fn.Raises) > 0 || fn.Body != nil && c.stores(fn.Body) || c.p.Extends(fn)):
		c.faultAt(fn, diagnostics.UnsupportedSyntax, "the invariant of an entity takes no parameter, returns Bool, declares no error, and does not change, create, or look up an instance")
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

// Instance reports whether an expression of an entity method denotes an instance of its transaction.
func (p *Program) Instance(x syntax.Expr) bool { return p.members[x] || p.Given(x) }

// member reports whether an expression of an entity method outside its closures has the type of the entity.
func (c *checker) member(x syntax.Expr, r *routine) bool {
	return r.entry != nil && r.entry.Routine == resolve.EntityMethod && r.closure == nil && c.p.isA(x, r.entry.Owner)
}

// isA reports whether the value of an expression is a reference to an instance of an entity.
func (p *Program) isA(x syntax.Expr, owner *resolve.Entry) bool {
	n, ok := p.types[x].(*syntax.Named)
	return ok && p.Table.Lookup(n.Module, n.Name) == owner
}

// members records the expressions that denote an instance of the transaction of each entity method.
func (c *checker) members() {
	c.declarations(func(d syntax.Decl) {
		fn, ok := d.(*syntax.Func)
		if !ok || fn.Body == nil || !c.transaction(fn) {
			return
		}
		owner := c.p.Table.Of(fn).Owner
		syntax.Inspect(fn.Body, func(n syntax.Node) bool {
			if _, closure := n.(*syntax.Closure); closure {
				return false
			}
			if x, ok := n.(syntax.Expr); ok && c.p.isA(x, owner) {
				c.p.members[x] = true
			}
			return true
		})
	})
}

// Given reports whether an expression of an entity method denotes self or a participant that the method received.
func (p *Program) Given(x syntax.Expr) bool {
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

// transition types a call of a lifecycle transition.
func (c *checker) transition(x *syntax.MethodCall, recv syntax.Type, r *routine) bool {
	if Transition(x.Name) == 0 || r.entry == nil || r.entry.Routine != resolve.EntityMethod || r.closure != nil || !c.p.Given(x.Receiver) && !c.member(x.Receiver, r) {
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

// stores reports whether the body of an entity method holds a statement that can change an instance of its transaction.
func (c *checker) stores(body *syntax.Block) bool {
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
			found = true
		case *syntax.Call:
			found = found || p.cancellations[s] != nil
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

// DeclaresParticipant reports whether an entity method has a participant.
func (p *Program) DeclaresParticipant(fn *syntax.Func) bool {
	return slices.ContainsFunc(fn.Params, p.Participant)
}

// Reads returns, in order, the fields of an instance that an execution of an entity method can read or store to.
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
			case *syntax.Lookup:
				set[x.Key] = true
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

var deltaWidths = map[string]uint8{"Int": 64, "Int64": 64, "Int32": 32, "Int16": 16, "Int8": 8}

// DeltaWidth returns the width in bits of a type whose fields admit a delta store, or zero.
func DeltaWidth(t syntax.Type) uint8 { return deltaWidths[syntax.Print(t)] }

// deltaStore returns the two reads of a field in a store x.f = x.f + e or x.f = x.f - e to an instance x.
func (p *Program) deltaStore(target, value syntax.Expr, op string) (*syntax.FieldRead, *syntax.FieldRead) {
	to, ok := target.(*syntax.FieldRead)
	if !ok || !p.Instance(to.X) {
		return nil, nil
	}
	if op == "+=" || op == "-=" {
		return to, to
	}
	sum, ok := value.(*syntax.Prim)
	if !ok || sum.Op != "+" && sum.Op != "-" || len(sum.Args) != 2 {
		return nil, nil
	}
	from, ok := sum.Args[0].(*syntax.FieldRead)
	if !ok || from.Name != to.Name || syntax.Print(from.X) != syntax.Print(to.X) {
		return nil, nil
	}
	return to, from
}

// Deltas returns, in order, the integer fields that an entity method mentions in delta stores alone.
func (p *Program) Deltas(fn *syntax.Func) []string {
	stores := map[*syntax.FieldRead]bool{}
	delta, other := map[string]bool{}, map[string]bool{}
	seen := map[*syntax.Func]bool{}
	var visit func(fn *syntax.Func)
	visit = func(fn *syntax.Func) {
		if fn == nil || seen[fn] || fn.Body == nil {
			return
		}
		seen[fn] = true
		syntax.Inspect(fn.Body, func(n syntax.Node) bool {
			var to, from *syntax.FieldRead
			switch x := n.(type) {
			case *syntax.Store:
				if len(x.Targets) == 1 && len(x.Values) == 1 {
					to, from = p.deltaStore(x.Targets[0], x.Values[0], "")
				}
			case *syntax.CompoundStore:
				to, from = p.deltaStore(x.Target, x.Value, x.Op)
			case *syntax.FieldRead:
				if p.Instance(x.X) && !stores[x] {
					other[x.Name] = true
				}
			case *syntax.MethodCall:
				visit(p.joined(x))
			case *syntax.Call:
				visit(p.joined(x))
			}
			if to != nil {
				stores[to], stores[from] = true, true
				delta[to.Name] = true
			}
			return true
		})
	}
	visit(fn)
	var out []string
	if e := p.Table.Of(fn); e != nil && e.Owner != nil {
		for _, f := range resolve.FieldsOf(e.Owner.Decl) {
			if delta[f.Name] && !other[f.Name] && !f.Unique && DeltaWidth(p.Table.Type(f.Type)) != 0 {
				out = append(out, f.Name)
			}
		}
	}
	slices.Sort(out)
	return out
}

// joined returns the method of an entity that a call executes in the transaction of the calling method, or nil.
func (p *Program) joined(x syntax.Expr) *syntax.Func {
	if k := p.callees[x]; k != nil && k.fn != nil && !k.remote && k.kind == syntax.EntityMethod {
		return k.fn
	}
	return nil
}

// extent is what an execution of an entity method can add to the instances that it receives.
type extent struct{ creates, loads bool }

// Creates reports whether an execution of a method of an entity can create an instance in its transaction.
func (p *Program) Creates(fn *syntax.Func) bool { return p.extentOf(fn).creates }

// Loads reports whether an execution of a method of an entity can load an instance that the method did not receive.
func (p *Program) Loads(fn *syntax.Func) bool { return p.extentOf(fn).loads }

// Extends reports whether an execution of a method of an entity can create or load an instance.
func (p *Program) Extends(fn *syntax.Func) bool { return p.extentOf(fn) != extent{} }

// extentOf returns the extent of a routine, which includes the methods that it calls in its transaction.
func (p *Program) extentOf(fn *syntax.Func) extent {
	out, known := p.extents[fn]
	if !known {
		p.extend(fn, &out, map[*syntax.Func]bool{})
		p.extents[fn] = out
	}
	return out
}

// extend adds the extent of a body and of the methods that it calls in its transaction.
func (p *Program) extend(fn *syntax.Func, out *extent, seen map[*syntax.Func]bool) {
	if fn == nil || fn.Body == nil || seen[fn] {
		return
	}
	seen[fn] = true
	local := func(x syntax.Expr) bool {
		k := p.callees[x]
		return k != nil && !k.remote
	}
	load := func(x syntax.Expr) { out.loads = out.loads || p.Instance(x) && !p.Given(x) }
	call := func(x syntax.Expr, args []*syntax.Arg) {
		callee := p.joined(x)
		if callee == nil {
			return
		}
		for i, a := range args {
			if i < len(callee.Params) && p.parts[callee.Params[i]] && !p.Instances(a.Value) {
				_, array := p.types[a.Value].(*syntax.Array)
				out.loads = out.loads || array
				load(a.Value)
			}
		}
		p.extend(callee, out, seen)
	}
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		switch x := n.(type) {
		case *syntax.Create:
			out.creates = out.creates || local(x)
		case *syntax.Lookup:
			out.loads = out.loads || local(x)
		case *syntax.GetOrCreate:
			out.loads = out.loads || local(x)
			out.creates = out.creates || local(x)
		case *syntax.FieldRead:
			if x.Name != "id" {
				load(x.X)
			}
		case *syntax.Call:
			call(x, x.Args)
		case *syntax.MethodCall:
			if p.joined(x) != nil || p.callees[x] == nil {
				load(x.Receiver)
			}
			call(x, x.Args)
		}
		return true
	})
}
