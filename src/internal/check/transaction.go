// This file rejects an entity method body that can reach a clock, a random source,
// or a remote operation, because the runtime executes the body again after a
// conflict and every execution must derive the same writes from the same arguments.
package check

import (
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// transactions reports each call in the body of an entity method that is impure.
func (c *checker) transactions() {
	g := c.p.Graph
	inside := map[Node][]Node{}
	for _, n := range g.Nodes {
		var body syntax.Node
		switch {
		case n.Func != nil && n.Func.Body != nil:
			body = n.Func.Body
		case n.Closure != nil:
			body = n.Closure
		default:
			continue
		}
		syntax.Inspect(body, func(x syntax.Node) bool {
			if k, ok := x.(*syntax.Closure); ok && k != n.Closure {
				inside[n] = append(inside[n], Node{Closure: k})
			}
			return true
		})
	}
	root := func(e Edge) bool {
		k := e.Callee
		switch {
		case k.remote:
			return true
		case k.op != nil:
			return k.op.Row.Standalone
		}
		return false
	}
	local := func(e Edge) bool { return e.Callee.Func() != nil && !e.Callee.remote }
	impure := g.reach(inside, root, local)
	var report func(n Node, owner *resolve.Entry, seen map[Node]bool)
	report = func(n Node, owner *resolve.Entry, seen map[Node]bool) {
		if seen[n] {
			return
		}
		seen[n] = true
		for _, e := range g.Edges[n] {
			if q, ok := e.Call.(*syntax.QueryCall); ok && q.Step != "" && q.Step != syntax.CursorOpen {
				continue
			}
			switch {
			case root(e):
				reason, message := c.impurity(e, owner)
				c.faultAt(e.Call, reason, message)
			case local(e) && !c.transaction(e.Callee.Func()) && impure[Node{Func: e.Callee.Func()}]:
				name := diagnostics.Code(e.Callee.Func().Name)
				c.faultAt(e.Call, diagnostics.UnsupportedSyntax, "an entity method cannot call "+name+", which reads a clock, draws a random value, or makes a remote call, because the method is executed again after a conflict. Call "+name+" in a service method instead")
			}
		}
		for _, k := range inside[n] {
			report(k, owner, seen)
		}
	}
	for _, n := range g.Nodes {
		if n.Func != nil && c.transaction(n.Func) {
			report(n, c.p.Table.Of(n.Func).Owner, map[Node]bool{})
			c.entityMethod(n.Func)
			c.unkeyed(n.Func)
		}
	}
}

// unkeyed reports each event of a method without self that has no instance with which the event commits.
func (c *checker) unkeyed(fn *syntax.Func) {
	if fn.Body == nil || c.kernel || c.p.Table.Of(fn).Level != resolve.TypeLevel || c.p.Extends(fn) {
		return
	}
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		x, ok := n.(syntax.Expr)
		_, publishes := n.(*syntax.Publish)
		if ok && (publishes || c.p.Cancellation(x) != nil) {
			c.faultAt(x, diagnostics.UnsupportedSyntax, "a method of an entity that does not use "+diagnostics.Code("self")+" publishes or cancels an event only when it creates or looks up an instance, because the event commits with that instance")
			return false
		}
		return true
	})
}

// transaction reports whether a function is a method that the program declares on an entity.
func (c *checker) transaction(fn *syntax.Func) bool {
	e := c.p.Table.Of(fn)
	return e != nil && e.Routine == resolve.EntityMethod
}

// impurity returns the reason and the message for an impure operation in the body of a method of the entity owner.
func (c *checker) impurity(e Edge, owner *resolve.Entry) (reason, message string) {
	const (
		limit = diagnostics.UnsupportedSyntax
		alone = ", because its transaction covers one entity type. Use a service method instead"
	)
	if Message(e.Call) {
		return limit, "an entity method sends no message" + alone
	}
	switch e.Call.(type) {
	case *syntax.Create, *syntax.Lookup, *syntax.GetOrCreate:
		if e.Callee.entry == owner {
			return limit, "a closure in an entity method does not create or look up an instance. Move the operation to the body of the method"
		}
		return limit, "an entity method creates and looks up instances of its own entity type only" + alone
	case *syntax.ServiceCall:
		return limit, "an entity method calls no service" + alone
	case *syntax.QueryCall:
		return limit, "an entity method calls no query" + alone
	}
	if fn := e.Callee.Func(); fn != nil && e.Callee.kind == syntax.EntityMethod {
		if c.p.Table.Of(fn).Owner != owner {
			return diagnostics.EntityExcludedOperation, "an entity method calls no method of another entity type" + alone
		}
		return limit, "a closure in an entity method does not call a method of the entity. Move the call to the body of the method"
	}
	return limit, "an entity method reads no clock, draws no random value, and makes no remote call, because it is executed again after a conflict. Pass the value to the method as an argument"
}
