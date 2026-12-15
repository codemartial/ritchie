// This file tests the message channels and their workers with an activation function
// that the tests control.
package rlr

import (
	"sync"
	"testing"
	"time"
)

// messagingUnit returns an application with one unit that has a method and the method that accepts a message for it.
func messagingUnit() Application {
	return Application{Units: []UnitSpec{{Locator: Locator{Unit: "@Audit"}, Methods: []Method{{Name: "record", Mutates: true}, {Name: "record" + messageSuffix}}}}}
}

func TestFullChannelRejectsMessage(t *testing.T) {
	app := messagingUnit()
	m := bindMessages(&app, 2, 1)
	m.pause = time.Millisecond
	send := app.Units[0].Methods[1].Invoke
	var rejected int
	for i := range 5 {
		if _, err := send(nil, []any{i}); err != nil {
			if outcomeName(err) != Rejected.Name() {
				t.Fatalf("the send raised %s", outcomeName(err))
			}
			rejected++
		}
	}
	if rejected != 3 {
		t.Errorf("%d sends were rejected at a capacity of 2 before the workers started, want 3", rejected)
	}
	var mu sync.Mutex
	var received []any
	m.start(func(dst Locator, method string, mutates bool, args []any, _ time.Duration, _ string) (string, Category) {
		mu.Lock()
		defer mu.Unlock()
		if dst.Unit != "@Audit" || method != "record" || !mutates {
			t.Errorf("activated %s.%s with mutates %t", dst.Unit, method, mutates)
		}
		received = append(received, args[0])
		return "", Verdict
	})
	m.quiesce(nil)
	mu.Lock()
	defer mu.Unlock()
	if len(received) != 2 || received[0] != 0 || received[1] != 1 {
		t.Errorf("the worker received %v, want [0 1]", received)
	}
}

func TestTechnicalFailureRetriesDomainNot(t *testing.T) {
	app := messagingUnit()
	m := bindMessages(&app, 8, 2)
	m.pause = time.Millisecond
	var mu sync.Mutex
	attempts := map[any]int{}
	m.start(func(_ Locator, _ string, _ bool, args []any, _ time.Duration, _ string) (string, Category) {
		mu.Lock()
		defer mu.Unlock()
		attempts[args[0]]++
		switch args[0] {
		case "domain":
			return "Bad!", Verdict
		case "down":
			return Unavailable.Name(), RequestFailure
		case "recovers":
			if attempts[args[0]] < 3 {
				return Unavailable.Name(), RequestFailure
			}
		}
		return "", Verdict
	})
	send := app.Units[0].Methods[1].Invoke
	for _, kind := range []string{"ok", "domain", "down", "recovers"} {
		if _, err := send(nil, []any{kind}); err != nil {
			t.Fatal(err)
		}
	}
	others := 0
	m.quiesce(func() { others++ })
	mu.Lock()
	defer mu.Unlock()
	if attempts["ok"] != 1 || attempts["domain"] != 1 || attempts["down"] != messageAttempts || attempts["recovers"] != 3 {
		t.Errorf("the attempts are %v", attempts)
	}
	if others == 0 {
		t.Error("the wait did not wait for the other work of the application")
	}
}
