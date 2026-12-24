// This file tests the forms of streams and messages: the publication statement
// with its delay or its period, the cancellation, the message arrow, the operations
// of a stream, and the header of a consumer.
package syntax

import (
	"slices"
	"testing"
)

const streamForms = `Orders~> {
    Placed {
        Int number
    }
    Paid {
        Int number
    }
}

$Task {
    unique Int number
}

$Task.close() {
    Orders~>Paid { number: self.number }
}

@Desk.place(Int number) {
    Orders~>Placed { number: number }
    Orders~>Placed p = Orders~>Placed { number: number }
    Orders~> p
    Orders~>Placed { number: number } after 15m
    Orders~> p every wait(number)
    Orders~>Placed.cancel(number)
    $Task t = $Task[number: number] else create $Task {}
    t->close()
    @Desk->note(number)
    self->note(number)
    Orders~>.rewind(@Desk.placed)
    print(Orders~>.lag(@Desk.every), $Task~>.lag(@Desk.changed))
}

@Desk.note(Int number) {}

@Desk.placed(Placed e) <~ Orders {}

@Desk.every(e) <~ Orders {}

@Desk.changed(e) <~ $Task~> {}
`

func TestStreamFormsParseAndPrint(t *testing.T) {
	f, diags := parseText("case.ri", streamForms)
	if len(diags) > 0 {
		t.Fatal(describe(diags))
	}
	if got := Print(f); got != streamForms {
		t.Errorf("got\n%s\nwant\n%s", got, streamForms)
	}
	var published, cancelled, messages, consumers []string
	for _, d := range f.Decls {
		fn, ok := d.(*Func)
		if !ok {
			continue
		}
		if fn.Consumes != nil {
			consumers = append(consumers, fn.Name+" "+fn.Consumes.Name+" "+fn.Event()+" "+Print(fn.Params[0].Type))
		}
		Inspect(fn, func(n Node) bool {
			switch n := n.(type) {
			case *Publish:
				later := ""
				if n.Delay != nil {
					later = " " + n.Later() + " " + Print(n.Delay)
				}
				published = append(published, n.Stream.Name+" "+Print(n.Value)+later)
			case *Call:
				if callee, ok := n.Callee.(*Name); ok && EventType(callee.Owner) && callee.Name == CancelCall {
					cancelled = append(cancelled, Print(callee.Owner)+" "+Print(n.Args[0].Value))
				}
			case *MethodCall:
				if n.Message {
					messages = append(messages, Print(n))
				}
			case *ServiceCall:
				if n.Message {
					messages = append(messages, Print(n))
				}
			}
			return true
		})
	}
	facts := []struct {
		fact      string
		got, want []string
	}{
		{"the publications", published, []string{"Orders~> Orders~>Paid { number: self.number }", "Orders~> Orders~>Placed { number: number }", "Orders~> p", "Orders~> Orders~>Placed { number: number } after 15m", "Orders~> p every wait(number)"}},
		{"the cancellations", cancelled, []string{"Orders~>Placed number"}},
		{"the messages", messages, []string{"t->close()", "@Desk->note(number)", "self->note(number)"}},
		{"the consumers", consumers, []string{"placed Orders~> Placed Orders~>Placed", "every Orders~>  Orders~>", "changed $Task~>  $Task~>Changed"}},
	}
	for _, c := range facts {
		if !slices.Equal(c.got, c.want) {
			t.Errorf("%s are %q, want %q", c.fact, c.got, c.want)
		}
	}
}

func TestConsumerHeaderIsOneParamNoResult(t *testing.T) {
	const orders = "Orders~> {\n    Placed { Int number }\n}\n"
	rows := []struct{ fact, header string }{
		{"a consumer is a method of a service", "placed(Placed e) <~ Orders"},
		{"a consumer has one parameter", "@Desk.placed(Placed e, Int n) <~ Orders"},
		{"a consumer has a parameter", "@Desk.placed() <~ Orders"},
		{"the type of the parameter is the name of an event", "@Desk.placed(Orders~>Placed e) <~ Orders"},
		{"a consumer has no result", "@Desk.placed(Placed e) -> Int <~ Orders"},
		{"a consumer on a change stream declares its parameter without a type", "@Desk.placed(Changed e) <~ $Task~>"},
		{"a parameter without a type stands only in a consumer", "@Desk.placed(e)"},
	}
	for _, r := range rows {
		if _, diags := parseText("case.ri", orders+r.header+" {\n}\n"); len(diags) == 0 {
			t.Errorf("%s: %s parsed, want a diagnostic", r.fact, r.header)
		}
	}
}
