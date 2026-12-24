// This file reports the forms of other languages that Ritchie excludes, each with the
// Ritchie form that takes its place.
package syntax

import (
	"ritchie.dev/internal/diagnostics"
)

var localFunction = "Write a function at the top level of a module, or a closure in the body of a function, as in " + diagnostics.Code("(Int) -> Int inc = x => x + 1")

var typeFirst = "Write the type before the name, as in " + diagnostics.Code("Int n = 5")

var noBitOperators = ", because integers have no bit operators"

var foreignWords = map[string]string{
	"while": ". Write a condition loop with " + diagnostics.Code("for") + ", as in " + diagnostics.Code("for n < 3 { ... }"),
	"var":   ". " + typeFirst,
	"let":   ". " + typeFirst,
	"val":   ". " + typeFirst,
	"const": ". Write the type before an uppercase name, as in " + diagnostics.Code("Int LIMIT = 5"),
	"defer": ". Write the statement before each exit of the block",
	"fn":    ". " + localFunction,
	"func":  ". " + localFunction,
}

// foreignStatement reports a statement that begins as one of another language does.
func (p *parser) foreignStatement() {
	t := p.tok()
	switch t.Kind {
	case Variable:
		form, foreign := foreignWords[t.Text]
		switch {
		case foreign && (p.beginsOperand(1) || p.bodyAfterParens(1)):
			p.failAt(t.Start, t.End, diagnostics.ExcludedForm, "Ritchie has no "+diagnostics.Code(t.Text)+form)
		case p.bodyAfterParens(1) || p.resultAfterParens(1):
			p.failAt(t.Start, t.End, diagnostics.UnexpectedToken, localFunction)
		}
	case LParen:
		start := p.pos
		if p.speculate(func() { p.next(); p.typeList(RParen); p.expect(RParen) }) {
			p.suffixedFuncType(start)
		}
		p.pos = start
	}
}

// beginsOperand reports whether the token at offset i begins an operand or a block.
func (p *parser) beginsOperand(i int) bool {
	switch t := p.peek(i); t.Kind {
	case LParen, LBracket, Minus:
		return false
	case LBrace:
		return true
	default:
		return startsExpr(t)
	}
}

// closing returns the offset of the parenthesis that closes the one at offset i, or -1.
func (p *parser) closing(i int) int {
	depth := 0
	for ; ; i++ {
		switch p.peek(i).Kind {
		case LParen:
			depth++
		case RParen:
			depth--
		case EOF:
			return -1
		}
		if depth == 0 {
			if p.peek(i).Kind == RParen {
				return i
			}
			return -1
		}
	}
}

// bodyAfterParens reports whether a brace follows the parentheses that open at offset i.
func (p *parser) bodyAfterParens(i int) bool {
	end := p.closing(i)
	return end >= 0 && p.peek(end+1).Kind == LBrace
}

// resultAfterParens reports whether a result type with a body follows the parentheses that open at offset i.
func (p *parser) resultAfterParens(i int) bool {
	end := p.closing(i)
	if end < 0 || p.peek(end+1).Kind != Arrow {
		return false
	}
	start := p.pos
	defer func() { p.pos = start }()
	p.pos += end + 2
	return p.speculate(func() { p.returnType() }) && (p.at(LBrace) || p.at(FatArrow) || p.at(Bar))
}

// closureResult reports a closure that writes its result type.
func (p *parser) closureResult() {
	if p.resultAfterParens(0) {
		t := p.peek(p.closing(0) + 1)
		p.failAt(t.Start, t.End, diagnostics.UnexpectedToken, "a closure does not write its result type. Write the closure with "+diagnostics.Code("=>")+", as in "+diagnostics.Code("(Int n) => n + 2")+" or "+diagnostics.Code("n => { return n + 2 }"))
	}
}

// suffixedFuncType reports an array or a nullable suffix at the current token after a function type.
func (p *parser) suffixedFuncType(start int) {
	if p.at(LBracket) || p.at(Question) {
		p.failAt(p.toks[start].Start, p.prevEnd(), diagnostics.UnexpectedToken, "an array or a nullable of a function type needs a type alias. Declare the alias first, as in "+diagnostics.Code("Step = (Int) -> Int")+" and "+diagnostics.Code("Step[]"))
	}
}

// bitOperator reports a bit operator after an operand, where the shifts are written with two adjacent angles.
func (p *parser) bitOperator() {
	t, next := p.tok(), p.peek(1)
	switch {
	case t.Kind == Bar && !p.pattern:
		p.failAt(t.Start, t.End, diagnostics.UnexpectedToken, "Ritchie has no "+diagnostics.Code("|")+" between values"+noBitOperators+". Use "+diagnostics.Code("or")+" between Bool operands")
	case t.End == next.Start && (t.Kind == Less && (next.Kind == Less || next.Kind == LessEq) || t.Kind == Greater && (next.Kind == Greater || next.Kind == GreaterEq)):
		p.failAt(t.Start, next.End, diagnostics.UnexpectedToken, "Ritchie has no "+diagnostics.Code(t.Text+next.Text)+noBitOperators)
	}
}

// foreignDefine reports := in a declaration of a variable.
func (p *parser) foreignDefine() {
	if t := p.tok(); t.Kind == Define {
		p.failAt(t.Start, t.End, diagnostics.ExcludedForm, diagnostics.Code(":=")+" does not declare a variable. "+typeFirst)
	}
}

// foreignQuestion reports a ? that is attached to the operand before it and that no operand of a ternary follows.
func (p *parser) foreignQuestion() {
	t := p.tok()
	if t.Start != p.prevEnd() {
		return
	}
	switch next := p.peek(1); {
	case next.Kind == Dot:
		p.failAt(t.Start, next.End, diagnostics.ExcludedForm, "Ritchie has no "+diagnostics.Code("?.")+". "+narrowing)
	case next.Kind == KwIf, next.Kind == KwMatch, next.Kind == Invalid, startsExpr(next):
	default:
		p.failAt(t.Start, t.End, diagnostics.ExcludedForm, "Ritchie has no "+diagnostics.Code("?")+" after a value, because an error propagates to the caller without an operator. "+narrowing)
	}
}

// foreignIndex reports a ? that is attached to the operand before it and to the index after it.
func (p *parser) foreignIndex(before int, q, open Token) {
	if !p.at(Colon) && open.Kind == LBracket && q.Start == before && q.End == open.Start {
		p.failAt(q.Start, open.End, diagnostics.ExcludedForm, "Ritchie has no "+diagnostics.Code("?[")+". "+narrowing)
	}
}
