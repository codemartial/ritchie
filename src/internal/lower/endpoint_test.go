package lower

import (
	"strings"
	"testing"

	"ritchie.dev/internal/syntax"
	"ritchie.dev/internal/testsrc"
)

func TestRegistrationPassesThrough(t *testing.T) {
	const text = "@Bank {}\n\n@Bank.ping() -> Int {\n    return 1\n}\n\nmain() {\n    Duration wide = 1s\n    r::@Gateway.external(budget: wide + 500ms, method: @Bank.ping)\n    r::@Gateway.internal(method: @Bank.ping)\n}\n"
	got, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	kernel := syntax.Print(got[0])
	for _, want := range []string{"r::@Gateway.external(@Bank.ping, ", "    r::@Gateway.internal(@Bank.ping)\n"} {
		if !strings.Contains(kernel, want) {
			t.Errorf("the kernel program does not hold %q:\n%s", want, kernel)
		}
	}
	if _, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: kernel}}); err != nil || len(diags) > 0 {
		t.Errorf("the printed kernel program does not check: %v %s", err, testsrc.Describe(diags))
	}
}
