// This file tests the rules of a registration with the Gateway of the standard
// module and of the reference to a service method that it takes.
package check

import (
	"slices"
	"testing"

	"ritchie.dev/internal/testsrc"
)

const bank = "$Account { Int balance }\n$Account.add(Int n) -> Int {\n    self.balance += n\n    return self.balance\n}\n@Bank {}\n@Bank.ping() -> Int { return 1 }\n@Bank._hidden() -> Int { return 2 }\n"

func TestRegistrationTakesMethodRefAndBudget(t *testing.T) {
	rows := []row{
		{"an external registration takes a method and a budget", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.ping, budget: 1500ms)\n}\n"), nil},
		{"a registration takes a method without a budget", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.ping)\n    r::@Gateway.internal(method: @Bank.ping)\n}\n"), nil},
		{"a registration takes its arguments by position", one(bank + "use() {\n    r::@Gateway.external(@Bank.ping, 1s)\n}\n"), nil},
		{"a registration takes its named arguments in any order", one(bank + "use() {\n    r::@Gateway.internal(budget: 1s, method: @Bank.ping)\n}\n"), nil},
		{"a registration takes a budget that the program computes", one(bank + "use(Duration d) {\n    r::@Gateway.external(method: @Bank.ping, budget: d + 1s)\n}\n"), nil},
		{"a service method registers a method", one(bank + "@Bank.enable() -> Bool {\n    r::@Gateway.external(method: @Bank.ping)\n    return true\n}\n"), nil},
		{"a registration takes a method of another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: bank}, {Module: "app", Path: "app.ri", Text: "use() {\n    r::@Gateway.external(method: lib::@Bank.ping)\n}\n"}},
			nil},
		{"a registration of a private method of another module is rejected",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: bank}, {Module: "app", Path: "app.ri", Text: "use() {\n    r::@Gateway.external(method: lib::@Bank._hidden)\n}\n"}},
			[]string{"module.unpublished-member"}},
		{"a registration of a method that its service does not declare is rejected", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.missing)\n}\n"), []string{"member.unknown"}},
		{"a registration of a method of an undeclared service is rejected", one(bank + "use() {\n    r::@Gateway.external(method: @Nope.ping)\n}\n"), []string{"type.unknown"}},
		{"a registration of a method of an unknown module is rejected", one(bank + "use() {\n    r::@Gateway.external(method: other::@Bank.ping)\n}\n"), []string{"module.unknown-module"}},
		{"a String does not stand where an endpoint is expected", one(bank + "use() {\n    r::@Gateway.external(method: \"case.Bank.ping\")\n}\n"), []string{"type.mismatch"}},
		{"the result of a service call does not stand where an endpoint is expected", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.ping())\n}\n"), []string{"type.mismatch"}},
		{"an entity method does not stand where an endpoint is expected", one(bank + "use() {\n    r::@Gateway.external(method: $Account.add)\n}\n"), []string{"type.mismatch"}},
		{"a budget that is no Duration is rejected", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.ping, budget: 5)\n}\n"), []string{"type.mismatch"}},
		{"a registration without a method is rejected", one(bank + "use() {\n    r::@Gateway.external(budget: 1s)\n}\n"), []string{"call.missing-argument"}},
		{"a registration with two methods is rejected", one(bank + "use() {\n    r::@Gateway.external(method: @Bank.ping, method: @Bank.ping)\n}\n"), []string{"call.duplicate-argument"}},
		{"the Gateway has the methods external and internal alone", one(bank + "use() {\n    r::@Gateway.public(method: @Bank.ping)\n}\n"), []string{"member.unknown"}},
		{"the Gateway belongs to the standard module", one(bank + "use() {\n    @Gateway.external(method: @Bank.ping)\n}\n"), []string{"type.unknown"}},
		{"a reference to a service method does not stand where another type is required", one(bank + "show(Int n) { log(n) }\nuse() {\n    show(@Bank.ping)\n}\n"), []string{"type.mismatch"}},
		{"a registration has no value", one(bank + "use() {\n    Int n = r::@Gateway.external(method: @Bank.ping)\n    log(n)\n}\n"), []string{"expression.arity"}},
		{"a method of an entity registers no method", one(bank + "$Account.open() {\n    r::@Gateway.external(method: @Bank.ping)\n}\n"), []string{"limit.unsupported-syntax"}},
	}
	runTable(t, rows, sourceCodes)
}

func TestMethodRefDenotesDeclaredMethod(t *testing.T) {
	c, diags := checked([]testsrc.File{{Module: "lib", Path: "lib.ri", Text: bank}, {Module: "app", Path: "app.ri", Text: "@Bank {}\n@Bank.ping() -> Int { return 3 }\nuse() {\n    r::@Gateway.external(method: lib::@Bank.ping)\n    r::@Gateway.external(method: @Bank.ping)\n}\n"}})
	if len(diags) > 0 {
		t.Fatalf("the program is rejected: %v", diags)
	}
	var got []string
	for x, m := range c.p.endpoints {
		got = append(got, x.Where().File.Module+" refers to "+m.Module+"."+m.Owner.Name+"."+m.Name)
		if c.p.Endpoint(x) != m {
			t.Errorf("Endpoint returns another method than the checker recorded for %s", m.Name)
		}
	}
	slices.Sort(got)
	want := []string{"app refers to app.@Bank.ping", "app refers to lib.@Bank.ping"}
	if !slices.Equal(got, want) {
		t.Errorf("the references denote %q, want %q", got, want)
	}
}
