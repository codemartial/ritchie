// This file gives a get-or-create the form that its statement requires: the
// entity, the flag that holds whether the expression created the instance, or
// both. A get-or-create with a then block becomes a declaration that takes the
// flag and a conditional statement on the flag that holds the block.
package syntax

import "fmt"

// flagType reports whether a written type is the built-in Bool.
func flagType(t Type) bool {
	n, ok := t.(*Named)
	return ok && n.Module == "" && n.Name == "Bool" && len(n.Args) == 0
}

// obtained returns the statements of a statement whose value is a get-or-create, with or without a handler: a declaration of two variables yields the entity and whether the expression created the instance, a declaration of one Bool variable yields that flag alone, and a get-or-create with a then block becomes a declaration that yields the flag in a variable that the parser declares, with the entity when the program declares a variable for it, followed by the conditional statement that executes the block after a creation, which stands after the handler.
func (p *parser) obtained(s Stmt) []Stmt {
	handled, _ := s.(*Handled)
	inner := s
	if handled != nil {
		inner = handled.Stmt
	}
	var g *GetOrCreate
	var decl *VarDecl
	switch inner := inner.(type) {
	case *VarDecl:
		if len(inner.Values) != 1 {
			return []Stmt{s}
		}
		g, _ = inner.Values[0].(*GetOrCreate)
		decl = inner
		switch {
		case g == nil || g.Then != nil:
		case len(inner.Targets) == 2:
			g.Created = true
		case len(inner.Targets) == 1 && flagType(inner.Targets[0].Type):
			g.Flag = true
		}
	case *ExprStmt:
		g, _ = inner.X.(*GetOrCreate)
	}
	if g == nil || g.Then == nil || decl != nil && len(decl.Targets) != 1 {
		return []Stmt{s}
	}
	p.implied++
	at := g.Origin
	at.End = at.Start
	typed := func(c Form) Origin {
		o := at
		o.Construct = c
		return o
	}
	created := fmt.Sprintf("c%d_", p.implied)
	flag := &VarTarget{Origin: typed(VarDeclStmt), Type: &Named{Origin: typed(NamedType), Name: "Bool"}, Name: created, Implied: true}
	then := g.Then
	g.Then = nil
	if decl == nil {
		decl = &VarDecl{Origin: inner.Where(), Targets: []*VarTarget{flag}, Values: []Expr{g}}
		decl.Construct = VarDeclStmt
		g.Flag = true
	} else {
		decl.Targets = append(decl.Targets, flag)
		g.Created = true
	}
	cond := &If{Origin: then.Origin, Cond: &Name{Origin: typed(NameExpr), Name: created}, Then: then}
	cond.Construct = IfStmt
	var first Stmt = decl
	if handled != nil {
		handled.Stmt = decl
		first = handled
	}
	return []Stmt{first, cond}
}
