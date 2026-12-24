// This file tests the type of a value of a stream: the closed sum of the events
// of the stream, the arms of a match that select its events, the narrowing of
// the value in an arm, and the arms that a match without an any arm requires. It
// also tests the rules of a publication, of its delay and its period, of a
// cancellation, of a consumer, of the operations of a stream, of a message, and of
// the declaration of an ordering key.
package check

import (
	"testing"

	"ritchie.dev/internal/testsrc"
)

const orders = "Orders~> {\n    Placed { String #shop, Int number }\n    Paid { String #shop, Int number, Int amount }\n}\n"

func TestStreamValueIsClosedEventSum(t *testing.T) {
	rows := []row{
		{"a match with an arm for each event returns on every path", one(orders + "kind(Orders~> e) -> String {\n    match e {\n        case Orders~>Placed p => return \"placed\"\n        case Orders~>Paid p => return \"paid\"\n    }\n}\n"), nil},
		{"an any arm receives the events that no arm selects", one(orders + "amount(Orders~> e) -> Int {\n    match e {\n        case Orders~>Paid p => return p.amount\n        any => return 0\n    }\n}\n"), nil},
		{"an arm narrows the value to its event", one(orders + "total(Orders~> e) -> Int {\n    Int n = 0\n    match e {\n        case Orders~>Placed p => n = p.number\n        case Orders~>Paid p => n = p.number + p.amount\n    }\n    return n\n}\n"), nil},
		{"an arm reads only the fields of its event", one(orders + "amount(Orders~> e) -> Int {\n    match e {\n        case Orders~>Placed p => return p.amount\n        any => return 0\n    }\n}\n"), []string{"member.unknown"}},
		{"a value of a stream has no field before a match", one(orders + "number(Orders~> e) -> Int {\n    return e.number\n}\n"), []string{"member.unknown"}},
		{"a match without an any arm has an arm for each event", one(orders + "kind(Orders~> e) -> String {\n    match e {\n        case Orders~>Placed p => return \"placed\"\n    }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an arm selects an event of the stream of the subject", one(orders + "Audit~> {\n    Seen { String what }\n}\nkind(Orders~> e) -> String {\n    match e {\n        case Audit~>Seen s => return s.what\n        any => return \"other\"\n    }\n}\n"), []string{"match.invalid-arm"}},
		{"an arm of a match on a value of a stream selects no value", one(orders + "same(Orders~> e, Orders~> other) -> Bool {\n    match e {\n        case other => return true\n        any => return false\n    }\n}\n"), []string{"match.invalid-arm"}},
		{"an arm selects no event of a value of one event", one(orders + "number(Orders~>Placed p) -> Int {\n    match p {\n        case Orders~>Placed q => return q.number\n        any => return 0\n    }\n}\n"), []string{"match.invalid-arm"}},
		{"a value of one event has the fields of the event", one(orders + "number(Orders~>Placed p) -> Int {\n    return p.number\n}\n"), nil},
		{"a value of one event does not stand where a value of the stream is required", one(orders + "kind(Orders~> e) -> Int {\n    return 1\n}\nuse(Orders~>Placed p) -> Int {\n    return kind(p)\n}\n"), []string{"type.mismatch"}},
		{"a stream declares an event once", one("Orders~> {\n    Placed { Int number }\n    Placed { Int amount }\n}\n"), []string{"module.duplicate-declaration"}},
		{"an event declares a field once", one("Orders~> {\n    Placed { Int number, Int number }\n}\n"), []string{"member.duplicate-declaration"}},
		{"a field of an event has a declared type", one("Orders~> {\n    Placed { Missing number }\n}\n"), []string{"type.unknown"}},
		{"a type states an event that its stream declares", one(orders + "number(Orders~>Shipped s) -> Int {\n    return 1\n}\n"), []string{"type.unknown"}},
		{"an event is not a receiver of a method", one(orders + "Orders~>Placed.twice() -> Int {\n    return self.number * 2\n}\n"), []string{"syntax.unexpected-token"}},
		{"an arm selects an event of the stream by the name of the event alone", one(orders + "kind(Orders~> e) -> Int {\n    match e {\n        case Placed p => return p.number\n        case Paid p => return p.amount\n    }\n}\n"), nil},
		{"the name of an event in an arm stands before a type of the module", one(orders + "Placed {\n    String note\n}\nkind(Orders~> e) -> Int {\n    match e {\n        case Placed p => return p.number\n        any => return 0\n    }\n}\n"), nil},
		{"an arm selects an event of a stream of another module by its name",
			[]testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "kind(orders::Orders~> e) -> Int {\n    match e {\n        case Placed p => return p.number\n        any => return 0\n    }\n}\n"}},
			nil},
		{"the name in an arm is an event that the stream declares", one(orders + "kind(Orders~> e) -> Int {\n    match e {\n        case Shipped s => return 1\n        any => return 0\n    }\n}\n"), []string{"type.unknown"}},
		{"a module matches the events of a stream of another module and reads their fields",
			[]testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "kind(orders::Orders~> e) -> Int {\n    match e {\n        case orders::Orders~>Placed p => return p.number\n        case orders::Orders~>Paid p => return p.amount\n    }\n}\n"}},
			nil},
	}
	runTable(t, rows, func(files []testsrc.File) []string { return reasons(checkWith(files, Options{})) })
}

const desk = orders + "@Desk {}\n$Task {\n    unique Int number\n    Int done = 0\n}\n$Task.finish() {\n    self.done = 1\n}\n@Desk.note(Int n) {\n}\n@Desk.read() -> Int {\n    return 1\n}\n@Desk.placed(Placed e) <~ Orders {\n}\n@Desk.every(e) <~ Orders {\n}\n@Desk.changed(e) <~ $Task~> {\n}\n"

func TestStreamFormsFollowStreamRules(t *testing.T) {
	rows := []row{
		{"a service method publishes an event and a value of the stream", one(desk + "@Desk.place() {\n    Orders~>Placed { shop: \"a\", number: 1 }\n    Orders~>Paid p = Orders~>Paid { shop: \"a\", number: 1, amount: 2 }\n    Orders~> p\n}\n"), nil},
		{"a publication takes a value of the stream or of one of its events", one(desk + "@Desk.place() {\n    Orders~> 1\n}\n"), []string{"type.mismatch"}},
		{"a publication takes an event of its own stream", one(desk + "Audit~> {\n    Seen { String what }\n}\n@Desk.place(Audit~>Seen s) {\n    Orders~> s\n}\n"), []string{"type.mismatch"}},
		{"a publication states a declared stream", one(desk + "@Desk.place() {\n    Missing~>Placed { number: 1 }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an entity method calls no function that publishes", one(desk + "place() {\n    Orders~>Placed { shop: \"a\", number: 1 }\n}\n$Task.tell() {\n    place()\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an entity method publishes an event that a field of another type keys", one(orders + "$Task {\n    unique Int number\n}\n$Task.close() {\n    Orders~>Placed { shop: \"a\", number: self.number }\n}\n"), nil},
		{"an entity method publishes an event that its identity keys", one("Tasks~> {\n    Closed { $Task# #task }\n}\n$Task {\n    unique Int number\n}\n$Task.close() {\n    Tasks~>Closed { task: self.id }\n}\n"), nil},
		{"a module publishes only to its own streams",
			[]testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "@Desk {}\n@Desk.place() {\n    orders::Orders~>Placed { shop: \"a\", number: 1 }\n}\n"}},
			[]string{"module.unpublished-member"}},
		{"a module consumes a stream of another module",
			[]testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "@Desk {}\n@Desk.placed(Placed e) <~ orders::Orders {\n    print(e.number)\n}\n"}},
			nil},
		{"a consumer consumes a declared stream", one("@Desk {}\n@Desk.placed(Placed e) <~ Orders {\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a consumer consumes an event that its stream declares", one(orders + "@Desk {}\n@Desk.shipped(Shipped e) <~ Orders {\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a consumer on every event receives a value of the stream", one(orders + "@Desk {}\n@Desk.every(e) <~ Orders {\n    match e {\n        case Orders~>Placed p => print(p.number)\n        any => print(0)\n    }\n}\n"), nil},
		{"a consumer on a change stream reads the state of the instance", one(desk + "@Desk.seen(e) <~ $Task~> {\n    print(f\"{e.version} {e.archived} {e.state.done} {e.id == $Task[number: 1].id}\")\n}\n"), nil},
		{"a program does not call a consumer", one(desk + "@Desk.place(Orders~>Placed p) {\n    @Desk.placed(p)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a program sends no message to a consumer", one(desk + "@Desk.place(Orders~>Placed p) {\n    @Desk->placed(p)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a message goes to a service method and to an entity method", one(desk + "@Desk.place() {\n    @Desk->note(1)\n    $Task[number: 1]->finish()\n}\n"), nil},
		{"a message has no value", one(desk + "@Desk.place() -> Int {\n    return @Desk->read()\n}\n"), []string{"expression.arity"}},
		{"a message goes to a declared method", one(desk + "@Desk.place() {\n    @Desk->missing()\n}\n"), []string{"member.unknown"}},
		{"an entity method sends no message", one(desk + "$Task.tell() {\n    @Desk->note(1)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a stream operation takes a consumer of the stream", one(desk + "@Desk.place() {\n    Orders~>.rewind(@Desk.placed)\n    print(Orders~>.lag(@Desk.every) + $Task~>.lag(@Desk.changed))\n}\n"), nil},
		{"a stream operation takes no consumer of another stream", one(desk + "@Desk.place() {\n    Orders~>.rewind(@Desk.changed)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a stream operation takes no method that is not a consumer", one(desk + "@Desk.place() {\n    print(Orders~>.lag(@Desk.note))\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a stream has the operations rewind and lag", one(desk + "@Desk.place() {\n    Orders~>.skip(@Desk.placed)\n}\n"), []string{"limit.unsupported-syntax"}},
		{"the lag of a consumer is an integer", one(desk + "@Desk.place() -> String {\n    return Orders~>.lag(@Desk.placed)\n}\n"), []string{"type.mismatch"}},
		{"a publication takes a delay or a period that is a Duration", one(desk + "@Desk.place(Duration d) {\n    Orders~>Placed { shop: \"a\", number: 1 } after d\n    Orders~>Placed { shop: \"a\", number: 1 } every 1h\n}\n"), nil},
		{"a delay is no integer", one(desk + "@Desk.place() {\n    Orders~>Placed { shop: \"a\", number: 1 } after 5\n}\n"), []string{"type.mismatch"}},
		{"a period is no string", one(desk + "@Desk.place() {\n    Orders~>Placed { shop: \"a\", number: 1 } every \"1h\"\n}\n"), []string{"type.mismatch"}},
		{"a module delays only the events of its own streams", []testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "@Desk {}\n@Desk.place() {\n    orders::Orders~>Placed { shop: \"a\", number: 1 } after 1s\n}\n"}}, []string{"module.unpublished-member"}},
		{"a cancellation takes the ordering key of its event", one(desk + "@Desk.drop(String shop) {\n    Orders~>Placed.cancel(shop)\n}\n"), nil},
		{"a cancellation takes a key of the type of the ordering key", one(desk + "@Desk.drop() {\n    Orders~>Placed.cancel(1)\n}\n"), []string{"type.mismatch"}},
		{"a cancellation takes one key", one(desk + "@Desk.drop() {\n    Orders~>Placed.cancel()\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a cancellation takes its key by position", one(desk + "@Desk.drop() {\n    Orders~>Placed.cancel(shop: \"a\")\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a cancellation states an event with an ordering key", one("Notes~> {\n    Note { String text }\n}\n@Desk {}\n@Desk.drop() {\n    Notes~>Note.cancel(\"a\")\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a cancellation states an event that its stream declares", one(desk + "@Desk.drop() {\n    Orders~>Shipped.cancel(\"a\")\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a cancellation states a declared stream", one(desk + "@Desk.drop() {\n    Missing~>Placed.cancel(\"a\")\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a cancellation has no value", one(desk + "@Desk.drop() -> Int {\n    return Orders~>Placed.cancel(\"a\")\n}\n"), []string{"expression.arity"}},
		{"a module cancels only the events of its own streams", []testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "@Desk {}\n@Desk.drop() {\n    orders::Orders~>Placed.cancel(\"a\")\n}\n"}}, []string{"module.unpublished-member"}},
		{"a module does not cancel the events of a stream that another module declares", []testsrc.File{{Module: "orders", Path: "orders.ri", Text: orders}, {Module: "app", Path: "app.ri", Text: "@Desk {}\n@Desk.drop() {\n    Orders~>Placed.cancel(\"a\")\n}\n"}}, []string{"limit.unsupported-syntax"}},
		{"an entity method delays and cancels an event that its identity keys", one("Tasks~> {\n    Late { $Task# #task }\n}\n$Task {\n    unique Int number\n    Int done = 0\n}\n$Task.plan() {\n    self.done = 0\n    Tasks~>Late { task: self.id } after 1h\n}\n$Task.finish() {\n    self.done = 1\n    Tasks~>Late.cancel(self.id)\n}\n"), nil},
		{"an entity method cancels an event that a field of another type keys", one(desk + "$Task.drop() {\n    self.done = 1\n    Orders~>Placed.cancel(\"a\")\n}\n"), nil},
		{"an entity method calls no function that cancels", one(desk + "drop() {\n    Orders~>Placed.cancel(\"a\")\n}\n$Task.tell() {\n    drop()\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an entity method publishes an event that the identity of another entity keys", one("Tasks~> {\n    Given { $Team# #team }\n}\n$Team {\n    String name\n}\n$Task {\n    unique Int number\n}\n$Task.give($Team# team) {\n    log(self.number)\n    Tasks~>Given { team: team }\n}\n"), nil},
		{"an ordering key is a distinct type over a string", one("Email := String\nOrders~> {\n    Placed { Email #email }\n}\n"), nil},
		{"an ordering key is a distinct type that stands after the stream, over another distinct type", one("Orders~> {\n    Placed { Work #email }\n}\nWork := Email\nEmail := String\n"), nil},
		{"an ordering key is no distinct type over a float", one("Orders~> {\n    Placed { Weight #weight }\n}\nWeight := Float\n"), []string{"limit.unsupported-syntax"}},
		{"an event has one ordering key", one("Orders~> {\n    Placed { String #shop, Int #number }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"an ordering key is an identity, an integer, a string, or a UUId", one("Orders~> {\n    Placed { Float #weight }\n}\n"), []string{"limit.unsupported-syntax"}},
		{"a field of an event holds a value that crosses a module boundary", one("$Task {\n    unique Int number\n}\nOrders~> {\n    Placed { $Task task }\n}\n"), []string{"service.boundary-type"}},
		{"a stream declares an event", one("Orders~> {\n}\n"), []string{"limit.unsupported-syntax"}},
	}
	runTable(t, rows, func(files []testsrc.File) []string { return reasons(checkWith(files, Options{})) })
}
