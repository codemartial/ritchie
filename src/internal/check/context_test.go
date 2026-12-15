// This file tests that the type of the operand beside a constant operand reaches
// each literal of that operand through arithmetic operators and a conditional.
package check

import "testing"

func TestContextDistributesToLiterals(t *testing.T) {
	rows := []row{
		{"literal arithmetic beside a Decimal operand of an arithmetic operator is Decimal", one("use(Decimal d) {\n    log(d * (1.5 + 2.5))\n    log((1.5 + 2.5) * d)\n    log(d + 1.5 * 2.0)\n    log(d + -(1.5 + 1.0))\n}\n"), nil},
		{"literal arithmetic beside a Decimal operand of a comparison is Decimal", one("use(Decimal d, Decimal? n) {\n    log(d == 1.5 + 1.0)\n    log(1.5 + 2.5 == d)\n    log(d > 1.5 * 2.0)\n    log(1.0 + 0.5 < d < 3.0 * 2.0)\n    log(n == 1.5 + 2.0)\n}\n"), nil},
		{"a conditional of literals beside a Decimal operand is Decimal", one("use(Decimal d) {\n    log(d + (d > 1.0 ? 2.5 : 1.5))\n}\n"), nil},
		{"literal arithmetic as an argument of a built-in beside a Decimal is Decimal", one("use(Decimal d, Decimal[] all) {\n    log(max(1.5 + 1.0, d))\n    log(append(all, 3.5 + 1.0))\n}\n"), nil},
		{"literal arithmetic without a typed operand beside it is Float", one("use() {\n    Float f = 1.5 + 2.5\n    log(f == 1.5 * 2.0)\n}\n"), nil},
		{"literal arithmetic of integers beside a Decimal operand is rejected", one("use(Decimal d) {\n    log(d + (1 + 2))\n}\n"), []string{"operator.invalid-operands"}},
		{"arithmetic with a typed Float operand beside a Decimal operand is rejected", one("use(Decimal d, Float f) {\n    log(d + (f + 1.5))\n}\n"), []string{"operator.invalid-operands"}},
	}
	runTable(t, rows, sourceCodes)
}
