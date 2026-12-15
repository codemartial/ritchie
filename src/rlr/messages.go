// This file implements messaging: a bounded channel of messages and workers per
// destination unit, acknowledgement when a message is on the channel, and the
// settlement of each message by the workers.
package rlr

import (
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	MessageCapacityEnv = "RITCHIE_MESSAGE_CAPACITY"
	MessageWorkersEnv  = "RITCHIE_MESSAGE_WORKERS"

	defaultMessageCapacity = 64
	defaultMessageWorkers  = 4
	messageSuffix          = "_send_"
	messageAttempts        = 5
	messageBudget          = 30 * time.Second
)

// message is one accepted message: the method of its destination, the copied arguments, and the identity of the send, which every attempt of the message carries.
type message struct {
	dst      Locator
	method   string
	mutates  bool
	args     []any
	identity string
}

// messenger holds the message channels of the units of a process, where pending counts the messages that are on a channel or executing, accepted counts every message that a channel accepted, and each change of pending is broadcast on cond.
type messenger struct {
	pause    time.Duration
	activate Activate

	mu       sync.Mutex
	cond     *sync.Cond
	pending  int
	accepted uint64
}

// bindMessages replaces each method of a unit whose name ends with the message suffix with the acceptance of a message for the method of the same name without the suffix, where a message is placed on the channel of the unit, which holds capacity messages and has workers that wait for the activation function of the messenger, and a full channel raises Rejected!.
func bindMessages(app *Application, capacity, workers int) *messenger {
	m := &messenger{pause: 50 * time.Millisecond}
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
			spec.Methods[j].Invoke = func(inv Invocation, args []any) ([]any, error) {
				m.mu.Lock()
				defer m.mu.Unlock()
				select {
				case channel <- message{dst: dst, method: name, mutates: mutates, args: args, identity: inv.Identity()}:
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

// work executes the messages of one channel: it activates the method, attempts a technical failure again after a pause that doubles up to the limit of attempts, and reports an abandoned message and a message that ended in an error on the diagnostic output.
func (m *messenger) work(channel chan message) {
	m.mu.Lock()
	for m.activate == nil {
		m.cond.Wait()
	}
	activate := m.activate
	m.mu.Unlock()
	for msg := range channel {
		failure, category := activate(msg.dst, msg.method, msg.mutates, msg.args, messageBudget, msg.identity)
		pause := m.pause
		for attempt := 1; failure != "" && category != Verdict && attempt < messageAttempts; attempt++ {
			time.Sleep(pause)
			pause *= 2
			failure, category = activate(msg.dst, msg.method, msg.mutates, msg.args, messageBudget, msg.identity)
		}
		where := strings.TrimPrefix(msg.dst.Unit, "@") + "." + msg.method
		switch {
		case failure != "" && category != Verdict:
			io.WriteString(Diag, "ritchie runtime: the message to "+where+" is abandoned after "+strconv.Itoa(messageAttempts)+" attempts: "+failure+"\n")
		case failure != "":
			io.WriteString(Diag, "ritchie runtime: the message to "+where+" ended with "+failure+"\n")
		}
		m.mu.Lock()
		m.pending--
		m.cond.Broadcast()
		m.mu.Unlock()
	}
}

// settle returns when no message is on a channel or executing, and returns the count of the messages that the channels have accepted.
func (m *messenger) settle() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	for m.pending > 0 {
		m.cond.Wait()
	}
	return m.accepted
}

// quiesce returns when no message is pending and the other work of the application has ended, repeating both waits until they pass without a new message, because the work of one starts work of the other.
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
