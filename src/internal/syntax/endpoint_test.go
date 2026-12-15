package syntax

import "testing"

func TestRegistrationParsesAsCall(t *testing.T) {
	tests := []struct {
		fact, input string
	}{
		{"a registration with named arguments", "main() {\n    r::@Gateway.external(method: @Bank.deposit, budget: 2s)\n}\n"},
		{"a registration without a budget", "main() {\n    r::@Gateway.internal(method: @Bank.audit)\n}\n"},
		{"a registration with positional arguments", "main() {\n    r::@Gateway.external(@Bank.deposit, 1s)\n}\n"},
		{"a registration of a method of another module", "main() {\n    r::@Gateway.external(budget: 2s, method: bank::@Bank.deposit)\n}\n"},
	}
	for _, tt := range tests {
		f, diags := parseText("case.ri", tt.input)
		if len(diags) > 0 {
			t.Errorf("%s: %s", tt.fact, describe(diags))
			continue
		}
		if got := Print(f); got != tt.input {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.fact, got, tt.input)
		}
		calls, endpoints := 0, 0
		Inspect(f, func(n Node) bool {
			switch n := n.(type) {
			case *Call:
				callee, _ := n.Callee.(*Name)
				if owner, ok := callee.Owner.(*Named); ok && owner.Module == StandardModule && owner.Name == "@Gateway" {
					calls++
				}
			case *Endpoint:
				endpoints++
			}
			return true
		})
		if calls != 1 || endpoints != 1 {
			t.Errorf("%s: the tree holds %d calls of the Gateway and %d references to a service method, want one of each", tt.fact, calls, endpoints)
		}
	}
}

func TestMethodWithArgsStaysServiceCall(t *testing.T) {
	f, diags := parseText("case.ri", "main() {\n    log(@Bank.ping(), @Bank.total(1))\n}\n")
	if len(diags) > 0 {
		t.Fatal(describe(diags))
	}
	calls := 0
	Inspect(f, func(n Node) bool {
		switch n.(type) {
		case *ServiceCall:
			calls++
		case *Endpoint:
			t.Error("a service call parsed as a reference to a service method")
		}
		return true
	})
	if calls != 2 {
		t.Errorf("the tree holds %d service calls, want 2", calls)
	}
}
