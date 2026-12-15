// This file parses the forms of streams and messages into nodes of the tree: the
// header of a reactor, the publication statement with its delay or its period, and
// the message arrow.
package syntax

import (
	"strings"

	"ritchie.dev/internal/diagnostics"
)

const ChangedEvent = "Changed"

// ChangeStream returns the name of the change stream of an entity, which is the name of the entity followed by the stream suffix.
func ChangeStream(entity string) string { return entity + Emits.String() }

// publishAhead reports whether the statement at the current token publishes to a stream: a stream name with its suffix that an event construction or a value follows, where an event name that a variable name follows begins a local declaration and a dot begins an operation of the stream.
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

// publish parses a publication statement, whose value is the construction of an event of the stream or an expression that follows the name of the stream and its suffix, and which ends with the word after and a delay or with the word every and a period when the log accepts the event later.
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

// streamSuffix completes a named type of an expression that the stream suffix follows: the type of a value of the stream, or of one event when the name of an event follows the suffix.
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

// reactorHeader parses the stream of a reactor header after its parameter list, where the one parameter has the name of an event of that stream as its type, or no type when the reactor consumes every event, and receives the type of a value of the event or of the stream.
func (p *parser) reactorHeader(start int, f *Func) {
	arrow := p.expect(Reacts)
	receiver, _ := f.Receiver.(*Named)
	if p.toks[start].Kind != ServiceType || receiver == nil || receiver.Module != "" {
		p.failAt(arrow.Start, arrow.End, diagnostics.UnsupportedSyntax, "a reactor is a method of a service of the module")
	}
	reactorForm := "a reactor has one parameter, which receives the event and whose type is the name of an event of the stream, as in " + diagnostics.Code("(Placed e) <~ orders::Orders") + ", or is absent when the reactor consumes every event"
	if len(f.Params) != 1 || f.Params[0].Default != nil {
		p.failAt(p.toks[start].Start, arrow.End, diagnostics.UnsupportedSyntax, reactorForm)
	}
	if len(f.Results) > 0 || f.ResultNone || len(f.Raises) > 0 {
		p.failAt(p.toks[start].Start, arrow.End, diagnostics.UnsupportedSyntax, "a reactor has no result, because the runtime activates it and no caller receives a value")
	}
	param := f.Params[0]
	event := ""
	if param.Type != nil {
		written, plain := param.Type.(*Named)
		if !plain || written.Module != "" || len(written.Args) > 0 || strings.Contains(written.Name, Emits.String()) || !isTypeName(written.Name) {
			o := param.Type.Where()
			p.failAt(o.Start, o.End, diagnostics.UnsupportedSyntax, reactorForm)
		}
		event = written.Name
	}
	ts := p.pos
	stream := &Named{}
	if p.at(EntityType) {
		entity := p.next()
		p.expect(Emits)
		if event != "" {
			p.failAt(p.toks[start].Start, p.prevEnd(), diagnostics.UnsupportedSyntax, "a reactor on the change stream of an entity declares its parameter without a type, as in "+diagnostics.Code("(e) <~ "+entity.Text+Emits.String()))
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

// Event returns the name of the event that the header of a reactor states, which is empty for a reactor on every event of a declared stream and for a reactor on the change stream of an entity.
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

// isTypeName reports whether a name has the class of a declared type: a capital letter first and two or more characters, without a sigil.
func isTypeName(name string) bool {
	return len(name) > 1 && name[0] >= 'A' && name[0] <= 'Z'
}
