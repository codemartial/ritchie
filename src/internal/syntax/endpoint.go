// This file parses the two forms of a registration with the Gateway of the standard
// module: a reference to a service method as an argument, and a call of a method of a
// built-in of the standard module that is written with the sigil of a service.
package syntax

import "strings"

const StandardModule = "r"

// MethodKey returns the text that stands for a service method in a compiled program: its module, its service without the sigil, and its method, separated by dots.
func MethodKey(module, service, method string) string {
	return module + "." + strings.TrimPrefix(service, "@") + "." + method
}

// serviceMethodAhead reports whether the tokens at the current position are a service, a dot, and a method name that a comma or the end of an argument list follows, with an optional module qualifier.
func (p *parser) serviceMethodAhead() bool {
	i := 0
	if p.peek(0).Kind == Variable && p.peek(1).Kind == ColonColon {
		i = 2
	}
	if p.peek(i).Kind != ServiceType || p.peek(i+1).Kind != Dot || p.peek(i+2).Kind != Variable {
		return false
	}
	after := p.peek(i + 3).Kind
	return after == Comma || after == RParen
}

// endpoint parses a reference to a service method.
func (p *parser) endpoint() Expr {
	start := p.pos
	module := ""
	if p.at(Variable) {
		module = p.next().Text
		p.next()
	}
	service := &Named{Module: module, Name: p.next().Text}
	service.Origin = p.org(start, NamedType)
	p.next()
	name := p.next().Text
	return &Endpoint{Origin: p.org(start, EndpointExpr), Service: service, Name: name}
}

// standardCall parses a call of a method of a built-in of the standard module after its name, as a call of a type-level method of the built-in.
func (p *parser) standardCall(start int, owner *Named) Expr {
	p.expect(Dot)
	name := p.expect(Variable).Text
	callee := &Name{Origin: p.org(start, NameExpr), Owner: owner, Name: name}
	args := p.args()
	return &Call{Origin: p.org(start, CallExpr), Callee: callee, Args: args}
}
