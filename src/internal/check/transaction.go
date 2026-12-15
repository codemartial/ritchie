// This file rejects an entity method body that can reach a clock, a random source,
// or a remote operation, because the runtime executes the body again after a
// conflict and every execution must derive the same writes from the same arguments.
package check

import (
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// transactions reports each call in the body of an entity method that is impure, which is a built-in that is a direct impurity root, a remote operation, or a call of a helper function that reaches one of these through any chain of local calls or through a closure that it writes, where a call of another entity method is reported in that method only.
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
	var report func(n Node, seen map[Node]bool)
	report = func(n Node, seen map[Node]bool) {
		if seen[n] {
			return
		}
		seen[n] = true
		for _, e := range g.Edges[n] {
			if q, ok := e.Call.(*syntax.QueryCall); ok && (q.Step == syntax.CursorNext || q.Step == syntax.CursorClose) {
				continue
			}
			switch {
			case root(e):
				c.faultAt(e.Call, diagnostics.UnsupportedSyntax, impurity(e.Call))
			case local(e) && !c.transaction(e.Callee.Func()) && impure[Node{Func: e.Callee.Func()}]:
				c.faultAt(e.Call, diagnostics.UnsupportedSyntax, "an entity method calls no function that reads a clock, draws a random value, or makes a remote call, because it is executed again after a conflict; "+diagnostics.Code(e.Callee.Func().Name)+" does")
			}
		}
		for _, k := range inside[n] {
			report(k, seen)
		}
	}
	for _, n := range g.Nodes {
		if n.Func != nil && c.transaction(n.Func) {
			report(n, map[Node]bool{})
			c.entityMethod(n.Func)
			c.creation(n.Func)
		}
	}
}

// creation checks the creation of an instance in the transaction of a method without self, which creates one instance, changes no participant, and is the only such method that publishes an event or cancels one, because the instance that it creates gives the event its ordering key.
func (c *checker) creation(fn *syntax.Func) {
	if fn.Body == nil || c.kernel || c.p.Table.Of(fn).Level != resolve.TypeLevel {
		return
	}
	made := c.p.creations(fn.Body)
	if len(made) == 0 {
		syntax.Inspect(fn.Body, func(n syntax.Node) bool {
			x, ok := n.(syntax.Expr)
			_, publishes := n.(*syntax.Publish)
			if ok && (publishes || c.p.Cancellation(x) != nil) {
				c.faultAt(x, diagnostics.UnsupportedSyntax, "a method of an entity that does not use "+diagnostics.Code("self")+" publishes or cancels an event only when it creates the instance that gives the event its ordering key")
				return false
			}
			return true
		})
		return
	}
	if len(made) > 1 {
		c.faultAt(made[1], diagnostics.UnsupportedSyntax, "a method of an entity creates one instance in its transaction, and this is another creation")
	}
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.For, *syntax.CondFor, *syntax.IterFor:
			if len(c.p.creations(n)) > 0 {
				c.faultAt(made[0], diagnostics.UnsupportedSyntax, "a method of an entity creates one instance in its transaction, and a creation in a loop can create several")
			}
			return false
		}
		return true
	})
	if c.changes(fn, map[*syntax.Func]bool{}) {
		c.faultAt(made[0], diagnostics.UnsupportedSyntax, "a method of an entity that creates an instance changes no existing instance, and this method changes a participant")
	}
}

// changes reports whether an entity method changes an existing instance of its transaction, in its body or in a method that it calls in that transaction, where a publication and a cancellation are no such change.
func (c *checker) changes(fn *syntax.Func, seen map[*syntax.Func]bool) bool {
	if fn == nil || fn.Body == nil || seen[fn] {
		return false
	}
	seen[fn] = true
	if c.stores(fn.Body, false) {
		return true
	}
	found := false
	syntax.Inspect(fn.Body, func(n syntax.Node) bool {
		if x, ok := n.(syntax.Expr); ok {
			found = found || c.changes(c.p.joined(x), seen)
		}
		return !found
	})
	return found
}

// transaction reports whether a function is a method that the program declares on an entity.
func (c *checker) transaction(fn *syntax.Func) bool {
	e := c.p.Table.Of(fn)
	return e != nil && e.Routine == resolve.EntityMethod
}

// impurity returns the message for an impure operation in the body of an entity method, by the form of the operation.
func impurity(call syntax.Expr) string {
	const alone = ", because it changes the instances it is given alone; a service does this"
	if Message(call) {
		return "an entity method sends no message" + alone
	}
	switch call.(type) {
	case *syntax.Create:
		return "only a method of the entity that does not use " + diagnostics.Code("self") + " creates an instance in its transaction, outside a closure and with a creation that states the entity itself; a service creates any other instance"
	case *syntax.Lookup, *syntax.GetOrCreate:
		return "an entity method looks up no instance" + alone
	case *syntax.ServiceCall:
		return "an entity method calls no service" + alone
	case *syntax.QueryCall:
		return "an entity method calls no query" + alone
	}
	return "an entity method reads no clock, draws no random value, and makes no remote call, because it is executed again after a conflict; such a value enters as a parameter"
}
