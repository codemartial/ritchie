package syntax

import "testing"

func TestQueryLoopBecomesCursorSteps(t *testing.T) {
	tests := []struct {
		fact  string
		input string
		want  string
	}{
		{"the block opens a cursor, fetches batches while the last one held a row, and closes the cursor",
			"main() {\n    for o in %open(1) {\n        log(o)\n    }\n}\n",
			"main() {\n    {\n        Int q1_ = %open.open_(1)\n        Bool more1_ = true\n        fetch1_: for more1_ {\n            more1_ = false\n            for o in %open.next_(q1_) {\n                more1_ = true\n                log(o)\n            }\n        }\n        %open.close_(q1_)\n    }\n}\n"},
		{"a break of the loop leaves the outer loop, and a return closes the cursor first",
			"find() -> Int {\n    for o in %Order.every() {\n        if o.n > 1 {\n            break\n        }\n        if o.n > 2 {\n            return 1\n        }\n    }\n    return 0\n}\n",
			"find() -> Int {\n    {\n        Int q1_ = %Order.every.open_()\n        Bool more1_ = true\n        fetch1_: for more1_ {\n            more1_ = false\n            for o in %Order.every.next_(q1_) {\n                more1_ = true\n                if o.n > 1 {\n                    break fetch1_\n                }\n                if o.n > 2 {\n                    %Order.every.close_(q1_)\n                    return 1\n                }\n            }\n        }\n        %Order.every.close_(q1_)\n    }\n    return 0\n}\n"},
		{"a break of a loop inside the body keeps its loop",
			"main() {\n    for o in %open() {\n        for {\n            break\n        }\n    }\n}\n",
			"main() {\n    {\n        Int q1_ = %open.open_()\n        Bool more1_ = true\n        fetch1_: for more1_ {\n            more1_ = false\n            for o in %open.next_(q1_) {\n                more1_ = true\n                for {\n                    break\n                }\n            }\n        }\n        %open.close_(q1_)\n    }\n}\n"},
		{"a handler on the loop is a handler on the block",
			"main() {\n    for o in %open() {\n        log(o)\n    } handle {\n        Unavailable! => return\n    }\n}\n",
			"main() {\n    {\n        Int q1_ = %open.open_()\n        Bool more1_ = true\n        fetch1_: for more1_ {\n            more1_ = false\n            for o in %open.next_(q1_) {\n                more1_ = true\n                log(o)\n            }\n        }\n        %open.close_(q1_)\n    } handle {\n        Unavailable! => { return }\n    }\n}\n"},
		{"a query call outside the source of a loop keeps its form",
			"main() {\n    %Order[] rows = %open(1)\n    for o in rows {\n        log(o)\n    }\n}\n",
			"main() {\n    %Order[] rows = %open(1)\n    for o in rows {\n        log(o)\n    }\n}\n"},
	}
	for _, tt := range tests {
		f, diags := parseText("case.ri", tt.input)
		if len(diags) > 0 {
			t.Errorf("%s: %s", tt.fact, describe(diags))
			continue
		}
		got := Print(f)
		if got != tt.want {
			t.Errorf("%s: got\n%s\nwant\n%s", tt.fact, got, tt.want)
			continue
		}
		again, diags := parseText("case.ri", got)
		if len(diags) > 0 || Print(again) != got {
			t.Errorf("%s: the printed program does not parse to itself: %s", tt.fact, describe(diags))
		}
	}
}

func TestQueryClausesPrintAsWritten(t *testing.T) {
	const text = "%pairs(Int floor) -> %Pair {\n    from $Customer c, $Order? o\n    where o.customer == c and o.total > -5 and o.rate < -0.5\n    select distinct {\n        name: c.name\n        number: o.number\n    }\n    sort name, number desc\n    limit 3\n}\n"
	f, diags := parseText("case.ri", text)
	if len(diags) > 0 {
		t.Fatal(describe(diags))
	}
	if got := Print(f); got != text {
		t.Errorf("got\n%s\nwant\n%s", got, text)
	}
}
