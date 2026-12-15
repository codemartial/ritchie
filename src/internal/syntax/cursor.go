// This file expands a loop over the rows of a query call into the cursor steps of
// the call, and parses the cursor step that follows a query call.
package syntax

import "fmt"

// cursorLoop returns the block of a loop whose source is a query call, which opens a cursor on the call, executes the loop of the program over each fetched batch until a batch holds no row, and closes the cursor after the last batch and before each return statement of the body, so that a break of the loop leaves the fetching loop and a handler on the loop is a handler on the block.
func (p *parser) cursorLoop(loop *IterFor) Stmt {
	call, ok := loop.Source.(*QueryCall)
	if !ok || call.Step != "" {
		return loop
	}
	p.implied++
	handle, more, outer := fmt.Sprintf("q%d_", p.implied), fmt.Sprintf("more%d_", p.implied), fmt.Sprintf("fetch%d_", p.implied)
	at := func(c Form) Origin {
		o := loop.Origin
		o.End = o.Start
		o.Construct = c
		return o
	}
	name := func(n string) Expr { return &Name{Origin: at(NameExpr), Name: n} }
	step := func(s string) *QueryCall {
		return &QueryCall{Origin: call.Origin, View: call.View, Name: call.Name, Step: s, Args: []*Arg{{Origin: at(ArgNode), Value: name(handle)}}}
	}
	declare := func(typ, local string, value Expr) Stmt {
		target := &VarTarget{Origin: at(VarDeclStmt), Type: &Named{Origin: at(NamedType), Name: typ}, Name: local, Implied: true}
		return &VarDecl{Origin: at(VarDeclStmt), Targets: []*VarTarget{target}, Values: []Expr{value}}
	}
	flag := func(kind Kind) Expr { return &Lit{Origin: at(LitExpr), Kind: kind, Text: kind.String()} }
	set := func(kind Kind) Stmt {
		return &Store{Origin: at(StoreStmt), Targets: []Expr{name(more)}, Values: []Expr{flag(kind)}}
	}
	closing := func() Stmt { return &ExprStmt{Origin: at(ExprStmtNode), X: step(CursorClose)} }
	opened := &QueryCall{Origin: call.Origin, View: call.View, Name: call.Name, Step: CursorOpen, Args: call.Args}
	leave(loop.Body, loop.Label, outer, closing)
	body := *loop.Body
	body.Stmts = append([]Stmt{set(KwTrue)}, loop.Body.Stmts...)
	inner := *loop
	inner.Source, inner.Body = step(CursorNext), &body
	fetch := &CondFor{Origin: at(CondForStmt), Label: outer, Cond: name(more), Body: &Block{Origin: at(BlockStmt), Stmts: []Stmt{set(KwFalse), &inner}}}
	o := loop.Origin
	o.Construct = BlockStmt
	return &Block{Origin: o, Stmts: []Stmt{declare("Int", handle, opened), declare("Bool", more, flag(KwTrue)), fetch, closing()}}
}

// cursorStep parses the cursor step that follows the name of a query in a call, or returns the empty text when the call has none.
func (p *parser) cursorStep() string {
	if p.at(Dot) && p.peek(1).Kind == Variable && cursorSteps[p.peek(1).Text] && p.peek(2).Kind == LParen {
		p.next()
		return p.next().Text
	}
	return ""
}

// leave prepares the body of a loop over a query for the outer loop that fetches its batches: a break of the loop, which has no label outside a nested loop or has the label of the loop, receives the label of the outer loop, and each return statement of a block receives the statement that closes the cursor before it, where the body of a closure is left as it is.
func leave(body *Block, label, outer string, closing func() Stmt) {
	var visit func(n Node, nested bool)
	visit = func(root Node, nested bool) {
		Inspect(root, func(n Node) bool {
			switch n := n.(type) {
			case *Closure:
				return false
			case *For, *CondFor, *IterFor:
				if n != root {
					visit(n, true)
					return false
				}
			case *Break:
				if (n.Label == "" && !nested) || (label != "" && n.Label == label) {
					n.Label = outer
				}
			case *Block:
				var stmts []Stmt
				for _, s := range n.Stmts {
					if _, returns := s.(*Return); returns {
						stmts = append(stmts, closing())
					}
					stmts = append(stmts, s)
				}
				n.Stmts = stmts
			}
			return true
		})
	}
	visit(body, false)
}
