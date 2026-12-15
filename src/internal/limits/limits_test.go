package limits

import (
	"slices"
	"testing"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/testsrc"
)

// limitsOf parses and checks one source file and returns the messages of the limits pass, or the diagnostics of an earlier stage.
func limitsOf(t *testing.T, text string) []string {
	t.Helper()
	files := []testsrc.File{{Path: "case.ri", Text: text}}
	trees, diags := testsrc.Parse(files)
	if len(diags) > 0 {
		t.Fatalf("parse: %s", testsrc.Describe(diags))
	}
	p, diags, err := check.Check(trees, check.Options{})
	if err != nil || len(diags) > 0 {
		t.Fatalf("check: %v %s", err, testsrc.Describe(diags))
	}
	var out []string
	for _, d := range Check(p) {
		if d.Reason != diagnostics.UnsupportedSyntax {
			t.Errorf("reason %s, want %s", d.Reason, diagnostics.UnsupportedSyntax)
		}
		out = append(out, diagnostics.Sentence(d.Message))
	}
	return out
}

func TestLaterStageLimitsReportedAtSource(t *testing.T) {
	tests := []struct {
		fact, text string
		want       []string
	}{
		{"a program that every stage implements has no limit", "main() { log(1) }\n", nil},
		{"a method of a distinct type has no limit", "Cents := Int\nCents.fromInt(Int n) -> Cents { return n }\nCents.twice() -> Cents { return self + self }\nmain() { log(Cents.fromInt(1).twice()) }\n", nil},
		{"a method of a distinct type that stores to self is a limit of the lowering", "Cents := Int\nCents.bump() { self += 1 }\nCents.reset() { self = 0 }\nmain() { log(1) }\n", []string{"Function declaration is not supported.", "Function declaration is not supported."}},
		{"a sum declaration is a limit of the lowering", "Choice = Int | String\nmain() { log(1) }\n", []string{"Sum declaration is not supported."}},
		{"the declaration and the expressions of an entity have no limit", "$Account {\n    unique String name\n    Int balance = 5\n}\n\n$Account.total() -> Int {\n    return self.balance\n}\n\nshow($Account a, $Account[] all) {\n    print(a.total())\n}\n\nmain() {\n    $Account a = create $Account { name: \"a\", balance: 1 }\n    $Account b = $Account[name: \"ab\"]\n    show(a, [b])\n}\n", nil},
		{"a field of an entity that is read or stored through a local name of an instance is a limit of the backend", "$Account {\n    Int balance\n}\n\n$Account.copy($Account# from) {\n    $Account other = self\n    self.balance = other.balance\n    other.balance = 1\n}\n\nmain() {\n    print(1)\n}\n", []string{"A field of an entity is supported through self and through a participant of the method alone.", "A field of an entity is supported through self and through a participant of the method alone."}},
		{"the participants, the invariant, and the lifecycle transitions of an entity have no limit", "$Account {\n    Int balance\n}\n\n$Account.__invariants() -> Bool {\n    return self.balance >= 0\n}\n\n$Account._note() {\n    self.balance += 0\n}\n\n$Account.pay($Account to, $Account[] others) -> $Account# {\n    to.balance += 1\n    to._note()\n    for o in others {\n        o.balance += count(others)\n    }\n    others[0].freeze()\n    $Account._all(others, to)\n    self.archive()\n    return to.id\n}\n\n$Account._all($Account[] others, $Account one) {\n    one.balance += count(others)\n}\n\nmain() {\n    print(1)\n}\n", nil},
		{"a parameter of an entity method that holds an entity and is no participant is a limit of the backend", "$Account {\n    Int balance\n}\n\n$Other {\n    Int n\n}\n\n$Account.pay($Account? to, $Other other, $Other# id) {\n    self.balance += 1\n}\n\nmain() {\n    print(1)\n}\n", []string{"An entity method takes instances of its own type as an entity or an array of entities, and the identifier of any other instance.", "An entity method takes instances of its own type as an entity or an array of entities, and the identifier of any other instance."}},
		{"an assignment to a participant and an array of participants in a value position are limits of the backend", "$Account {\n    Int balance\n}\n\n$Account.pay($Account to, $Account[] others) -> Int {\n    to = self\n    others[0] = self\n    $Account[] held = others\n    return count(held)\n}\n\nmain() {\n    print(1)\n}\n", []string{"An assignment to self or to a participant is not supported in a method of an entity.", "An assignment to an element of an array of participants is not supported.", "An array of participants is supported as the source of a loop, with an index, as the argument of count, and as the argument of a method of its entity."}},
		{"an argument of a participant that is no instance of the transaction is a limit of the backend", "$Account {\n    Int balance\n}\n\n$Account._any($Account[] team) -> Bool {\n    return count(team) > 0\n}\n\n$Account.leave($Account buddy) {\n    if $Account._any([buddy]) {\n        self.balance = 0\n    }\n}\n\nmain() {\n    print(1)\n}\n", []string{"The argument of a participant of a method that executes in the transaction of its caller is self, a participant, or an array of participants that the caller received."}},
		{"a participant in a closure is a limit of the backend", "$Account {\n    Int balance\n}\n\n$Account.pay($Account to) -> Int {\n    (Int) -> Int add = x => x + count([to])\n    return add(self.balance)\n}\n\nmain() {\n    print(1)\n}\n", []string{"A participant is not supported in a closure."}},
		{"the declarations of a view and of a query and a query call have no limit", "$Account {\n    Int balance\n}\n\n%Row {\n    Int b\n}\n\n%rich(Int n) -> %Row {\n    from $Account a\n    where a.balance > n\n    select { b: a.balance }\n}\n\nmain() {\n    print(count(%rich(1)))\n}\n", nil},
		{"a built-in call without an rlr function is a limit of the backend", "main() {\n    Decimal a = 1.0\n    Decimal b = 3.0\n    for d in range(a, b) { log(d) }\n}\n", []string{`"range" is not supported for arguments of these types.`}},
		{"a range over Date bounds is a limit of the backend", "main() {\n    for d in range(d2025-01-01, d2025-01-03) { log(d) }\n}\n", []string{`"range" is not supported for arguments of these types.`}},
		{"a range over Date bounds with a Duration step is a limit of the backend", "main() {\n    for d in range(d2025-01-01, d2025-01-03, 1d) { log(d) }\n}\n", []string{`"range" is not supported for arguments of these types.`}},
		{"a range over Time bounds with a Duration step is a limit of the backend", "main() {\n    for t in range(t10:00:00, t11:00:00, 30m) { log(t) }\n}\n", []string{`"range" is not supported for arguments of these types.`}},
		{"a range over DateTime bounds with a Duration step is a limit of the backend", "main() {\n    for t in range(2026-09-23T01:00:00Z, 2026-09-23T02:00:00Z, 30m) { log(t) }\n}\n", []string{`"range" is not supported for arguments of these types.`}},
	}
	for _, tt := range tests {
		if got := limitsOf(t, tt.text); !slices.Equal(got, tt.want) {
			t.Errorf("%s: got %q, want %q", tt.fact, got, tt.want)
		}
	}
}
