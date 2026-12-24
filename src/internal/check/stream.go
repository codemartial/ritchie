// This file types the forms of streams and messages: a publication with its delay or
// its period, a cancellation of the pending events of an ordering key, an operation
// of a stream on a consumer, and a message to a method of a service or of an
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

// Publication is what a publication statement publishes.
type Publication struct {
	Stream *resolve.Entry
	Entity bool
}

// Cancellation is what a cancellation withdraws.
type Cancellation struct {
	Stream *resolve.Entry
	Event  *resolve.Entry
	Entity bool
}

// StreamOperation is one operation of a stream on a consumer: the stream, the consumer, and the name of the operation.
type StreamOperation struct {
	Stream   *resolve.Entry
	Consumer *resolve.Entry
	Name     string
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

// Consumer reports whether a routine is a consumer.
func Consumer(fn *syntax.Func) bool { return fn != nil && fn.Consumes != nil }

// publish types a publication statement, whose stream belongs to the module of the statement.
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
	c.p.publications[x] = &Publication{Stream: e, Entity: entity}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: e, remote: !entity, mutates: true})
	c.p.results[x] = nil
	return true
}

// cancellation types a cancellation, which withdraws the pending events of one event with one ordering key.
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
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a cancellation takes one argument without a name. Pass the ordering key of the delayed events, as in "+diagnostics.Code(syntax.Print(owner)+"."+syntax.CancelCall+"(key)"))
		return nil, false
	}
	key := c.p.Table.OrderingKey(ev.Decl.(*syntax.Event))
	if key == nil {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a cancellation withdraws the delayed events of one ordering key, and the event "+diagnostics.Code(event)+" declares no ordering key")
		return nil, false
	}
	want := c.p.Table.Type(key.Type)
	entity := r.entry != nil && r.entry.Routine == resolve.EntityMethod
	if c.assign(x.Args[0].Value, sc, r, want) == nil {
		return nil, false
	}
	c.p.cancellations[x] = &Cancellation{Stream: s, Event: ev, Entity: entity}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: s, remote: !entity, mutates: true})
	c.p.results[x] = nil
	return nil, true
}

// streamOperation types an operation of a stream on a consumer.
func (c *checker) streamOperation(x *syntax.Call, member *syntax.Name, stream *resolve.Entry, r *routine) ([]syntax.Type, bool) {
	name := strings.TrimSuffix(stream.Name, syntax.Emits.String())
	if stream.Changes() {
		name = stream.Name
	}
	form := "a stream has no other operations than " + diagnostics.Code(RewindOperation) + " and " + diagnostics.Code(LagOperation) + ". Call one on a consumer of the module, as in " + diagnostics.Code(stream.Name+"."+RewindOperation+"(@Billing.charge)")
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
	if !Consumer(fn) || m.Module != r.module {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the module declares no consumer "+written+", and "+diagnostics.Code(member.Name)+" takes a consumer of the calling module")
		return nil, false
	}
	consumed, _ := c.p.Table.Type(fn.Consumes).(*syntax.Named)
	if consumed == nil || consumed.Module != stream.Module || consumed.Name != stream.Name {
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the consumer "+written+" consumes another stream than "+diagnostics.Code(name))
		return nil, false
	}
	c.attach(ep, endpoint)
	c.p.endpoints[ep] = m
	c.p.streamOps[x] = &StreamOperation{Stream: stream, Consumer: m, Name: member.Name}
	c.edge(r, x, &callee{kind: syntax.ServiceMethod, entry: stream, remote: true, mutates: member.Name == RewindOperation})
	var results []syntax.Type
	if member.Name == LagOperation {
		results = []syntax.Type{intType}
	}
	c.p.results[x] = results
	return results, true
}

// addressed checks the destination of a message.
func (c *checker) addressed(x syntax.Expr, e *resolve.Entry, fn *syntax.Func) bool {
	switch {
	case e.Routine != resolve.ServiceMethod && e.Routine != resolve.EntityMethod:
		c.faultAt(x, diagnostics.UnsupportedSyntax, "a message has a method of a service or of an entity as its destination, and "+diagnostics.Code(fn.Name)+" is neither")
	case c.consumer(e):
		c.faultAt(x, diagnostics.UnsupportedSyntax, diagnostics.Code(fn.Name)+" is a consumer, which the runtime activates with the events of its stream and no program sends a message to")
	case strings.HasPrefix(fn.Name, "_"):
		c.faultAt(x, diagnostics.UnsupportedSyntax, "the method "+diagnostics.Code(fn.Name)+" is private, and a message has a published method as its destination")
	default:
		return true
	}
	return false
}
