package syntax

import "testing"

func TestStreamDeclarationParses(t *testing.T) {
	input := "Orders~> {\n    Placed {\n        String #shop\n        Int number\n    }\n    Paid {\n        Int number\n        Int amount = 0\n    }\n}\n\nnumber(Orders~> e, orders::Orders~>Paid paid) -> Int {\n    match e {\n        case Orders~>Placed p => { return p.number }\n        any => { return paid.number }\n    }\n}\n"
	for _, written := range []string{input, "Orders~> {\n    Placed { String #shop, Int number }\n    Paid { Int number, Int amount = 0 }\n}\n\nnumber(Orders~> e, orders::Orders~>Paid paid) -> Int {\n    match e {\n        case Orders~>Placed p => return p.number\n        any => return paid.number\n    }\n}\n"} {
		f, diags := parseText("case.ri", written)
		if len(diags) > 0 {
			t.Fatal(describe(diags))
		}
		if got := Print(f); got != input {
			t.Errorf("got\n%s\nwant\n%s", got, input)
		}
		stream, ok := f.Decls[0].(*Stream)
		if !ok || stream.Name != "Orders~>" || len(stream.Events) != 2 {
			t.Fatalf("the first declaration is %T, want the stream Orders~> with two events", f.Decls[0])
		}
		if placed := stream.Events[0]; placed.Name != "Placed" || !placed.Fields[0].Key || placed.Fields[1].Key {
			t.Errorf("the event %s marks its fields %t and %t as the ordering key, want Placed with true and false", placed.Name, placed.Fields[0].Key, placed.Fields[1].Key)
		}
		var types []string
		Inspect(f.Decls[1], func(n Node) bool {
			if named, ok := n.(*Named); ok {
				types = append(types, Print(named))
			}
			return true
		})
		want := []string{"Orders~>", "orders::Orders~>Paid", "Int", "Orders~>Placed"}
		if len(types) != len(want) {
			t.Fatalf("the function writes the types %v, want %v", types, want)
		}
		for i := range want {
			if types[i] != want[i] {
				t.Errorf("type %d is %s, want %s", i, types[i], want[i])
			}
		}
	}
}

func TestAKeyMarkStandsOnlyInAnEvent(t *testing.T) {
	if _, diags := parseText("case.ri", "Order { Int #number }\n"); len(diags) == 0 {
		t.Error("a struct field with a key mark parsed, want a diagnostic")
	}
}
