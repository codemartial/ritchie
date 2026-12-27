package syntax_test

import (
	"testing"
)

const (
	notTypeFirst   = `Write the type before the name, as in "Int n = 5".`
	notInBody      = `Write a function at the top level of a module, or a closure in the body of a function, as in "(Int) -> Int inc = x => x + 1".`
	notTyped       = `A closure does not write its result type. Write the closure with "=>", as in "(Int n) => n + 2" or "n => { return n + 2 }".`
	notSuffixed    = `An array or a nullable of a function type needs a type alias. Declare the alias first, as in "Step = (Int) -> Int" and "Step[]".`
	notNarrowed    = `Narrow a nullable to its value with a test, as in "if m != none { ... }".`
	notPropagated  = `Ritchie has no "?" after a value, because an error propagates to the caller without an operator. Narrow a nullable to its value with a test, as in "if m != none { ... }".`
	notWhile       = `Ritchie has no "while". Write a condition loop with "for", as in "for n < 3 { ... }".`
	notDefer       = `Ritchie has no "defer". Write the statement before each exit of the block.`
	notElseBelow   = `Write "else" on the line of the closing brace of its "if", as in "} else {".`
	notHandleBelow = `Write "handle" on the line on which the statement that it protects ends, as in "} handle {".`
)

func TestForeignFormGetsRitchieForm(t *testing.T) {
	tests := []struct {
		body string
		want string
	}{
		{"while n < 3 { n += 1 }", `syntax.excluded-form at case.ri:2:1 ` + notWhile},
		{"while (n < 3) { n += 1 }", `syntax.excluded-form at case.ri:2:1 ` + notWhile},
		{"while not done { n += 1 }", `syntax.excluded-form at case.ri:2:1 ` + notWhile},
		{"var n = 5", `syntax.excluded-form at case.ri:2:1 Ritchie has no "var". ` + notTypeFirst},
		{"let n = 5", `syntax.excluded-form at case.ri:2:1 Ritchie has no "let". ` + notTypeFirst},
		{"let n: Int = 5", `syntax.excluded-form at case.ri:2:1 Ritchie has no "let". ` + notTypeFirst},
		{"val n = 5", `syntax.excluded-form at case.ri:2:1 Ritchie has no "val". ` + notTypeFirst},
		{"const LIMIT = 5", `syntax.excluded-form at case.ri:2:1 Ritchie has no "const". Write the type before an uppercase name, as in "Int LIMIT = 5".`},
		{"defer print(1)", `syntax.excluded-form at case.ri:2:1 ` + notDefer},
		{"defer { print(1) }", `syntax.excluded-form at case.ri:2:1 ` + notDefer},
		{"n := 5", `syntax.excluded-form at case.ri:2:3 ":=" does not declare a variable. ` + notTypeFirst},
		{"a, b := 1, 2", `syntax.excluded-form at case.ri:2:6 ":=" does not declare a variable. ` + notTypeFirst},
		{"Int n := 5", `syntax.excluded-form at case.ri:2:7 ":=" does not declare a variable. ` + notTypeFirst},
		{"fn helper() { print(1) }", `syntax.excluded-form at case.ri:2:1 Ritchie has no "fn". ` + notInBody},
		{"func helper(Int x) -> Int { return x }", `syntax.excluded-form at case.ri:2:1 Ritchie has no "func". ` + notInBody},
		{"helper(Int x) -> Int { return x + 1 }", `syntax.unexpected-token at case.ri:2:1 ` + notInBody},
		{"helper(Int x) -> (Int, Int) { return x, x }", `syntax.unexpected-token at case.ri:2:1 ` + notInBody},
		{"helper() -> Int { return 1 }", `syntax.unexpected-token at case.ri:2:1 ` + notInBody},
		{"helper(Int x) { print(x) }", `syntax.unexpected-token at case.ri:2:1 ` + notInBody},
		{"helper() { print(1) }", `syntax.unexpected-token at case.ri:2:1 ` + notInBody},
		{"(Int) -> Int f = (Int n) -> Int { return n + 2 }", `syntax.unexpected-token at case.ri:2:26 ` + notTyped},
		{"(Int) -> Int f = (Int n) -> Int => n + 2", `syntax.unexpected-token at case.ri:2:26 ` + notTyped},
		{"((Int) -> Int)[] steps = [x => x + 1]", `syntax.unexpected-token at case.ri:2:1 ` + notSuffixed},
		{"((Int) -> Int)? step = none", `syntax.unexpected-token at case.ri:2:1 ` + notSuffixed},
		{"if a { print(1) }\nelse { print(2) }", `syntax.unexpected-token at case.ri:3:1 ` + notElseBelow},
		{"if a { print(1) }\nelse if b { print(2) }", `syntax.unexpected-token at case.ri:3:1 ` + notElseBelow},
		{"{ print(xs[3]) }\nhandle { any => {} }", `syntax.unexpected-token at case.ri:3:1 ` + notHandleBelow},
		{"print(m! + 1)", `syntax.excluded-form at case.ri:2:8 Ritchie has no "!" after a value. ` + notNarrowed},
		{"print(!b)", `syntax.excluded-form at case.ri:2:7 The symbol "!" is not part of Ritchie.`},
		{"print(a & 3)", `syntax.excluded-form at case.ri:2:9 The symbol "&" is not part of Ritchie, because integers have no bit operators. Use a word operator between Bool operands.`},
		{"print(a | 3)", `syntax.unexpected-token at case.ri:2:9 Ritchie has no "|" between values, because integers have no bit operators. Use "or" between Bool operands.`},
		{"print(a ^ 3)", `syntax.excluded-form at case.ri:2:9 The character '^' is not part of Ritchie, because integers have no bit operators.`},
		{"print(a << 3)", `syntax.unexpected-token at case.ri:2:9 Ritchie has no "<<", because integers have no bit operators.`},
		{"print(a >> 3)", `syntax.unexpected-token at case.ri:2:9 Ritchie has no ">>", because integers have no bit operators.`},
		{"a >>= 3", `syntax.unexpected-token at case.ri:2:3 Ritchie has no ">>=", because integers have no bit operators.`},
		{"print(~a)", `syntax.reserved-form at case.ri:2:7 The symbol "~" is reserved for future use, and integers have no bit operators.`},
		{"print(ok ? 1 : m ?? 2)", `syntax.ternary-coalescing-mix at case.ri:2:18 "??" cannot be an operand of a ternary without parentheses. Put parentheses around it.`},
		{"print(m ?? ok ? 1 : 2)", `syntax.ternary-coalescing-mix at case.ri:2:9 "??" cannot be an operand of a ternary without parentheses. Put parentheses around it.`},
		{"Int v = inner(1)?", `syntax.excluded-form at case.ri:2:17 ` + notPropagated},
		{"print(inner(1)?)", `syntax.excluded-form at case.ri:2:15 ` + notPropagated},
		{"if ready()? { print(1) }", `syntax.excluded-form at case.ri:2:11 ` + notPropagated},
		{"print(n.next?.v)", `syntax.excluded-form at case.ri:2:13 Ritchie has no "?.". ` + notNarrowed},
		{"print(xs?[0])", `syntax.excluded-form at case.ri:2:9 Ritchie has no "?[". ` + notNarrowed},
	}
	for _, tt := range tests {
		if _, diags := parsed("case.ri", "main() {\n"+tt.body+"\n}\n"); diags != tt.want {
			t.Errorf("%q: diagnostics %s, want %s", tt.body, diags, tt.want)
		}
	}
}

func TestFormsBesideForeignOnesParse(t *testing.T) {
	tests := []string{
		"Int let = 5\nlet = 6\nlet += 1\nprint(let)",
		"Int var, Int val = 1, 2\nvar, val = val, var",
		"while(3)",
		"defer (3)",
		"print(while - 1)",
		"print(ok?1:2)",
		"print(ok?[1]:xs)",
		"print(ok? (1) : 2)",
		"print(ok ? -1 : 2)",
		"print(ok ? not ok : ok)",
		"(Int) -> Int[] f = n => [n]",
		"((Int) -> Int) -> Int apply = f => f(1)",
		"(Int) -> Int f = (Int n) => { return n + 2 }",
		"Stack<Pair<Int, String>> s = Stack<Pair<Int, String>> { size: 0 }",
		"print((m ?? 2) == 2 ? 1 : 0)",
		"print(ok ? 1 : (m ?? 2))",
		"print((m ?? ok) ? 1 : 2)",
		"print(m ?? (ok ? 1 : 2))",
		"account->credit(5)",
		"(account)->credit(5)",
		"pick(1)->credit(5)",
		"if a { print(1) } else if b { print(2) } else { print(3) }",
		"{ print(xs[3]) } handle { any => {} }",
	}
	for _, body := range tests {
		if _, diags := parsed("case.ri", "main() {\n"+body+"\n}\n"); diags != "" {
			t.Errorf("%q: diagnostics %s", body, diags)
		}
	}
}
