// This file tests the rules of a distinct type: that it and its representation
// stand for each other inside the module that declares it, where a value is
// required, in an operator, and in the candidate of a case arm, that a literal
// takes a distinct type from its context in every module, that the operators of
// the representation apply to operands of one distinct type, and that the
// representation of a distinct type is a value type.
package check

import (
	"testing"

	"ritchie.dev/internal/testsrc"
)

const distinctTypes = "Cents := Int\nEmail := String\nMeters := Decimal\nSmall := Int8\nRatio := Float\nName := String\n"

func TestDistinctTypeInterchangeableInModule(t *testing.T) {
	rows := []row{
		{"a literal stands for a distinct type over a distinct type", one("Cents := Int\nPennies := Cents\nuse() {\n    Pennies p = 2\n    log(p + 1)\n}\n"), nil},
		{"two distinct types over one representation do not stand for each other", one("Cents := Int8\nPennies := Int8\nuse(Cents c) {\n    Pennies p = c\n    log(p)\n    log(p + c)\n    log(p == c)\n}\n"), []string{"operator.invalid-operands", "operator.invalid-operands", "type.mismatch"}},
		{"a literal initializes a distinct type", one(distinctTypes + "use() {\n    Cents c = 2\n    Email e = \"a\"\n    Meters m = 1.5\n    Small s = -128\n    Ratio q = 0.5\n    log(c)\n    log(e)\n    log(m)\n    log(s)\n    log(q)\n}\n"), nil},
		{"a literal initializes the nullable of a distinct type", one(distinctTypes + "use() {\n    Cents? c = 2\n    Email? e = \"a\"\n    Meters? m = 1.5\n    log(c)\n    log(e)\n    log(m)\n}\n"), nil},
		{"a value of the representation is stored in the nullable of a distinct type", one(distinctTypes + "use(String text, String? other) {\n    Email? e = text\n    e = other\n    log(e)\n}\n"), nil},
		{"a literal is an operand of an equality beside a distinct type", one(distinctTypes + "use(Cents c, Email e, Meters m, Small s) {\n    log(c == 2)\n    log(2 != c)\n    log(e == \"a\")\n    log(m == 1.5)\n    log(s == -128)\n}\n"), nil},
		{"a value of the representation is an operand of an equality beside a distinct type", one(distinctTypes + "use(Cents c, Int n, Cents? maybe) {\n    log(c == n)\n    log(n != c)\n    log(maybe == n)\n    log(maybe == 3)\n}\n"), nil},
		{"a literal is the candidate of a case arm over a distinct type", one(distinctTypes + "use(Cents c, Email e) {\n    match c {\n        case 2 => log(1)\n        any => log(2)\n    }\n    match e {\n        case \"a\" => log(1)\n        any => log(2)\n    }\n}\n"), nil},
		{"a value of the representation is the candidate of a case arm over a distinct type", one(distinctTypes + "use(Cents c, Int n) {\n    match c {\n        case n => log(1)\n        any => log(2)\n    }\n}\n"), nil},
		{"an integer literal beyond the representation of a distinct type is out of range", one(distinctTypes + "use() {\n    Small s = 200\n    log(s)\n}\n"), []string{"constant.out-of-range"}},
		{"a literal of another type than the representation is a type mismatch", one(distinctTypes + "use() {\n    Cents c = \"two\"\n    log(c)\n}\n"), []string{"type.mismatch"}},
		{"an integer literal stands for a distinct type over Decimal and not for one over Float", one(distinctTypes + "use() {\n    Meters m = 3\n    Ratio q = 3\n    log(m)\n    log(q)\n}\n"), []string{"type.mismatch"}},
		{"a fractional literal is not an operand of an equality beside a distinct type over Int", one(distinctTypes + "use(Cents c) {\n    log(c == 2.5)\n}\n"), []string{"operator.invalid-operands"}},
		{"two distinct types over one representation are not operands of one equality", one(distinctTypes + "use(Email e, Name n) {\n    log(e == n)\n}\n"), []string{"operator.invalid-operands"}},
		{"the operators of the representation apply to operands of one distinct type", one(distinctTypes + "use(Cents c, Cents d, Meters m) {\n    Cents sum = c + d\n    Cents less = -c\n    Meters twice = m * m\n    Bool below = c < d\n    Bool within = c <= d < sum\n    sum += d\n    log(sum)\n    log(less)\n    log(twice)\n    log(below)\n    log(within)\n}\n"), nil},
		{"a literal or a value of the representation is an operand beside a distinct type", one(distinctTypes + "use(Cents c, Int n, Meters m) {\n    Cents sum = c + 1\n    Cents more = n * c\n    Meters longer = m + 1.5 * 2.0\n    sum -= 2\n    log(sum)\n    log(more)\n    log(longer)\n    log(c < 3)\n    log(1 < c < 3)\n}\n"), nil},
		{"a constant of a distinct type is evaluated under its representation", one(distinctTypes + "Cents FEE = 5\nSmall TOP = 100\nCents TOTAL = FEE + 1\nuse() {\n    log(FEE)\n    log(TOP)\n    log(TOTAL)\n}\n"), nil},
		{"a constant operation beyond the representation of a distinct type is out of range", one(distinctTypes + "Small TOP = 100\nSmall OVER = TOP + 100\n"), []string{"constant.out-of-range"}},
		{"the result of an operator over a distinct type does not stand for the representation in another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: "Cents := Int\n"}, {Module: "app", Path: "app.ri", Text: "use(lib::Cents c, lib::Cents d) {\n    lib::Cents sum = c + d\n    log(sum)\n    log(c < d)\n    Int plain = c + d\n    log(plain)\n}\n"}},
			[]string{"type.mismatch"}},
		{"a literal is an operand of an operator beside a distinct type of another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: "Cents := Int\nEmail := String\n"}, {Module: "app", Path: "app.ri", Text: "use(lib::Cents c) {\n    c += 2\n    log(c + 1)\n    log(c == 2)\n    log(1 < c < 3)\n}\n"}},
			nil},
		{"two distinct types over one representation are not operands of one operator", one(distinctTypes + "use(Cents c, Meters m, Email e, Name n) {\n    log(e < n)\n    log(c + 1.5)\n    log(m + c)\n}\n"), []string{"operator.invalid-operands", "operator.invalid-operands", "operator.invalid-operands"}},
		{"a distinct type over a service is rejected", one("@Lab {}\nBench := @Lab\n"), []string{"type.mismatch"}},
		{"a distinct type over an entity is rejected and one over its identity is accepted", one("$Account { Int balance }\nPurse := $Account\nKey := $Account#\n"), []string{"type.mismatch"}},
		{"a distinct type over a function is rejected", one("Call := (Int) -> Int\n"), []string{"type.mismatch"}},
		{"a literal stands for a distinct type of another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: "Cents := Int\nEmail := String\n"}, {Module: "app", Path: "app.ri", Text: "use() {\n    lib::Cents c = 2\n    lib::Email? e = \"a\"\n    log(c)\n    log(e)\n}\n"}},
			nil},
		{"a value of the representation does not stand for a distinct type of another module",
			[]testsrc.File{{Module: "lib", Path: "lib.ri", Text: "Cents := Int\nEmail := String\n"}, {Module: "app", Path: "app.ri", Text: "use(lib::Cents c, Int n) {\n    lib::Cents d = n\n    log(d)\n    log(c + n)\n    log(c == n)\n}\n"}},
			[]string{"operator.invalid-operands", "operator.invalid-operands", "type.mismatch"}},
	}
	runTable(t, rows, sourceCodes)
}
