// This file serves a stream as a unit of its own kind: the operations that publish
// an event at once, after a delay, or once per period, cancel the pending events of
// an ordering key, rewind a consumer, and return its lag, the text of an event or of
// a cancellation that an entity method adds to its commit, and the consumers that
// the log activates.
package stream

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync/atomic"

	"ritchie.dev/rlr"
	"ritchie.dev/rlr/store"
)

const (
	PublishOperation = "publish_"
	AfterOperation   = "publishAfter_"
	EveryOperation   = "publishEvery_"
	CancelOperation  = "cancel_"
	RewindOperation  = "rewind_"
	LagOperation     = "lag_"
)

// Event describes one event of a stream to the runtime.
type Event struct {
	Name   string
	Key    string
	Decode rlr.Decoder[any]
	Whole  func(value any) any
}

// Spec describes a stream to the runtime, where Name is the name under which the event log holds its events.
type Spec struct {
	Name   string
	Events []Event
}

// Unit is one stream of a program over the event log, which serves no operation before Open.
type Unit struct {
	name   string
	events map[string]Event
	log    *Log
}

// New returns the unit of a stream.
//
//go:noinline
func New(s Spec) *Unit {
	u := &Unit{name: s.Name, events: map[string]Event{}}
	for _, e := range s.Events {
		u.events[e.Name] = e
	}
	return u
}

// Open binds the unit to the event log of the program.
//
//go:noinline
func (u *Unit) Open(l *Log) { u.log = l }

// envelope returns the publication of a value of an event.
func (u *Unit) envelope(event string, value any) (store.Publication, error) {
	e, declared := u.events[event]
	if !declared {
		return store.Publication{}, errors.New("the stream " + u.name + " declares no event " + event)
	}
	payload, err := rlr.JSON(value)
	if err != nil {
		return store.Publication{}, err
	}
	key, err := Key(payload, e.Key)
	return store.Publication{Stream: u.name, Event: event, Key: key, Keyed: e.Key != "", Payload: json.RawMessage(payload)}, err
}

// cancellation returns the cancellation of the pending events of an event with an ordering key.
func (u *Unit) cancellation(event string, key any) (store.Publication, error) {
	raw, err := rlr.JSON(key)
	if err != nil {
		return store.Publication{}, err
	}
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	return store.Publication{Stream: u.name, Event: event, Key: text, Keyed: true, Cancel: true, Payload: json.RawMessage("null")}, nil
}

var turns atomic.Int64

// text returns the text of a publication or of a cancellation with its turn among those of this process.
func text(e store.Publication, err error) string {
	if err == nil {
		e.Turn = turns.Add(1)
		var out []byte
		if out, err = json.Marshal(e); err == nil {
			return string(out)
		}
	}
	report("the event log failed: " + err.Error())
	return ""
}

// Encode returns the text of the publication of a value of an event in an entity method.
func (u *Unit) Encode(event string, value any) string {
	return text(u.envelope(event, value))
}

// EncodeAfter returns the text of the publication of a value of an event in an entity method.
func (u *Unit) EncodeAfter(event string, value any, after rlr.Duration) string {
	e, err := u.envelope(event, value)
	e.After = delay(after)
	return text(e, err)
}

// EncodeEvery returns the text of the publication of a value of an event in an entity method.
func (u *Unit) EncodeEvery(event string, value any, every rlr.Duration) string {
	e, err := u.envelope(event, value)
	e.Every = delay(every)
	return text(e, err)
}

// EncodeCancel returns the text of the cancellation of the pending events of an event with an ordering key.
func (u *Unit) EncodeCancel(event string, key any) string {
	return text(u.cancellation(event, key))
}

// publish returns the operation that publishes a value of an event.
func (u *Unit) publish(name string, later func(e *store.Publication, span int64)) rlr.Method {
	return rlr.Method{Name: name, Mutates: true, Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
		e, err := u.envelope(args[0].(string), args[1])
		if later != nil {
			later(&e, delay(args[2]))
		}
		if err == nil {
			err = u.log.Publish(context.Background(), e)
		}
		if err != nil {
			return nil, unavailable(err)
		}
		return nil, nil
	}}
}

// Operations returns the methods of the unit of the stream.
func (u *Unit) Operations() []rlr.Method {
	return []rlr.Method{
		u.publish(PublishOperation, nil),
		u.publish(AfterOperation, func(e *store.Publication, span int64) { e.After = span }),
		u.publish(EveryOperation, func(e *store.Publication, span int64) { e.Every = span }),
		{Name: CancelOperation, Mutates: true, Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
			e, err := u.cancellation(args[0].(string), args[1])
			if err == nil {
				err = u.log.Publish(context.Background(), e)
			}
			if err != nil {
				return nil, unavailable(err)
			}
			return nil, nil
		}},
		{Name: RewindOperation, Mutates: true, Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
			if err := u.log.Rewind(context.Background(), args[0].(string)); err != nil {
				return nil, unavailable(err)
			}
			return nil, nil
		}},
		{Name: LagOperation, Private: true, Invoke: func(_ rlr.Invocation, args []any) ([]any, error) {
			n, err := u.log.Lag(context.Background(), args[0].(string))
			if err != nil {
				return nil, unavailable(err)
			}
			return []any{n}, nil
		}},
	}
}

// Consumer is one service method of a program that the runtime activates with the events of a stream.
type Consumer struct {
	Name    string
	Locator rlr.Locator
	Method  string
	Mutates bool
	Stream  *Unit
	Event   string
}

// React arranges that the application starts the consumers of a program after its units are constructed.
func (l *Log) React(app *rlr.Application, consumers []Consumer) {
	for _, c := range consumers {
		l.consumed[c.Stream.name] = true
	}
	before := app.Started
	app.Started = func(activate rlr.Activate) {
		if before != nil {
			before(activate)
		}
		for _, c := range consumers {
			run := func(e store.Event) (string, bool) {
				event, declared := c.Stream.events[e.Event]
				if !declared {
					return "", false
				}
				value, err := rlr.Decode(rlr.Raw(e.Payload), event.Decode)
				if err != nil {
					return "unreadable payload: " + err.Error(), false
				}
				if c.Event == "" && event.Whole != nil {
					value = event.Whole(value)
				}
				failure, category := activate(c.Locator, c.Method, c.Mutates, []any{value}, l.Deadline)
				return failure, failure != "" && category != rlr.Verdict
			}
			if err := l.Consume(c.Name, c.Stream.name, c.Event, run); err != nil {
				report("cannot start the consumer " + c.Name + ": " + err.Error())
				os.Exit(2)
			}
		}
	}
}
