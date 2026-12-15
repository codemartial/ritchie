// This file maps the forms of streams and messages: a stream declaration becomes the
// Go structs of its events, the Go struct of a value of the stream, the stream over
// the event log, and a unit of the inventory, a publication an invocation of that
// unit or, in a method of an entity, an event of the commit of the method, a reactor
// a consumer of the log, and a message an invocation of the method that accepts it.
package gen

import (
	"fmt"
	"strconv"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/rlr/stream"
)

const (
	eventsField  = "events"
	eventsMember = "events_"
	acceptSuffix = "_send_"
)

// streamOf returns the declaration of the stream whose values a type denotes, or nil.
func (e *emitter) streamOf(t syntax.Type) *resolve.Entry {
	if en := e.entry(t); en != nil && en.Kind == resolve.StreamKind {
		return en
	}
	return nil
}

// eventsOf returns the events of a stream in declaration order.
func (e *emitter) eventsOf(en *resolve.Entry) []*resolve.Entry {
	return e.t.EventsOf(&syntax.Named{Module: en.Module, Name: en.Name})
}

// eventName returns the name of an event as its stream declares it.
func eventName(ev *resolve.Entry) string { return strings.TrimPrefix(ev.Name, ev.Owner.Name) }

// streams returns the streams of the modules that the root modules reach: each declared stream in declaration order, and the change stream of each entity that a reactor of the program consumes.
func (e *emitter) streams() []*resolve.Entry {
	closure := e.closure()
	consumed := map[*resolve.Entry]bool{}
	for _, r := range e.reactors() {
		consumed[e.consumedBy(r)] = true
	}
	var out []*resolve.Entry
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if !closure[f.File.Module] {
				continue
			}
			switch d := d.(type) {
			case *syntax.Stream:
				out = append(out, e.t.Of(d))
			case *syntax.Entity:
				if en := e.t.Of(d); en != nil {
					if changes := e.t.Lookup(en.Module, syntax.ChangeStream(en.Name)); changes != nil && consumed[changes] {
						out = append(out, changes)
					}
				}
			}
		}
	}
	return out
}

// reactors returns the reactors of the modules that the root modules reach, in declaration order.
func (e *emitter) reactors() []*syntax.Func {
	closure := e.closure()
	var out []*syntax.Func
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if fn, ok := d.(*syntax.Func); ok && check.Reactor(fn) && closure[f.File.Module] && e.t.Of(fn) != nil {
				out = append(out, fn)
			}
		}
	}
	return out
}

// consumedBy returns the declaration of the stream that a reactor consumes.
func (e *emitter) consumedBy(fn *syntax.Func) *resolve.Entry {
	return e.streamOf(e.t.Type(fn.Consumes))
}

// logName returns the name under which the event log holds the events of a stream, where the change stream of an entity has the name that the entity type gives the runtime.
func logName(en *resolve.Entry) string {
	name := strings.TrimSuffix(en.Name, syntax.Emits.String())
	if en.Changes() {
		name = strings.TrimPrefix(name, "$") + "_Changes"
	}
	if en.Module != "" {
		return en.Module + "." + name
	}
	return name
}

// consumerName returns the name of the consumer of a reactor, which is stable across runs: its module, its service, and its method.
func (e *emitter) consumerName(fn *syntax.Func) string {
	en := e.t.Of(fn)
	name := strings.TrimPrefix(en.Owner.Name, "@") + "." + fn.Name
	if en.Module != "" {
		return en.Module + "." + name
	}
	return name
}

// streamLine returns the line that states the declaration of a stream to the store, which holds the type of each field as the source writes it and the field that holds the ordering key of each event.
func (e *emitter) streamLine(en *resolve.Entry) string {
	var parts []string
	for _, ev := range e.eventsOf(en) {
		d := ev.Decl.(*syntax.Event)
		var fields []string
		for _, f := range d.Fields {
			o := f.Type.Where()
			fields = append(fields, o.File.Text[o.Start:o.End]+" "+f.Name)
		}
		part := d.Name + "(" + strings.Join(fields, ", ") + ")"
		if key := e.t.OrderingKey(d); key != nil {
			part += " key " + key.Name
		}
		parts = append(parts, part)
	}
	return "stream " + logName(en) + "(" + strings.Join(parts, ", ") + ")"
}

// event writes the Go struct of an event and returns the description of the event for the runtime, where whole is the Go type of a value of the stream, or empty for the change stream of an entity, which has no such value.
func (e *emitter) event(ev *resolve.Entry, whole string) string {
	d := ev.Decl.(*syntax.Event)
	e.record(ev, d.Fields, false)
	g := typeName(ev.Module, ev.Name)
	key := ""
	if k := e.t.OrderingKey(d); k != nil {
		key = k.Name
	}
	spec := fmt.Sprintf("{Name: %q, Key: %q,\nDecode: func(in *rlr.Tokens) (any, error) {\nreturn %s(in)\n}", d.Name, key, e.structDecoder(ev))
	if whole != "" {
		spec += fmt.Sprintf(",\nWhole: func(value any) any {\nv := value.(%s)\nreturn %s{%s: &v}\n}", g, whole, fieldName(d.Name))
	}
	return spec + "},\n"
}

// stream writes the Go declarations of a declared stream, which are a struct for each event, the stream over the event log, and a struct for a value of the stream that holds a pointer to the value of one event and has the methods of a value.
func (e *emitter) stream(en *resolve.Entry) {
	whole := typeName(en.Module, en.Name)
	events := e.eventsOf(en)
	var specs strings.Builder
	equatable := true
	for _, ev := range events {
		specs.WriteString(e.event(ev, whole))
		for _, f := range ev.Decl.(*syntax.Event).Fields {
			equatable = equatable && e.equatable(e.t.Type(f.Type))
		}
	}
	fmt.Fprintf(&e.decls, "type %s struct {\n", whole)
	for _, ev := range events {
		fmt.Fprintf(&e.decls, "%s *%s\n", fieldName(eventName(ev)), typeName(ev.Module, ev.Name))
	}
	e.decls.WriteString("}\n\n")
	fmt.Fprintf(&e.decls, "func (v %s) DisplayForm() rlr.StructValue {\nswitch {\n", whole)
	for _, ev := range events {
		fmt.Fprintf(&e.decls, "case v.%s != nil:\nreturn v.%[1]s.DisplayForm()\n", fieldName(eventName(ev)))
	}
	e.decls.WriteString("}\nreturn rlr.StructValue{}\n}\n\n")
	fmt.Fprintf(&e.decls, "func (v %s) event() (string, any) {\nswitch {\n", whole)
	for _, ev := range events {
		fmt.Fprintf(&e.decls, "case v.%s != nil:\nreturn %q, *v.%[1]s\n", fieldName(eventName(ev)), eventName(ev))
	}
	e.decls.WriteString("}\nreturn \"\", nil\n}\n\n")
	if equatable {
		fmt.Fprintf(&e.decls, "func (a %s) equal(b %[1]s) bool {\nswitch {\n", whole)
		for _, ev := range events {
			fmt.Fprintf(&e.decls, "case a.%s != nil:\nreturn b.%[1]s != nil && a.%[1]s.equal(*b.%[1]s)\n", fieldName(eventName(ev)))
		}
		e.decls.WriteString("}\nreturn true\n}\n\n")
	}
	fmt.Fprintf(&e.decls, "var %s = stream.New(stream.Spec{Name: %q, Events: []stream.Event{\n%s}})\n\n", streamName(en.Module, en.Name), logName(en), specs.String())
}

// changeStream writes the Go declarations of the change stream of an entity, where the struct of its event holds a struct with the fields of an instance.
func (e *emitter) changeStream(entity *resolve.Entry) {
	en := e.t.Lookup(entity.Module, syntax.ChangeStream(entity.Name))
	state := e.t.Lookup(entity.Module, resolve.StateName(entity.Name))
	if en == nil || state == nil {
		return
	}
	e.record(state, resolve.FieldsOf(state.Decl), false)
	var specs strings.Builder
	for _, ev := range e.eventsOf(en) {
		specs.WriteString(e.event(ev, ""))
	}
	fmt.Fprintf(&e.decls, "var %s = stream.New(stream.Spec{Name: %q, Events: []stream.Event{\n%s}})\n\n", streamName(en.Module, en.Name), logName(en), specs.String())
}

// streamUnit writes the unit specification of a stream, whose methods are the operations of the stream.
func (e *emitter) streamUnit(out *strings.Builder, u *Unit) {
	fmt.Fprintf(out, "{Locator: %s, Module: %q, Kind: \"stream\", Route: %q, Methods: %s.Operations()},\n", locator(u.Locator), u.Module, u.Route, streamName(u.Stream.Module, u.Stream.Name))
}

// consumers writes, in the main function, the statements that bind each stream of the program to the event log and state the reactors of the program to the log as its consumers.
func (e *emitter) consumers(out *strings.Builder) {
	for _, en := range e.streams() {
		fmt.Fprintf(out, "%s.Open(log)\n", streamName(en.Module, en.Name))
	}
	reactors := e.reactors()
	if len(reactors) == 0 {
		return
	}
	out.WriteString("log.React(&app, []stream.Consumer{\n")
	for _, fn := range reactors {
		consumed := e.consumedBy(fn)
		fmt.Fprintf(out, "{Name: %q, Locator: %s, Method: %q, Mutates: %t, Stream: %s, Event: %q},\n",
			e.consumerName(fn), locator(e.locatorOf(e.t.Of(fn).Owner)), fn.Name, e.p.Marks.Mutates(fn), streamName(consumed.Module, consumed.Name), fn.Event())
	}
	out.WriteString("})\n")
}

// publish writes a publication, with its delay or its period when it has one: in a method of an entity the text of the event joins the events of the instance, which the commit of the method accepts with the state, and elsewhere the unit of the stream accepts the event in an invocation, where a value of the stream is published as the event that it holds.
func (f *fn) publish(x *syntax.Publish) attempt {
	pub := f.e.p.Publication(x)
	v := f.operands([]syntax.Expr{x.Value})[0]
	name := ""
	if ev := f.e.entry(f.e.p.TypeOf(x.Value)); ev != nil && ev.Kind == resolve.EventKind {
		name = strconv.Quote(eventName(ev))
	} else {
		held := f.temp()
		name = f.temp()
		f.line("%s, %s := %s.event()", name, held, v)
		v = held
	}
	unit := streamName(pub.Stream.Module, pub.Stream.Name)
	encode, operation, args := "Encode", stream.PublishOperation, name+", "+v
	if x.Delay != nil {
		encode, operation = "EncodeAfter", stream.AfterOperation
		if x.Recurs {
			encode, operation = "EncodeEvery", stream.EveryOperation
		}
		args += ", " + f.operands([]syntax.Expr{x.Delay})[0]
	}
	if pub.Entity {
		f.accept(fmt.Sprintf("%s.%s(%s)", unit, encode, args))
		return attempt{}
	}
	a := attempt{err: f.temp(), callee: unitOperation}
	f.line("_, %s := %s.Call(%s, %q, true, []any{%s})", a.err, invocation, locator(f.e.locatorOf(pub.Stream)), operation, args)
	return a
}

// accept adds the text of an event to the events that the commit of an entity method accepts: those of the instance, or those of the creation in a method without self.
func (f *fn) accept(event string) {
	if f.self == nil {
		f.line("%s.Publish(%s)", creation, event)
		return
	}
	f.line("self.%s = append(self.%[1]s, %s)", eventsField, event)
}

// cancel writes a cancellation: in a method of an entity the text of the cancellation joins the events of the instance, which the commit of the method applies with the state, and elsewhere the unit of the stream withdraws the pending events in an invocation.
func (f *fn) cancel(c *check.Cancellation, x *syntax.Call) attempt {
	arg := x.Args[0].Value
	kt := f.e.t.Type(f.e.t.OrderingKey(c.Event.Decl.(*syntax.Event)).Type)
	key := f.e.display(kt, f.e.convert(f.e.p.TypeOf(arg), kt, f.operands([]syntax.Expr{arg})[0]))
	unit := streamName(c.Stream.Module, c.Stream.Name)
	if c.Entity {
		f.accept(fmt.Sprintf("%s.EncodeCancel(%q, %s)", unit, eventName(c.Event), key))
		return attempt{}
	}
	a := attempt{err: f.temp(), callee: unitOperation}
	f.line("_, %s := %s.Call(%s, %q, true, []any{%q, %s})", a.err, invocation, locator(f.e.locatorOf(c.Stream)), stream.CancelOperation, eventName(c.Event), key)
	return a
}

// streamOperation writes an operation of a stream on a reactor, which the unit of the stream performs on the consumer of the reactor.
func (f *fn) streamOperation(op *check.StreamOperation, x *syntax.Call, keep bool) attempt {
	a := attempt{err: f.temp(), callee: unitOperation}
	results := f.e.p.Results(x)
	values, method := "_", stream.RewindOperation
	if op.Name == check.LagOperation {
		method = stream.LagOperation
	}
	if keep && len(results) > 0 {
		values = f.temp()
	}
	consumer := f.e.consumerName(op.Reactor.Decl.(*syntax.Func))
	f.line("%s, %s := %s.Call(%s, %q, %t, []any{%q})", values, a.err, invocation, locator(f.e.locatorOf(op.Stream)), method, op.Name == check.RewindOperation, consumer)
	if values != "_" {
		a.results = f.unboxed(values, a.err, results)
	}
	return a
}

// eventMatch writes a match on a value of a stream as a switch on the event that the value holds, where the variable of an arm is a copy of the value of its event.
func (f *fn) eventMatch(s *syntax.Match) {
	subject := f.stableExpr(s.Subject)
	f.line("switch {")
	for _, arm := range s.Arms {
		switch arm.Kind {
		case syntax.TypedArm:
			t := f.e.t.Type(arm.Type)
			ev := f.e.entry(t)
			held := "*" + subject + "." + fieldName(eventName(ev))
			f.line("case %s.%s != nil:", subject, fieldName(eventName(ev)))
			f.armBody(arm, f.e.clone(t, "("+held+")"), true)
		case syntax.AnyArm:
			f.line("default:")
			f.armBody(arm, "", false)
		default:
			panic(fmt.Sprintf("gen: unexpected arm kind %d in a match on events", arm.Kind))
		}
	}
	f.line("}")
}

// addressed returns the methods that a message of the program has as its destination.
func (e *emitter) addressed() map[*syntax.Func]bool {
	if e.messages != nil {
		return e.messages
	}
	e.messages = map[*syntax.Func]bool{}
	for _, f := range e.p.Files {
		syntax.Inspect(f, func(n syntax.Node) bool {
			if x, ok := n.(syntax.Expr); ok && check.Message(x) {
				if k := e.p.CalleeOf(x); k != nil && k.Func() != nil {
					e.messages[k.Func()] = true
				}
			}
			return true
		})
	}
	return e.messages
}

// accepting writes, after the published form of a method that a message has as its destination, the method of its unit that accepts a message for it, which the runtime replaces with the placement of the message on the channel of the unit.
func (e *emitter) accepting(out *strings.Builder, m *syntax.Func) {
	if e.addressed()[m] {
		fmt.Fprintf(out, "{Name: %q, Mutates: true, Invoke: func(rlr.Invocation, []any) ([]any, error) {\nreturn nil, nil\n}},\n", m.Name+acceptSuffix)
	}
}
