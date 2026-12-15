// This file types a reference to a service method, which stands as the endpoint of a
// registration with the Gateway of the standard module.
package check

import (
	"fmt"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// endpoint types a reference to a service method: the method is declared by its service, is visible from the module of the reference, and is no reactor.
func (c *checker) endpoint(x *syntax.Endpoint, r *routine) syntax.Type {
	t := c.resolveType(x.Service, r.module)
	if t == nil {
		return nil
	}
	from := x.Service.Where().End
	m := c.p.Table.Method(t, x.Name)
	if m == nil || m.Routine != resolve.ServiceMethod {
		c.faultName(x, from, x.Name, diagnostics.MemberUnknown, fmt.Sprintf("%s has no method %s", diagnostics.Code(show(t)), diagnostics.Code(x.Name)))
		return nil
	}
	if !c.visibleMethod(x, from, m, r) {
		return nil
	}
	if c.reactor(m) {
		c.faultAt(x, diagnostics.UnsupportedSyntax, fmt.Sprintf("%s is a reactor, which the runtime activates with the events of its stream and no caller addresses", diagnostics.Code(x.Name)))
		return nil
	}
	c.p.endpoints[x] = m
	return endpoint
}

// Endpoint returns the service method that a reference denotes, or nil.
func (p *Program) Endpoint(x *syntax.Endpoint) *resolve.Entry { return p.endpoints[x] }
