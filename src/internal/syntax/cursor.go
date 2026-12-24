// This file expands a loop over the rows of a query call into the cursor steps of
// the call, and parses the cursor step that follows a query call.
package syntax

import "fmt"

// cursorLoop returns a statement as it is, or the block of a loop whose source is a query call.
func (p *parser) cursorLoop(s Stmt) Stmt {
	h, _ := s.(*Handled)
	loop, _ := s.(*IterFor)
	if h != nil {
		loop, _ = h.Stmt.(*IterFor)
	}
	if loop == nil || len(loop.Vars) != 1 {
		return s
	}
	call, ok := loop.Source.(*QueryCall)
	if !ok || call.Step != "" {
		return s
	}
	p.implied++
	handle := fmt.Sprintf("q%d_", p.implied)
	at := func(c Form) Origin {
		o := loop.Origin
		o.End = o.Start
		o.Construct = c
		return o
	}
	step := func(s string) *QueryCall {
		return &QueryCall{Origin: call.Origin, View: call.View, Name: call.Name, Step: s, Args: []*Arg{{Origin: at(ArgNode), Value: &Name{Origin: at(NameExpr), Name: handle}}}}
	}
	declare := func(typ Type, local string, value Expr) Stmt {
		return &VarDecl{Origin: at(VarDeclStmt), Targets: []*VarTarget{{Origin: at(VarDeclStmt), Type: typ, Name: local, Implied: true}}, Values: []Expr{value}}
	}
	row := loop.Vars[0]
	if !mentions(s, row) {
		row = Discarded
	}
	body := *loop.Body
	body.Stmts = append([]Stmt{declare(nil, row, step(CursorRow))}, loop.Body.Stmts...)
	var rows Stmt = &CondFor{Origin: loop.Origin, Label: loop.Label, Cond: step(CursorMore), Body: &body}
	if h != nil {
		protected := *h
		protected.Stmt = rows
		rows = &protected
	}
	opened := &QueryCall{Origin: call.Origin, View: call.View, Name: call.Name, Step: CursorOpen, Args: call.Args}
	o := s.Where()
	o.Construct = BlockStmt
	return &Block{Origin: o, Stmts: []Stmt{declare(&Named{Origin: at(NamedType), Name: "Int"}, handle, opened), rows}}
}

// mentions reports whether a statement reads, stores, or declares a variable of a name.
func mentions(s Stmt, name string) bool {
	found := false
	Inspect(s, func(n Node) bool {
		switch n := n.(type) {
		case *Name:
			found = found || n.Name == name
		case *VarTarget:
			found = found || n.Name == name
		}
		return !found
	})
	return found
}

// RowRead returns the cursor step of a declaration of the variable of a loop over a query.
func RowRead(d *VarDecl) *QueryCall {
	if len(d.Targets) != 1 || len(d.Values) != 1 {
		return nil
	}
	if q, ok := d.Values[0].(*QueryCall); ok && q.Step == CursorRow {
		return q
	}
	return nil
}

// RowLoop returns the declaration that reads the next row in a loop over the rows of a query.
func RowLoop(s *CondFor) *VarDecl {
	if q, ok := s.Cond.(*QueryCall); !ok || q.Step != CursorMore || len(s.Body.Stmts) == 0 {
		return nil
	}
	if d, ok := s.Body.Stmts[0].(*VarDecl); ok && RowRead(d) != nil {
		return d
	}
	return nil
}

// cursorStep parses the cursor step that follows the name of a query in a call.
func (p *parser) cursorStep() string {
	if p.at(Dot) && p.peek(1).Kind == Variable && cursorSteps[p.peek(1).Text] && p.peek(2).Kind == LParen {
		p.next()
		return p.next().Text
	}
	return ""
}
