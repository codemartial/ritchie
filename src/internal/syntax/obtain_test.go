package syntax

import (
	"slices"
	"testing"
)

func TestGetOrCreateThenBlockLowers(t *testing.T) {
	tests := []struct {
		fact  string
		input string
		want  string
	}{
		{"a statement declares the variable that holds whether the expression created the instance",
			"main() {\n    $Pet[tag: 7] else create $Pet { name: \"rex\" } then {\n        log(1)\n    }\n}\n",
			"main() {\n    Bool c1_ = $Pet[tag: 7] else create $Pet { name: \"rex\" }\n    if c1_ {\n        log(1)\n    }\n}\n"},
		{"the value of a declaration of one variable adds the variable that holds whether the expression created the instance",
			"main() {\n    $Pet rex = $Pet[tag: 7] else create $Pet { name: \"rex\" } then {\n        log(1)\n    }\n}\n",
			"main() {\n    $Pet rex, Bool c1_ = $Pet[tag: 7] else create $Pet { name: \"rex\" }\n    if c1_ {\n        log(1)\n    }\n}\n"},
		{"each expansion of a file takes its own names",
			"one() {\n    $Pet[tag: 7] else create $Pet {} then {\n        log(1)\n    }\n}\n\ntwo() {\n    $Pet[tag: 8] else create $Pet {} then {\n        log(2)\n    }\n}\n",
			"one() {\n    Bool c1_ = $Pet[tag: 7] else create $Pet {}\n    if c1_ {\n        log(1)\n    }\n}\n\ntwo() {\n    Bool c2_ = $Pet[tag: 8] else create $Pet {}\n    if c2_ {\n        log(2)\n    }\n}\n"},
		{"the conditional statement stands after the handler of the statement",
			"main() {\n    $Pet[tag: 7] else create $Pet {} then {\n        log(1)\n    } handle {\n        Duplicate! => return\n    }\n}\n",
			"main() {\n    Bool c1_ = $Pet[tag: 7] else create $Pet {} handle {\n        Duplicate! => { return }\n    }\n    if c1_ {\n        log(1)\n    }\n}\n"},
		{"a get-or-create without a then block keeps its form",
			"main() {\n    $Pet rex = $Pet[tag: 7] else create $Pet { name: \"rex\" }\n    $Pet[tag: 8] else create $Pet { name: \"tom\" }\n}\n",
			"main() {\n    $Pet rex = $Pet[tag: 7] else create $Pet { name: \"rex\" }\n    $Pet[tag: 8] else create $Pet { name: \"tom\" }\n}\n"},
		{"the value of an assignment keeps its then block, which the checker reports",
			"main() {\n    rex = $Pet[tag: 7] else create $Pet {} then {\n        log(1)\n    }\n}\n",
			"main() {\n    rex = $Pet[tag: 7] else create $Pet {} then {\n        log(1)\n    }\n}\n"},
		{"a creation stands as a statement",
			"main() {\n    create $Pet { tag: 7 }\n}\n",
			"main() {\n    create $Pet { tag: 7 }\n}\n"},
	}
	for _, tt := range tests {
		f, diags := parseText("case.ri", tt.input)
		if len(diags) > 0 {
			t.Errorf("%s: %s", tt.fact, describe(diags))
			continue
		}
		if got := Print(f); got != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.fact, got, tt.want)
		}
	}
}

func TestDeclarationSelectsGetOrCreate(t *testing.T) {
	f, diags := parseText("case.ri", "main() {\n    $Pet rex, Bool made = $Pet[tag: 7] else create $Pet {}\n    $Pet tom = $Pet[tag: 8] else create $Pet {}\n    Bool new = $Pet[tag: 9] else create $Pet {}\n}\n")
	if len(diags) > 0 {
		t.Fatal(describe(diags))
	}
	var forms []string
	Inspect(f, func(n Node) bool {
		if g, ok := n.(*GetOrCreate); ok {
			switch {
			case g.Created && !g.Flag:
				forms = append(forms, "both")
			case g.Flag && !g.Created:
				forms = append(forms, "flag")
			case !g.Flag:
				forms = append(forms, "entity")
			}
		}
		return true
	})
	if want := []string{"both", "entity", "flag"}; !slices.Equal(forms, want) {
		t.Errorf("the declarations of two variables, of an entity, and of a Bool yield %v, want %v", forms, want)
	}
}

func TestLookupFormsPrint(t *testing.T) {
	tests := []struct {
		fact, input string
		form        LookupForm
		key         string
	}{
		{"brackets select an instance", "$Pet[tag: 7]", Selecting, "tag"},
		{"get takes a unique field", "$Pet.get(tag: 7)", Getting, "tag"},
		{"get takes an identity", "$Pet.get(id)", Getting, ""},
		{"has takes a unique field", "has($Pet, tag: 7)", Testing, "tag"},
		{"has takes an identity", "has($Pet, id)", Testing, ""},
	}
	for _, tt := range tests {
		text := "use($Pet# id) {\n    log(" + tt.input + ")\n}\n"
		f, diags := parseText("case.ri", text)
		if len(diags) > 0 {
			t.Errorf("%s: %s", tt.fact, describe(diags))
			continue
		}
		if got := Print(f); got != text {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.fact, got, text)
		}
		found := false
		Inspect(f, func(n Node) bool {
			if l, ok := n.(*Lookup); ok {
				found = l.Form == tt.form && l.Key == tt.key
			}
			return true
		})
		if !found {
			t.Errorf("%s: the program holds no lookup of form %d with the key %q", tt.fact, tt.form, tt.key)
		}
	}
}
