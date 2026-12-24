// This file is the presence rule of the lowering: a bare nullable path in a condition
// becomes its presence test, a source match over a nullable becomes a match without a
// subject over the presence test, and a narrowed use stays as written, because the
// kernel checker types it by the presence facts.
package lower

import (
	"ritchie.dev/internal/syntax"
)

// tracked reports whether a source expression is a path that the presence rule of the kernel tracks.
func (l *lowerer) tracked(x syntax.Expr) bool {
	return pathOf(x) != "" && !l.p.ReadsConstant(x)
}

// condition lowers a condition, where a bare path of nullable type is the presence test p != none.
func (l *lowerer) condition(x syntax.Expr) syntax.Expr {
	if pathOf(x) != "" {
		if _, ok := l.p.TypeOf(x).(*syntax.Nullable); ok {
			return presenceTest(l.expr(x, nil), "!=")
		}
	}
	return l.expr(x, named(x.Where(), "Bool"))
}

// presenceTest returns the comparison of a lowered nullable with none, the presence test of the kernel.
func presenceTest(x syntax.Expr, op string) *syntax.Prim {
	o := x.Where()
	return &syntax.Prim{Origin: o, Op: op, Args: []syntax.Expr{x, &syntax.Lit{Origin: o, Kind: syntax.KwNone, Text: "none"}}}
}

// settled returns the value of a comparison with the literal none whose other operand has a constant value.
func (l *lowerer) settled(x *syntax.Prim) (syntax.Expr, bool) {
	if len(x.Args) != 2 || x.Op != "==" && x.Op != "!=" {
		return nil, false
	}
	for i, a := range x.Args {
		if v := l.p.Constant(a); v != nil && isNone(x.Args[1-i]) {
			if isNone(v) == (x.Op == "==") {
				return &syntax.Lit{Origin: x.Origin, Kind: syntax.KwTrue, Text: "true"}, true
			}
			return &syntax.Lit{Origin: x.Origin, Kind: syntax.KwFalse, Text: "false"}, true
		}
	}
	return nil, false
}

// isNone reports whether an expression is the literal none.
func isNone(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	return ok && lit.Kind == syntax.KwNone
}

// nullableSubject reports whether a match selects among the members of a nullable value.
func (l *lowerer) nullableSubject(s *syntax.Match) bool {
	if s.Subject == nil {
		return false
	}
	if _, ok := l.p.TypeOf(s.Subject).(*syntax.Nullable); !ok {
		return false
	}
	member := false
	for _, a := range s.Arms {
		member = member || a.Kind == syntax.TypedArm || a.Kind == syntax.NoneArm
	}
	switch s.Subject.(type) {
	case *syntax.Prim, *syntax.Format, *syntax.IndexRead, *syntax.Slice:
		return false
	}
	return member && !l.runs(s.Subject)
}

// runs reports whether an expression is a call that the kernel program holds.
func (l *lowerer) runs(x syntax.Expr) bool { return isCall(x) && l.p.Constant(x) == nil }

// nullableMatch lowers a source match over a nullable to a match without a subject.
func (l *lowerer) nullableMatch(s *syntax.Match) []syntax.Stmt {
	o := s.Origin
	t := l.p.TypeOf(s.Subject)
	subject := l.expr(s.Subject, nil)
	var head []syntax.Stmt
	if !l.tracked(s.Subject) {
		tmp := l.fresh("t")
		head = append(head, &syntax.VarDecl{Origin: o, Targets: []*syntax.VarTarget{{Origin: o, Type: l.written(t, o), Name: tmp}}, Values: []syntax.Expr{subject}})
		l.declare(tmp, t)
		subject = name(o, tmp)
	}
	equal := func(p syntax.Expr) syntax.Expr {
		return &syntax.Prim{Origin: p.Where(), Op: "==", Args: []syntax.Expr{copyPath(subject), l.expr(p, t)}}
	}
	var arms []loweredArm
	for _, arm := range s.Arms {
		switch arm.Kind {
		case syntax.TypedArm:
			arms = append(arms, loweredArm{arm: l.memberArm(arm, subject)})
		case syntax.NoneArm:
			var body syntax.Stmt = block(arm.Origin, nil)
			if arm.Body != nil {
				body = l.body(arm.Body)
			}
			arms = append(arms, loweredArm{arm: caseArm(arm.Origin, presenceTest(copyPath(subject), "=="), body)})
		default:
			arms = append(arms, l.arm(arm, equal))
		}
	}
	return append(head, &syntax.Match{Origin: o, Arms: nestArms(o, func() syntax.Expr { return nil }, arms)})
}

// memberArm lowers a member arm of a source match over a nullable to the arm of its presence test.
func (l *lowerer) memberArm(arm *syntax.Arm, subject syntax.Expr) *syntax.Arm {
	l.push()
	defer l.pop()
	var stmts []syntax.Stmt
	if arm.Binding != "" {
		l.declare(arm.Binding, l.p.LocalType(arm))
		stmts = append(stmts, &syntax.VarDecl{Origin: arm.Origin, Targets: []*syntax.VarTarget{{Origin: arm.Origin, Type: l.erase(arm.Type), Name: arm.Binding}}, Values: []syntax.Expr{copyPath(subject)}})
	}
	if arm.Body != nil {
		switch b := l.body(arm.Body).(type) {
		case *syntax.Block:
			stmts = append(stmts, b.Stmts...)
		default:
			stmts = append(stmts, b)
		}
	}
	return caseArm(arm.Origin, presenceTest(copyPath(subject), "!="), block(arm.Origin, stmts))
}
