// This file types the forms of streams and messages: a publication with its delay or
// its period, a cancellation of the pending events of an ordering key, an operation
// of a stream on a reactor, and a message to a method of a service or of an
// entity.
package check

import (
	"cmp"
	"fmt"
	"strings"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

const (
	RewindOperation = "rewind"
	LagOperation    = "lag"
)

// Publication is what a publication statement publishes: the stream, and whether the statement stands in a method of an entity, whose commit accepts the event with the state of the instance.
type Publication struct {
	Stream *resolve.Entry
	Entity bool
}

// Cancellation is what a cancellation withdraws: the pending events of one event of a stream with one ordering key, and whether the call stands in a method of an entity, whose commit performs the cancellation with the state of the instance.
type Cancellation struct {
	Stream *resolve.Entry
	Event  *resolve.Entry
	Entity bool
}

// StreamOperation is one operation of a stream on a reactor: the stream, the reactor, and the name of the operation.
type StreamOperation struct {
	Stream  *resolve.Entry
	Reactor *resolve.Entry
	Name    string
}

// Publication returns what a publication statement publishes, or nil.
func (p *Program) Publication(x *syntax.Publish) *Publication { return p.publications[x] }

// Cancellation returns what a call cancels, or nil for any other call.
func (p *Program) Cancellation(x syntax.Expr) *Cancellation {
	call, ok := x.(*syntax.Call)
	if !ok {
		return nil
	}
	return p.cancellations[call]
}

// StreamOperation returns the operation of a stream that a call performs, or nil for any other call.
func (p *Program) StreamOperation(x syntax.Expr) *StreamOperation {
	call, ok := x.(*syntax.Call)
	if !ok {
		return nil
	}
	return p.streamOps[call]
}

// Message reports whether an expression sends a message.
func Message(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.MethodCall:
		return x.Message
	case *syntax.ServiceCall:
		return x.Message
	}
	return false
}

// Reactor reports whether a routine is a reactor.
func Reactor(fn *syntax.Func) bool { return fn != nil && fn.Consumes != nil }

// publish types a publication statement, whose stream belongs to the module of the statement, whose value has the type of the stream or of one of its events, and whose delay or period is a Duration, where the ordering key of an event that an entity method publishes is absent or has the identity of that entity as its type, because the key is the identifier of an instance of the transaction.
func (c *checker) publish(x *syntax.Publish, sc *scope, r *routine) bool {
	name := strings.TrimSuffix(x.Stream.Name, syntax.Emits.String())
	if x.Stream.Module != "" && x.Stream.Module != r.module {
		c.faultAt(x.Stream, diagnostics.ModuleUnpublished, "only the module that declares a stream publishes to it")
		return false
	}
	e := c.p.Table.Lookup(cmp.Or(x.Stream.Module, r.module), x.Stream.Name)
	if e == nil || e.Kind != resolve.StreamKind {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the module declares no stream "+diagnostics.Code(name)+", and only the module that declares a stream publishes to it")
		return false
	}
	stream := c.resolveType(x.Stream, r.module)
	got := c.TypeOf(x.Value, sc, r, nil)
	if stream == nil || got == nil {
		return false
	}
	if !Same(got, stream) && !c.p.eventOf(got, stream) {
		c.faultAt(x.Value, diagnostics.TypeMismatch, fmt.Sprintf("a value of type %s cannot be published where a value of %s or of one of its events is required", show(got), show(stream)))
		return false
	}
	if x.Delay != nil && c.assign(x.Delay, sc, r, named("Duration")) == nil {
		return false
	}
	entity := r.entry != nil && r.entry.Routine == resolve.EntityMethod
	if entity {
		if !c.keyed(x, got, r.entry.Owner) {
			return false
		}
	}
	c.p.publications[x] = &Publication{Stream: e, Entity: entity}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: e, remote: !entity, mutates: true})
	c.p.results[x] = nil
	return true
}

// keyed reports whether an event that a method of an entity publishes can have the identifier of an instance of the transaction as its ordering key, which holds for an event without a declared key and for one whose key has the identity of the entity as its type.
func (c *checker) keyed(x *syntax.Publish, got syntax.Type, entity *resolve.Entry) bool {
	n, ok := got.(*syntax.Named)
	if !ok {
		return true
	}
	ev := c.p.Table.Lookup(n.Module, n.Name)
	if ev == nil || ev.Kind != resolve.EventKind {
		return true
	}
	decl := ev.Decl.(*syntax.Event)
	key := c.p.Table.OrderingKey(decl)
	if key == nil {
		return true
	}
	t, named := c.p.Table.Type(key.Type).(*syntax.Named)
	if named && t.Module == entity.Module && t.Name == entity.Name+"#" {
		return true
	}
	c.faultAt(x, diagnostics.UnsupportedSyntax, fmt.Sprintf("an event that a method of %s publishes has the identifier of an instance of its transaction as its ordering key, and the key %s of %s has the type %s", diagnostics.Code(entity.Name), diagnostics.Code(key.Name), diagnostics.Code(decl.Name), diagnostics.Code(syntax.Print(key.Type))))
	return false
}

// cancellation types a cancellation, which withdraws the pending events of one event of a stream of the calling module with one ordering key: the event declares an ordering key, the one argument has the type of that key, and in a method of an entity the key has the identity of that entity as its type, because the cancellation commits with the state of an instance of the transaction.
func (c *checker) cancellation(x *syntax.Call, member *syntax.Name, sc *scope, r *routine) ([]syntax.Type, bool) {
	owner := member.Owner.(*syntax.Named)
	stream, event, _ := strings.Cut(owner.Name, syntax.Emits.String())
	if owner.Module != "" && owner.Module != r.module {
		c.faultAt(owner, diagnostics.ModuleUnpublished, "only the module that declares a stream cancels its delayed events")
		return nil, false
	}
	s := c.p.Table.Lookup(r.module, stream+syntax.Emits.String())
	if s == nil || s.Kind != resolve.StreamKind {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the module declares no stream "+diagnostics.Code(stream)+", and only the module that declares a stream cancels its delayed events")
		return nil, false
	}
	ev := c.p.Table.Lookup(r.module, owner.Name)
	if ev == nil || ev.Kind != resolve.EventKind {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the stream "+diagnostics.Code(stream)+" declares no event "+diagnostics.Code(event))
		return nil, false
	}
	if len(x.Args) != 1 || x.Args[0].Name != "" {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a cancellation takes the ordering key of the delayed events it withdraws, as in "+diagnostics.Code(syntax.Print(owner)+"."+syntax.CancelCall+"(key)"))
		return nil, false
	}
	key := c.p.Table.OrderingKey(ev.Decl.(*syntax.Event))
	if key == nil {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a cancellation withdraws the delayed events of one ordering key, and the event "+diagnostics.Code(event)+" declares no ordering key")
		return nil, false
	}
	want := c.p.Table.Type(key.Type)
	entity := r.entry != nil && r.entry.Routine == resolve.EntityMethod
	if entity {
		if t, isNamed := want.(*syntax.Named); !isNamed || t.Module != r.entry.Owner.Module || t.Name != r.entry.Owner.Name+"#" {
			c.faultAt(x, diagnostics.UnsupportedSyntax, fmt.Sprintf("a method of %s cancels the delayed events of an instance of its transaction, and the key %s of %s has the type %s", diagnostics.Code(r.entry.Owner.Name), diagnostics.Code(key.Name), diagnostics.Code(event), diagnostics.Code(syntax.Print(key.Type))))
			return nil, false
		}
	}
	if c.assign(x.Args[0].Value, sc, r, want) == nil {
		return nil, false
	}
	c.p.cancellations[x] = &Cancellation{Stream: s, Event: ev, Entity: entity}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: s, remote: !entity, mutates: true})
	c.p.results[x] = nil
	return nil, true
}

// streamOperation types an operation of a stream on a reactor: the operation is rewind or lag, its one argument states a reactor of the calling module, and that reactor consumes the stream, where lag yields the count of the retained events that the consumer has not settled.
func (c *checker) streamOperation(x *syntax.Call, member *syntax.Name, stream *resolve.Entry, r *routine) ([]syntax.Type, bool) {
	name := strings.TrimSuffix(stream.Name, syntax.Emits.String())
	if stream.Changes() {
		name = stream.Name
	}
	form := "a stream has the operations " + diagnostics.Code(RewindOperation) + " and " + diagnostics.Code(LagOperation) + ", each on a reactor of the module, as in " + diagnostics.Code(stream.Name+"."+RewindOperation+"(@Billing.charge)")
	if member.Name != RewindOperation && member.Name != LagOperation {
		c.faultName(member, member.Owner.Where().End, member.Name, diagnostics.UnsupportedSyntax, form)
		return nil, false
	}
	var ep *syntax.Endpoint
	if len(x.Args) == 1 && x.Args[0].Name == "" {
		ep, _ = x.Args[0].Value.(*syntax.Endpoint)
	}
	if ep == nil {
		c.faultAt(x, diagnostics.UnsupportedSyntax, form)
		return nil, false
	}
	service := c.resolveType(ep.Service, r.module)
	if service == nil {
		return nil, false
	}
	written := diagnostics.Code(syntax.Print(ep.Service) + "." + ep.Name)
	m := c.p.Table.Method(service, ep.Name)
	var fn *syntax.Func
	if m != nil {
		fn, _ = m.Decl.(*syntax.Func)
	}
	if !Reactor(fn) || m.Module != r.module {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the module declares no reactor "+written+", and "+diagnostics.Code(member.Name)+" takes a reactor of the calling module")
		return nil, false
	}
	consumed, _ := c.p.Table.Type(fn.Consumes).(*syntax.Named)
	if consumed == nil || consumed.Module != stream.Module || consumed.Name != stream.Name {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the reactor "+written+" consumes another stream than "+diagnostics.Code(name))
		return nil, false
	}
	c.attach(ep, endpoint)
	c.p.endpoints[ep] = m
	c.p.streamOps[x] = &StreamOperation{Stream: stream, Reactor: m, Name: member.Name}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: stream, remote: true, mutates: member.Name == RewindOperation})
	var results []syntax.Type
	if member.Name == LagOperation {
		results = []syntax.Type{intType}
	}
	c.p.results[x] = results
	return results, true
}

// addressed checks the destination of a message: a method of a service or of an entity that is no reactor and is published, because the unit of the destination accepts the message.
func (c *checker) addressed(x syntax.Expr, e *resolve.Entry, fn *syntax.Func) bool {
	switch {
	case e.Routine != resolve.ServiceMethod && e.Routine != resolve.EntityMethod:
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a message has a method of a service or of an entity as its destination, and "+diagnostics.Code(fn.Name)+" is neither")
	case c.reactor(e):
		c.faultAt(x, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is a reactor, which the runtime activates with the events of its stream and no program sends a message to")
	case strings.HasPrefix(fn.Name, "_"):
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the method "+diagnostics.Code(fn.Name)+" is private, and a message has a published method as its destination")
	default:
		return true
	}
	return false
}
