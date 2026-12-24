// This file tests the rule that the diagnostic of an operation in an entity method
// states.
package check

import (
	"testing"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/testsrc"
)

func TestEntityMethodFaultStatesItsRule(t *testing.T) {
	const (
		foreign = `An entity method calls no method of another entity type, because its transaction covers one entity type. Use a service method instead.`
		other   = `A closure in an entity method does not call a method of the entity. Move the call to the body of the method.`
		clock   = `An entity method reads no clock, draws no random value, and makes no remote call, because it is executed again after a conflict. Pass the value to the method as an argument.`
		lookup  = `An entity method creates and looks up instances of its own entity type only, because its transaction covers one entity type. Use a service method instead.`
		service = `An entity method calls no service, because its transaction covers one entity type. Use a service method instead.`
		owners  = pets + "$Owner { unique String name, Int paid = 0 }\n"
		payer   = owners + "$Owner.pay(Int n) { self.paid += n }\n"
	)
	for _, tt := range []struct{ fact, text, want string }{
		{"a call on an instance of another entity type", payer + "$Pet.buy($Owner by) {\n    self.food += 1\n    by.pay(1)\n}\n", foreign},
		{"a call of a type-level method of another entity type", owners + "$Owner.pay() -> Int { return 1 }\n$Pet.buy() {\n    self.food += $Owner.pay()\n}\n", foreign},
		{"a call of a method of another entity type in a closure", owners + "$Owner.pay() -> Int { return 1 }\n$Pet.buy() {\n    () -> Int price = () => $Owner.pay()\n    self.food += price()\n}\n", foreign},
		{"a call of a method of the same type in a closure", pets + "$Pet.size() -> Int { return 1 }\n$Pet.grow() {\n    () -> Int more = () => $Pet.size()\n    self.food += more()\n}\n", other},
		{"a lookup of an instance of another entity type", owners + "$Pet.find() -> Bool {\n    $Owner by = $Owner[name: self.name]\n    return by == by\n}\n", lookup},
		{"a call of a service", pets + "@Shop {}\n@Shop.price() -> Int { return 1 }\n$Pet.buy() {\n    self.food += @Shop.price()\n}\n", service},
		{"a read of the clock", pets + "$Pet.late() -> Bool {\n    DateTime t = r::Clock.time()\n    return t > 2026-01-01T00:00:00Z\n}\n", clock},
		{"a pause", pets + "$Pet.nap() {\n    r::Clock.sleep(1ms)\n    self.food -= 1\n}\n", clock},
	} {
		reason := diagnostics.UnsupportedSyntax
		if tt.want == foreign {
			reason = diagnostics.EntityExcludedOperation
		}
		diags := check(one(tt.text))
		if len(diags) != 1 || diags[0].Message != tt.want || diags[0].Reason != reason {
			t.Errorf("%s: got %s, want one diagnostic of %s with %q", tt.fact, testsrc.Describe(diags), reason, tt.want)
		}
	}
}
