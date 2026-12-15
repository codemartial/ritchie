// This file writes the forms of a registration with the Gateway of the standard
// module: the text that stands for a service method, and whether the program
// registers an external route.
package gen

import (
	"strconv"

	"ritchie.dev/internal/syntax"
)

// endpoint returns the Go literal of the text that stands for the service method of a reference.
func (e *emitter) endpoint(x *syntax.Endpoint) string {
	m := e.p.Endpoint(x)
	return strconv.Quote(syntax.MethodKey(m.Module, m.Owner.Name, m.Name))
}

// gated reports whether the program holds a registration of an external route, so that the exposure serves the registered methods alone.
func (e *emitter) gated() bool {
	found := false
	for _, f := range e.p.Files {
		syntax.Inspect(f, func(n syntax.Node) bool {
			if name, ok := n.(*syntax.Name); ok && name.Name == "external" {
				owner, _ := name.Owner.(*syntax.Named)
				found = found || owner != nil && owner.Module == syntax.StandardModule && owner.Name == "@Gateway"
			}
			return !found
		})
	}
	return found
}
