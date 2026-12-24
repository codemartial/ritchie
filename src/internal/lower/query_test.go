package lower

import (
	"strings"
	"testing"

	"ritchie.dev/internal/syntax"
	"ritchie.dev/internal/testsrc"
)

func TestQueryPassesThrough(t *testing.T) {
	const text = "Int MAX = 3\nInt STEP = 2\n\n$Order {\n    unique Int number\n    Decimal total\n}\n\n%Line {\n    from $Order o\n    select {\n        number: o.number\n        scaled: o.number * MAX\n    }\n}\n\n%open(Decimal floor, Int least = 1) -> %Order {\n    from $Order o\n    where o.total > floor and o.number / STEP >= least\n    sort o.number desc\n    limit MAX\n}\n\n@Shop {}\n\n@Shop.count() -> Int {\n    Int n = 0\n    for o in %open(least: 2, floor: 1.50) {\n        n = n + o.number\n    }\n    return n + count(%open(2.50))\n}\n"
	got, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: text}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("lowering: %v %s", err, testsrc.Describe(diags))
	}
	kernel := syntax.Print(got[0])
	for _, want := range []string{
		"        scaled: o.number * 3\n",
		"    where o.total > floor and o.number / 2 >= least\n",
		"    limit 3\n",
		"Int q1_ = %open.open_(1.50, 2)\n",
		"case %open.more_(q1_) => {}\n",
		"%Order o = %open.row_(q1_)\n",
		"%open(2.50, 1)",
	} {
		if !strings.Contains(kernel, want) {
			t.Errorf("the kernel program does not hold %q:\n%s", want, kernel)
		}
	}
	if _, diags, err := lowered([]testsrc.File{{Path: "case.ri", Text: kernel}}); err != nil || len(diags) > 0 {
		t.Errorf("the printed kernel program does not check: %v %s", err, testsrc.Describe(diags))
	}
}
