package syntax_test

import "testing"

func TestSourcedViewRejectsQueryClause(t *testing.T) {
	const holds = `A sourced view holds only a "from" clause and a "select" clause. `
	tests := []struct {
		body string
		want string
	}{
		{"from $Crate c\nwhere c.sealed == true\nselect { number: c.number }", `syntax.unexpected-token at case.ri:3:1 ` + holds + `Write the "where" clause in a query over the view, as in "%Line.rows() { from %Line r where ... }".`},
		{"from $Crate c\nselect { number: c.number }\nsort c.number", `syntax.unexpected-token at case.ri:4:1 ` + holds + `Write the "sort" clause in a query over the view, as in "%Line.rows() { from %Line r sort ... }".`},
		{"from $Crate c\ngroup by c.number\nselect { number: c.number }", `syntax.unexpected-token at case.ri:3:1 ` + holds + `Write the "group" clause in a query.`},
		{"from $Crate c\nnumber", `syntax.unexpected-token at case.ri:3:1 Add a select clause. The code has "number" here.`},
	}
	for _, tt := range tests {
		if _, diags := parsed("case.ri", "%Line {\n"+tt.body+"\n}\n"); diags != tt.want {
			t.Errorf("%q: diagnostics %s, want %s", tt.body, diags, tt.want)
		}
	}
}
