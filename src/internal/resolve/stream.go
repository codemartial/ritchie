// This file enters the change stream that an entity has without a declaration and
// checks the declaration rules of streams and consumers.
package resolve

import (
	"cmp"
	"fmt"
	"strings"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/syntax"
)

const InvariantMethod = "__invariants"

const (
	ChangeIdentifier = "id"
	ChangeVersion    = "version"
	ChangeArchived   = "archived"
	ChangeState      = "state"
)

// StateName returns the name of the type that holds the fields of an entity in an event of its change stream.
func StateName(entity string) string { return syntax.ChangeStream(entity) + "State" }

// Changes reports whether a stream is the change stream of an entity.
func (e *Entry) Changes() bool {
	return e.Kind == StreamKind && strings.HasPrefix(e.Name, "$")
}

// changeStream enters the change stream that an entity has without a declaration.
func (c *collector) changeStream(d *syntax.Entity, e *Entry) {
	at := func(form syntax.Form) syntax.Origin {
		o := d.Origin
		o.Construct = form
		return o
	}
	named := func(name string) syntax.Type { return &syntax.Named{Origin: at(syntax.NamedType), Name: name} }
	field := func(name string, t syntax.Type) *syntax.Field {
		return &syntax.Field{Origin: at(syntax.FieldNode), Type: t, Name: name}
	}
	state := &syntax.Struct{Origin: at(syntax.StructDecl), Name: StateName(e.Name), Fields: d.Fields}
	event := &syntax.Event{Origin: at(syntax.EventNode), Name: syntax.ChangedEvent, Fields: []*syntax.Field{
		field(ChangeIdentifier, named(e.Name+"#")),
		field(ChangeVersion, named("Int")),
		field(ChangeArchived, named("Bool")),
		field(ChangeState, named(state.Name)),
	}}
	stream := &syntax.Stream{Origin: at(syntax.StreamDecl), Name: syntax.ChangeStream(e.Name), Events: []*syntax.Event{event}}
	if c.add(state, StructKind) == nil {
		return
	}
	if s := c.add(stream, StreamKind); s != nil {
		c.events(stream, s)
		c.implicit = append(c.implicit, state, stream)
	}
}

// OrderingKey returns the field that holds the ordering key of an event.
func (t *Table) OrderingKey(ev *syntax.Event) *syntax.Field {
	var marked, identities []*syntax.Field
	for _, f := range ev.Fields {
		if f.Key {
			marked = append(marked, f)
		}
		if t.identity(t.types[f.Type]) {
			identities = append(identities, f)
		}
	}
	switch {
	case len(marked) == 1:
		return marked[0]
	case len(marked) == 0 && len(identities) == 1:
		return identities[0]
	}
	return nil
}

// identity reports whether a canonical type is the identity of an entity.
func (t *Table) identity(ty syntax.Type) bool {
	n, ok := ty.(*syntax.Named)
	if !ok {
		return false
	}
	e := t.Lookup(n.Module, n.Name)
	return e != nil && e.Kind == EntityKind && e.Identity
}

// representation returns the type that holds the values of a distinct type, and any other type itself.
func (t *Table) representation(ty syntax.Type) syntax.Type {
	for seen := map[*Entry]bool{}; ; {
		n, ok := ty.(*syntax.Named)
		if !ok {
			return ty
		}
		e := t.Lookup(n.Module, n.Name)
		if e == nil || e.Kind != DistinctKind || seen[e] {
			return ty
		}
		seen[e] = true
		ty = t.types[e.Decl.(*syntax.Distinct).Repr]
	}
}

// checkStream checks the declaration rules of a stream.
func (c *collector) checkStream(d *syntax.Stream) {
	if c.t.decls[d] == nil || c.t.decls[d].Changes() {
		return
	}
	if len(d.Events) == 0 {
		c.at(d, diagnostics.UnsupportedSyntax, "a stream declares one or more events")
	}
	for _, ev := range d.Events {
		var marked, identities []*syntax.Field
		for _, f := range ev.Fields {
			r := c.t.types[f.Type]
			if r != nil && !c.crosses(r, map[*Entry]bool{}) {
				c.at(f.Type, diagnostics.ServiceBoundaryType, "a field of an event holds only public values, because a consumer of any module receives the event")
			}
			if f.Key {
				marked = append(marked, f)
			}
			if c.t.identity(r) {
				identities = append(identities, f)
			}
		}
		switch {
		case len(marked) > 1:
			c.at(ev, diagnostics.UnsupportedSyntax, fmt.Sprintf("the event %s marks %d fields with %s, and an event has one ordering key", diagnostics.Code(ev.Name), len(marked), diagnostics.Code("#")))
		case len(marked) == 1:
			r := c.t.representation(c.t.types[marked[0].Type])
			n, named := r.(*syntax.Named)
			scalar := named && n.Module == "" && (n.Name == "Int" || n.Name == "String" || n.Name == "UUId")
			if r != nil && !scalar && !c.t.identity(r) {
				c.at(ev, diagnostics.UnsupportedSyntax, fmt.Sprintf("the ordering key %s has the type %s, and the type of an ordering key is an entity identity, `Int`, `String`, `UUId`, or a distinct type over one of these", diagnostics.Code(marked[0].Name), diagnostics.Code(syntax.Print(marked[0].Type))))
			}
		case len(identities) > 1:
			c.at(ev, diagnostics.UnsupportedSyntax, fmt.Sprintf("the event %s has %d fields of an entity identity type. Write %s before the name of its ordering key, as in %s", diagnostics.Code(ev.Name), len(identities), diagnostics.Code("#"), diagnostics.Code("$Order# #order")))
		}
	}
}

// consumer checks the header of a consumer against the stream that it states.
func (c *collector) consumer(d *syntax.Func, module string) bool {
	o := d.Where()
	report := func(message string) bool {
		c.report(o, o.Start, d.Consumes.End, diagnostics.UnsupportedSyntax, message)
		return false
	}
	name := strings.TrimSuffix(d.Consumes.Name, syntax.Emits.String())
	stream := c.t.Lookup(cmp.Or(d.Consumes.Module, module), d.Consumes.Name)
	if stream == nil || stream.Kind != StreamKind {
		return report("the module of the stream in the consumer header declares no stream " + diagnostics.Code(name))
	}
	c.resolveType(d.Consumes, module)
	if stream.Changes() {
		return true
	}
	events := stream.Decl.(*syntax.Stream).Events
	event := d.Event()
	declared := false
	for _, ev := range events {
		declared = declared || ev.Name == event
	}
	switch {
	case event == "" && len(events) == 1:
		return report("the stream " + diagnostics.Code(name) + " has one event, so the parameter of the consumer has the type " + diagnostics.Code(events[0].Name) + " and the body needs no match")
	case event != "" && !declared:
		return report("the stream " + diagnostics.Code(name) + " declares no event " + diagnostics.Code(event))
	}
	return true
}
