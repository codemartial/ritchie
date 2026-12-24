// This file is the language side of a unit boundary for calling and serving services.
package rlr

import (
	"errors"
	"os"
	"strconv"
	"time"

	"ritchie.dev/rlr/mesh"
)

// Locator names a logical unit independently of process.
type Locator = mesh.Locator

const (
	EntryBudgetEnv   = mesh.EntryBudgetEnv
	HopLossEnv       = mesh.HopLossEnv
	OutboundLimitEnv = "RITCHIE_OUTBOUND_CALL_CONCURRENCY_LIMIT"
	LogLevelEnv      = "RITCHIE_LOG_LEVEL"
	PanicEnv         = mesh.PanicEnv
)

const DefaultLogLevel = terminalLevel

// settings are the operational limits and the reporting level that the application reads once at startup.
type settings struct {
	limit    int
	level    int
	capacity int
	workers  int
}

// readSettings reads the operational limits and the reporting level from the environment.
func readSettings() (settings, error) {
	s := settings{limit: mesh.DefaultLimit, level: DefaultLogLevel, capacity: DefaultMessageCapacity, workers: DefaultMessageWorkers}
	for name, target := range map[string]*int{MessageCapacityEnv: &s.capacity, MessageWorkersEnv: &s.workers} {
		if text, set := os.LookupEnv(name); set {
			n, err := strconv.Atoi(text)
			if err != nil || n <= 0 {
				return s, errors.New(name + " is not a positive integer")
			}
			*target = n
		}
	}
	for _, name := range []string{EntryBudgetEnv, HopLossEnv} {
		if _, _, err := mesh.Milliseconds(name); err != nil {
			return s, err
		}
	}
	if text, set := os.LookupEnv(OutboundLimitEnv); set {
		n, err := strconv.Atoi(text)
		if err != nil || n <= 0 {
			return s, errors.New(OutboundLimitEnv + " is not a positive integer")
		}
		s.limit = n
	}
	if text, set := os.LookupEnv(LogLevelEnv); set {
		n, err := strconv.Atoi(text)
		if err != nil || n < 0 || n > recoveryLevel {
			return s, errors.New(LogLevelEnv + " is not a level from 0 to 3")
		}
		s.level = n
	}
	return s, nil
}

// Method is one service method as the generated program publishes it.
type Method struct {
	Name    string
	Mutates bool
	Private bool
	Invoke  func(inv Invocation, args []any) ([]any, error)
	Decode  Decoder[[]any]
	Encode  func(results []any) []any
	Results Decoder[[]any]
}

// Units returns the specifications that the functions of a generated program build, in their order.
func Units(specs []func() UnitSpec) []UnitSpec {
	out := make([]UnitSpec, len(specs))
	for i, spec := range specs {
		out[i] = spec()
	}
	return out
}

// UnitSpec is one resident unit of the compiled inventory whose Route is the module component of its external routes.
type UnitSpec struct {
	Locator Locator
	Module  string
	Kind    string
	Route   string
	Methods []Method
	Calls   []Locator
}

// Application is a compiled program with resident units.
type Application struct {
	Module  string
	Main    func(inv Invocation) error
	Stack   string
	Gated   bool
	Units   []UnitSpec
	Started func(Activate)
	Settle  func()
	Close   func()
}

// Activate invokes a method of a unit as an external trigger under a budget.
type Activate func(dst Locator, method string, mutates bool, args []any, budget time.Duration) (failure string, category Category)

func newRuntime(app Application, host func([]mesh.Hosted) mesh.Realization) *mesh.Runtime {
	specs := make([]mesh.UnitSpec, len(app.Units))
	for i, u := range app.Units {
		specs[i] = mesh.UnitSpec{Locator: u.Locator, Handler: handler(u), Entity: u.Kind == "entity"}
	}
	rt := mesh.New(specs, host, Diag)
	rt.Outcome = OutcomeName
	rt.Alters = alters
	return rt
}

// alters reports whether a mutating call may have altered state, which a request failure or an entity error excludes.
func alters(r mesh.Response, entity bool) bool {
	name := OutcomeName(r, true)
	switch CategoryOf(name) {
	case RequestFailure:
		return false
	case ResponseFailure:
		return true
	}
	return name == "" || !entity
}

// handler serves one unit by finding the method and reporting an escaping error once at the service level.
func handler(u UnitSpec) mesh.Handler {
	methods := make(map[string]Method, len(u.Methods))
	for _, m := range u.Methods {
		methods[m.Name] = m
	}
	module := u.Module
	return func(inv *mesh.Invocation, req mesh.Request) mesh.AppResponse {
		m, found := methods[req.Method]
		if !found {
			return mesh.AppResponse{Rejected: true}
		}
		scope := newScope(inv)
		scope.wants, scope.later = req.Wants, req.Later
		results, err := m.Invoke(scope, req.Args)
		if err != nil {
			if !stopped(inv) {
				report(serviceLevel, module, err.(RitchieError))
			}
			if inv.Altered() && CategoryOf(outcomeName(err)) == RequestFailure {
				return mesh.AppResponse{Err: NewError(Unverified.TypeID(), nil)}
			}
			return mesh.AppResponse{Err: err}
		}
		return mesh.AppResponse{Results: results, Held: scope.given, Stale: scope.stale}
	}
}

// stopped reports whether the cancel signal of the caller of an invocation has arrived.
func stopped(inv *mesh.Invocation) bool {
	select {
	case <-inv.Stopped():
		return true
	default:
		return false
	}
}

// failureOf is the error a caller receives for a response or nil when the response carries a result.
func failureOf(r mesh.Response, mutates bool) error {
	switch mesh.OutcomeOf(r, mutates) {
	case mesh.Unavailable:
		return NewError(Unavailable.TypeID(), nil)
	case mesh.Lapsed:
		if mutates {
			return NewError(Unmodified.TypeID(), nil)
		}
		return NewError(Cancelled.TypeID(), nil)
	case mesh.NoResponse:
		return NewError(Cancelled.TypeID(), nil)
	case mesh.Unknown:
		return NewError(Unverified.TypeID(), nil)
	}
	if r.AppResponse.Rejected {
		return NewError(Rejected.TypeID(), nil)
	}
	return r.AppResponse.Err
}

// Arrive is the error of a service call as the calling routine at loc receives it.
//
//go:noinline
func Arrive(err error, module string, loc LocationID, raiser string) RitchieError {
	e := err.(RitchieError)
	if !e.raised {
		e = Raise(e, loc, raiser)
		e.arrived = true
		return e
	}
	return Cross(e, module)
}

// Executed is the error of an execution of an entity method as the unit of the entity returns it.
//
//go:noinline
func Executed(err error, loc LocationID, raiser string) error {
	e, ok := errors.AsType[RitchieError](err)
	switch {
	case !ok:
		return err
	case e.raised:
		return e
	}
	return Raise(e, loc, raiser)
}

// Leave is the error of a service call as it leaves the calling routine at loc.
//
//go:noinline
func Leave(e RitchieError, loc LocationID) RitchieError {
	if e.arrived {
		e.arrived = false
		return e
	}
	return Bubble(e, loc)
}

// Category is the outcome category of a call outcome that the caller acts on.
type Category uint8

const (
	Verdict Category = iota
	RequestFailure
	ResponseFailure
)

// CategoryOf is the outcome category of a call with a response whose error has the catalog or declared name.
func CategoryOf(name string) Category {
	switch name {
	case Unavailable.Name(), Conflict.Name(), Unmodified.Name(), Cancelled.Name():
		return RequestFailure
	case Unverified.Name():
		return ResponseFailure
	}
	return Verdict
}

// NoResponseError is the name of the error of a sent call that settled without a usable outcome.
func NoResponseError(mutates bool) string {
	return OutcomeName(mesh.Response{}, mutates)
}

// OutcomeName is the name of the error that a caller receives for a response, or the empty name for a result.
func OutcomeName(r mesh.Response, mutates bool) string {
	return outcomeName(failureOf(r, mutates))
}

// outcomeName is the name of the error a caller receives, or the empty name for nil.
func outcomeName(err error) string {
	if err == nil {
		return ""
	}
	return errorTypes.at(err.(RitchieError).typ).Name
}
