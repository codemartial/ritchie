// This file tests that the type of the operand beside a constant operand reaches
// each literal of that operand through arithmetic operators and a conditional.
package check

import (
	"testing"

	"ritchie.dev/internal/syntax"
	"ritchie.dev/internal/testsrc"
)

func TestContextDistributesToLiterals(t *testing.T) {
	rows := []row{
		{"literal arithmetic beside a Decimal operand of an arithmetic operator is Decimal", one("use(Decimal d) {\n    log(d * (1.5 + 2.5))\n    log((1.5 + 2.5) * d)\n    log(d + 1.5 * 2.0)\n    log(d + -(1.5 + 1.0))\n}\n"), nil},
		{"literal arithmetic beside a Decimal operand of a comparison is Decimal", one("use(Decimal d, Decimal? n) {\n    log(d == 1.5 + 1.0)\n    log(1.5 + 2.5 == d)\n    log(d > 1.5 * 2.0)\n    log(1.0 + 0.5 < d < 3.0 * 2.0)\n    log(n == 1.5 + 2.0)\n}\n"), nil},
		{"a conditional of literals beside a Decimal operand is Decimal", one("use(Decimal d) {\n    log(d + (d > 1.0 ? 2.5 : 1.5))\n}\n"), nil},
		{"literal arithmetic as an argument of a built-in beside a Decimal is Decimal", one("use(Decimal d, Decimal[] all) {\n    log(max(1.5 + 1.0, d))\n    log(append(all, 3.5 + 1.0))\n}\n"), nil},
		{"literal arithmetic without a typed operand beside it is Float", one("use() {\n    Float f = 1.5 + 2.5\n    log(f == 1.5 * 2.0)\n}\n"), nil},
		{"literal arithmetic of integers beside a Decimal operand is Decimal", one("use(Decimal d) {\n    log(d + (1 + 2))\n}\n"), nil},
		{"literal arithmetic of integers beside a Float operand is rejected", one("use(Float f) {\n    log(f + (1 + 2))\n}\n"), []string{"operator.invalid-operands"}},
		{"arithmetic with a typed Float operand beside a Decimal operand is rejected", one("use(Decimal d, Float f) {\n    log(d + (f + 1.5))\n}\n"), []string{"operator.invalid-operands"}},
	}
	runTable(t, rows, sourceCodes)
}

func TestLiteralsShareOneType(t *testing.T) {
	const head = "use(Int32[] xs, Int32 i, Int n, Decimal d, Float f, Byte b) {\n    log(xs)\n    log(i)\n    log(n)\n    log(d)\n    log(f)\n    log(b)\n"
	accepted := []string{
		"concat(xs, [2])", "concat([2], xs)", "concat(concat([1], [2]), xs)", "concat(xs, n == 1 ? [2] : [3])", "xs == [1]",
		"[2, i]", "[i, 2]", "[2, b]", "[[1], xs]", "[[], xs]", "[xs, []]", "[2.5, d]", "[1, 2.5, d]",
		"[\"a\": 1, \"b\": i]", "[1: \"a\", i: \"b\"]", "[2.5][0] + d", "fill(2, n)[0] + i", "max(1, 2) + i",
		"n == 1 ? 2.5 : d", "n == 1 ? [] : [1]", "first([2.5]) ?? 1.5", "first(fill(2, n)) ?? i", "[\"a\": 2].get(\"b\") ?? n",
		"1 + 2.5 == d", "d == 10", "f == 6e2", "[1: \"a\"][n]", "[1: \"a\"][i]", "[1: \"a\"][1]", "[1, 2][0:1]",
	}
	for _, x := range accepted {
		files := one(head + "    log(" + x + ")\n}\n")
		runTable(t, []row{{x, files, nil}}, sourceCodes)
		trees, _ := testsrc.Parse(files)
		p, _, err := Check(trees, Options{})
		if err != nil {
			t.Fatalf("%s: %v", x, err)
		}
		for e, typ := range p.types {
			if typ != prune(typ) || isOpen(typ) {
				t.Errorf("%s: a literal type is not fixed in %s", x, syntax.Print(e))
			}
		}
	}
	rejected := map[string]string{
		"[i, n]": "type.mismatch", "[1, f]": "type.mismatch", "[2.5, n]": "type.mismatch", "concat(xs, [2.5])": "type.mismatch", "concat(xs, [n])": "type.mismatch",
		"f + 1": "operator.invalid-operands", "n + 2.5": "operator.invalid-operands", "[]": "type.context-required", "[[], []]": "type.context-required",
		"[300, b]": "constant.out-of-range", "i + 2147483648": "constant.out-of-range", "d + 12345678901234567890123456789012345": "constant.out-of-range",
		"first([2.5]) ?? n": "type.mismatch",
	}
	for x, code := range rejected {
		runTable(t, []row{{x, one(head + "    log(" + x + ")\n}\n"), []string{code}}}, sourceCodes)
	}
}
