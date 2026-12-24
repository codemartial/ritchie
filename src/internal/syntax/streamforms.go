// This file parses the forms of streams and messages into nodes of the tree: the
// header of a consumer, the publication statement with its delay or its period, and
// the message arrow.
package syntax

import (
	"strings"

	"ritchie.dev/internal/diagnostics"
)

const ChangedEvent = "Changed"

// ChangeStream returns the name of the change stream of an entity.
func ChangeStream(entity string) string { return entity + Emits.String() }

// publishAhead reports whether the statement at the current token publishes to a stream.
func (p *parser) publishAhead() bool {
	i := 0
	if p.peek(0).Kind == Variable && p.peek(1).Kind == ColonColon {
		i = 2
	}
	if p.peek(i).Kind != TypeName || p.peek(i+1).Kind != Emits || p.peek(i+2).Kind == Dot {
		return false
	}
	if p.peek(i+2).Kind == TypeName {
		return p.peek(i+3).Kind == LBrace
	}
	return true
}

// publish parses a publication statement.
func (p *parser) publish() Stmt {
	start := p.pos
	stream := &Named{}
	if p.at(Variable) {
		stream.Module = p.next().Text
		p.next()
	}
	stream.Name = p.next().Text + Emits.String()
	p.next()
	stream.Origin = p.org(start, NamedType)
	if p.at(TypeName) {
		p.pos = start
	}
	x := &Publish{Stream: stream, Value: p.expr()}
	if p.word(AfterWord) || p.word(EveryWord) {
		x.Recurs = p.next().Text == EveryWord
		x.Delay = p.expr()
	}
	x.Origin = p.org(start, PublishExpr)
	return &ExprStmt{Origin: p.org(start, ExprStmtNode), X: x}
}

// streamSuffix completes a named type of an expression that the stream suffix follows.
func (p *parser) streamSuffix(n *Named) {
	if !p.got(Emits) {
		return
	}
	n.Name += Emits.String()
	if p.at(TypeName) {
		n.Name += p.next().Text
	}
}

// messageArrow reports whether the message arrow, a method name, and an argument list begin at the current token.
func (p *parser) messageArrow() bool {
	return p.at(Arrow) && p.peek(1).Kind == Variable && p.peek(2).Kind == LParen
}

// consumerHeader parses the stream of a consumer header after its parameter list.
func (p *parser) consumerHeader(start int, f *Func) {
	arrow := p.expect(Reacts)
	receiver, _ := f.Receiver.(*Named)
	if p.toks[start].Kind != ServiceType || receiver == nil || receiver.Module != "" {
		p.failAt(arrow.Start, arrow.End, diagnostics.UnsupportedSyntax, "a consumer is a method of a service of the module")
	}
	consumerForm := "a consumer has one parameter, which receives the event. Write the name of an event of the stream as its type, as in " + diagnostics.Code("(Placed e) <~ orders::Orders") + ", or omit the type to consume every event"
	if len(f.Params) != 1 || f.Params[0].Default != nil {
		p.failAt(p.toks[start].Start, arrow.End, diagnostics.UnsupportedSyntax, consumerForm)
	}
	if len(f.Results) > 0 || f.ResultNone || len(f.Raises) > 0 {
		p.failAt(p.toks[start].Start, arrow.End, diagnostics.UnsupportedSyntax, "a consumer has no result, because the runtime activates it and no caller receives a value")
	}
	param := f.Params[0]
	event := ""
	if param.Type != nil {
		written, plain := param.Type.(*Named)
		if !plain || written.Module != "" || len(written.Args) > 0 || strings.Contains(written.Name, Emits.String()) || !isTypeName(written.Name) {
			o := param.Type.Where()
			p.failAt(o.Start, o.End, diagnostics.UnsupportedSyntax, consumerForm)
		}
		event = written.Name
	}
	ts := p.pos
	stream := &Named{}
	if p.at(EntityType) {
		entity := p.next()
		p.expect(Emits)
		if event != "" {
			p.failAt(p.toks[start].Start, p.prevEnd(), diagnostics.UnsupportedSyntax, "a consumer on the change stream of an entity type receives every change. Remove the type of the parameter, as in "+diagnostics.Code("(e) <~ "+entity.Text+Emits.String()))
		}
		stream.Name = ChangeStream(entity.Text)
		event = ChangedEvent
	} else {
		if p.at(Variable) && p.peek(1).Kind == ColonColon {
			stream.Module = p.next().Text
			p.next()
		}
		stream.Name = p.expect(TypeName).Text + Emits.String()
	}
	stream.Origin = p.org(ts, NamedType)
	typ := &Named{Origin: param.Origin, Module: stream.Module, Name: stream.Name + event}
	typ.Construct = NamedType
	if param.Type != nil {
		typ.Origin = param.Type.Where()
	}
	param.Type = typ
	f.Consumes = stream
}

// Event returns the name of the event that the header of a consumer states.
func (n *Func) Event() string {
	if n.Consumes == nil || len(n.Params) != 1 || strings.HasPrefix(n.Consumes.Name, "$") {
		return ""
	}
	t, ok := n.Params[0].Type.(*Named)
	if !ok {
		return ""
	}
	return strings.TrimPrefix(t.Name, n.Consumes.Name)
}

// isTypeName reports whether a name has the class of a declared type.
func isTypeName(name string) bool {
	return len(name) > 1 && name[0] >= 'A' && name[0] <= 'Z'
}
