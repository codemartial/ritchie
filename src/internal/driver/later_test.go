// This file checks for which instances a mutating call asks for the new state.
package driver

import (
	"regexp"
	"strings"
	"testing"

	"ritchie.dev/internal/gen"
)

const wallets = `$Wallet { unique String owner, Int cents = 0 }
$Wallet.cents() -> Int { return self.cents }
$Wallet.add(Int n) { self.cents += n }
$Wallet.pay($Wallet to, Int n) { self.cents -= n; to.cents += n }
show($Wallet w) { print(w.cents()) }

run($Wallet a, $Wallet b, $Wallet[] all) {
`

var changeCall = regexp.MustCompile(`\.Change\(.*?, (?:true|false), \[\]rlr\.UUId\{[^}]*\}, (nil|\[\]rlr\.UUId\{[^}]*\}), `)

// laterOf returns, for each mutating call of a body, the locals whose new state the call asks for.
func laterOf(t *testing.T, body string) string {
	t.Helper()
	var stderr strings.Builder
	source := wallets + body + "}\n\nmain() {\n    $Wallet a = create $Wallet { owner: \"a\" }\n    run(a, a, [a])\n}\n"
	inv := &invocation{h: Host{Name: "ritchie", Stdin: strings.NewReader(source), Stderr: &stderr, Dir: t.TempDir()}, inputs: []string{"-"}}
	set, _ := inv.selected()
	if set == nil {
		t.Fatal(stderr.String())
	}
	kernel, _ := inv.lower(set)
	if kernel == nil {
		t.Fatal(stderr.String())
	}
	set.main = mainOf(kernel)
	code, err := gen.Program(kernel, inv.options(set))
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range append(code.Modules, code.Main) {
		for _, m := range changeCall.FindAllStringSubmatch(c.Text, -1) {
			ids := strings.TrimSuffix(strings.TrimPrefix(m[1], "[]rlr.UUId{"), "}")
			out = append(out, strings.ReplaceAll(ids, "v_", ""))
		}
	}
	return strings.Join(out, "; ")
}

func TestMutationAsksForStatesReadLater(t *testing.T) {
	for _, c := range []struct{ fact, body, want string }{
		{"no later read", "    a.add(1)\n    print(b.cents())\n", "nil"},
		{"a later read", "    a.add(1)\n    print(a.cents())\n", "a"},
		{"an earlier read", "    print(a.cents())\n    a.add(1)\n", "nil"},
		{"a later mutation is not a read", "    a.add(1)\n    a.add(2)\n", "nil; nil"},
		{"a later message is not a read", "    a.add(1)\n    a->add(2)\n", "nil"},
		{"one participant is read", "    a.pay(b, 1)\n    print(b.cents())\n", "b"},
		{"both participants are read", "    a.pay(b, 1)\n    print(a.cents() + b.cents())\n", "a, b"},
		{"a read in a branch", "    a.add(1)\n    if b.cents() > 0 {\n        print(a.cents())\n    }\n", "a"},
		{"an earlier read in the same loop", "    for i in range(3) {\n        print(a.cents())\n        a.add(i)\n    }\n", "a"},
		{"a local of the loop", "    for i in range(3) {\n        $Wallet w = $Wallet[owner: f\"{i}\"]\n        print(w.cents())\n        w.add(i)\n    }\n", "nil"},
		{"a read in another loop over the same array", "    for w in all {\n        w.add(1)\n    }\n    for v in all {\n        print(v.cents())\n    }\n", "w"},
		{"a function that receives the instance", "    a.add(1)\n    show(a)\n", "a"},
	} {
		if got := laterOf(t, c.body); got != c.want {
			t.Errorf("%s: the calls ask for %q, want %q", c.fact, got, c.want)
		}
	}
}
