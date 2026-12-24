// This file implements messaging: a bounded channel of messages and workers per
// destination unit, acknowledgement when a message is on the channel, and the
// settlement of each message by one execution of its method.
package rlr

import (
	"io"
	"strings"
	"sync"
	"time"
)

const (
	MessageCapacityEnv = "RITCHIE_MESSAGE_CAPACITY"
	MessageWorkersEnv  = "RITCHIE_MESSAGE_WORKERS"

	DefaultMessageCapacity = 64
	DefaultMessageWorkers  = 4

	messageSuffix = "_send_"
	messageBudget = 30 * time.Second
)

// message is one accepted message: the method of its destination and the copied arguments.
type message struct {
	dst     Locator
	method  string
	mutates bool
	args    []any
}

// messenger holds the message channels of the units of a process.
type messenger struct {
	activate Activate

	mu       sync.Mutex
	cond     *sync.Cond
	pending  int
	accepted uint64
}

// bindMessages replaces each method of a unit that accepts a message with the placement of the message.
func bindMessages(app *Application, capacity, workers int) *messenger {
	m := &messenger{}
	m.cond = sync.NewCond(&m.mu)
	for i := range app.Units {
		spec := &app.Units[i]
		mutating := map[string]bool{}
		for _, method := range spec.Methods {
			mutating[method.Name] = method.Mutates
		}
		var channel chan message
		for j := range spec.Methods {
			name, sends := strings.CutSuffix(spec.Methods[j].Name, messageSuffix)
			if !sends {
				continue
			}
			if channel == nil {
				channel = make(chan message, capacity)
				for range workers {
					go m.work(channel)
				}
			}
			dst, mutates := spec.Locator, mutating[name]
			spec.Methods[j].Invoke = func(_ Invocation, args []any) ([]any, error) {
				m.mu.Lock()
				defer m.mu.Unlock()
				select {
				case channel <- message{dst: dst, method: name, mutates: mutates, args: args}:
					m.pending++
					m.accepted++
					return nil, nil
				default:
					return nil, NewError(Rejected.TypeID(), nil)
				}
			}
		}
	}
	return m
}

// start gives the workers the function that activates a method.
func (m *messenger) start(activate Activate) {
	m.mu.Lock()
	m.activate = activate
	m.cond.Broadcast()
	m.mu.Unlock()
}

// work executes the method of each message of one channel once.
func (m *messenger) work(channel chan message) {
	m.mu.Lock()
	for m.activate == nil {
		m.cond.Wait()
	}
	activate := m.activate
	m.mu.Unlock()
	for msg := range channel {
		failure, category := activate(msg.dst, msg.method, msg.mutates, msg.args, messageBudget)
		where := strings.TrimPrefix(msg.dst.Unit, "@") + "." + msg.method
		switch {
		case failure != "" && category != Verdict:
			io.WriteString(Diag, "ritchie runtime: the message to "+where+" is abandoned: "+failure+"\n")
		case failure != "":
			io.WriteString(Diag, "ritchie runtime: the message to "+where+" ended with "+failure+"\n")
		}
		m.mu.Lock()
		m.pending--
		m.cond.Broadcast()
		m.mu.Unlock()
	}
}

// settle returns when no message is on a channel or executing, with the count of the messages accepted.
func (m *messenger) settle() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for m.pending > 0 {
		m.cond.Wait()
	}
	return m.accepted
}

// quiesce returns when no message is pending and the other work of the application has ended.
func (m *messenger) quiesce(others func()) {
	for {
		before := m.settle()
		if others != nil {
			others()
		}
		if m.settle() == before {
			return
		}
	}
}
