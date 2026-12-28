//go:build ephemeral

// This file parses the SELECT statements that the compiler writes for the queries
// of a program, which use a small part of the SQL of SQLite.
package store

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	literalNode = "literal"
	columnNode  = "column"
	paramNode   = "parameter"
	existsNode  = "exists"
	withinNode  = "in"
	absentNode  = "is null"
	presentNode = "is not null"
	starNode    = "*all"
)

// node is one expression, where Text is the qualifier of a column and Value a literal, a parameter index, or a column.
type node struct {
	op       string
	text     string
	value    any
	args     []*node
	distinct bool
	sub      *selection
}

// source is one table of a FROM clause: records, a subquery, or the elements of a JSON array.
type source struct {
	alias    string
	table    int
	sub      *selection
	each     *node
	optional bool
	on       *node
}

// selection is one SELECT statement.
type selection struct {
	columns []*node
	names   []string
	from    []*source
	where   []*node
	group   []*node
	having  *node
	order   []*node
	desc    []bool
	limit   *node
}

// token is one lexical element, whose kind is a word, a string, a number, an operator, or the end.
type token struct {
	kind byte
	text string
}

const (
	endToken      = 0
	wordToken     = 'w'
	stringToken   = 's'
	numberToken   = 'n'
	operatorToken = 'o'
)

// scanner reads the tokens of a statement and keeps the first error.
type scanner struct {
	text string
	i    int
	next token
	err  error
}

func wordByte(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
}

// fail records an error at the current position and ends the token sequence.
func (s *scanner) fail(message string) {
	if s.err == nil {
		s.err = fmt.Errorf("store: the statement of a query has %s before byte %d of %q", message, s.i, s.text)
	}
	s.next = token{}
}

// advance reads the next token.
func (s *scanner) advance() {
	for s.i < len(s.text) && strings.IndexByte(" \t\r\n", s.text[s.i]) >= 0 {
		s.i++
	}
	if s.err != nil || s.i == len(s.text) {
		s.next = token{}
		return
	}
	from := s.i
	switch c := s.text[s.i]; {
	case c == '\'':
		var b strings.Builder
		for {
			end := strings.IndexByte(s.text[s.i+1:], '\'')
			if end < 0 {
				s.fail("an open string")
				return
			}
			b.WriteString(s.text[s.i+1 : s.i+1+end])
			s.i += end + 2
			if s.i == len(s.text) || s.text[s.i] != '\'' {
				break
			}
			b.WriteByte('\'')
		}
		s.next = token{stringToken, b.String()}
	case c >= '0' && c <= '9':
		for s.i < len(s.text) && (s.text[s.i] == '.' || s.text[s.i] >= '0' && s.text[s.i] <= '9') {
			s.i++
		}
		s.next = token{numberToken, s.text[from:s.i]}
	case wordByte(c):
		for s.i < len(s.text) && wordByte(s.text[s.i]) {
			s.i++
		}
		s.next = token{wordToken, s.text[from:s.i]}
	default:
		s.i++
		for _, long := range []string{"->>", "->", "||", "<>", "<=", ">="} {
			if strings.HasPrefix(s.text[from:], long) {
				s.i = from + len(long)
				break
			}
		}
		s.next = token{operatorToken, s.text[from:s.i]}
	}
}

// take passes the next token when it is an operator or a keyword and reports whether it was.
func (s *scanner) take(text string) bool {
	if s.next.text != text || s.next.kind != operatorToken && s.next.kind != wordToken {
		return false
	}
	s.advance()
	return true
}

// need passes an operator or a keyword that the grammar requires.
func (s *scanner) need(text string) {
	if !s.take(text) {
		s.fail("no " + strconv.Quote(text))
	}
}

// word passes an identifier and returns it.
func (s *scanner) word() string {
	text := s.next.text
	if s.next.kind != wordToken {
		s.fail("no identifier")
		return ""
	}
	s.advance()
	return text
}

// integer passes a number without a fraction and returns it.
func (s *scanner) integer() int {
	n, err := strconv.Atoi(s.next.text)
	if s.next.kind != numberToken || err != nil {
		s.fail("no integer")
		return 0
	}
	s.advance()
	return n
}

// parse returns the selection of a statement.
func parse(statement string) (*selection, error) {
	s := &scanner{text: statement}
	s.advance()
	q := s.selection()
	if s.next.kind != endToken {
		s.fail("surplus text")
	}
	return q, s.err
}

// selection parses one SELECT statement.
func (s *scanner) selection() *selection {
	q := &selection{}
	if s.need("SELECT"); s.err != nil {
		return q
	}
	for more := true; more; more = s.take(",") {
		q.columns = append(q.columns, s.expression())
		name := ""
		if s.take("AS") {
			name = s.word()
		}
		q.names = append(q.names, name)
	}
	s.need("FROM")
	q.from = append(q.from, s.source())
	for {
		if s.take(",") {
			q.from = append(q.from, s.source())
			continue
		}
		if !s.take("LEFT") {
			break
		}
		s.need("JOIN")
		src := s.source()
		s.need("ON")
		src.optional, src.on = true, s.expression()
		q.from = append(q.from, src)
	}
	if s.take("WHERE") {
		q.where = conjuncts(s.expression(), nil)
	}
	if s.take("GROUP") {
		s.need("BY")
		q.group = s.list()
	}
	if s.take("HAVING") {
		q.having = s.expression()
	}
	if s.take("ORDER") {
		s.need("BY")
		for more := true; more; more = s.take(",") {
			q.order = append(q.order, s.expression())
			q.desc = append(q.desc, s.take("DESC"))
		}
	}
	if s.take("LIMIT") {
		q.limit = s.expression()
	}
	return q
}

// conjuncts appends the operands of the outer AND operators of a condition.
func conjuncts(n *node, out []*node) []*node {
	if n.op == "AND" {
		return conjuncts(n.args[1], conjuncts(n.args[0], out))
	}
	return append(out, n)
}

// source parses one table of a FROM clause.
func (s *scanner) source() *source {
	src := &source{table: -1}
	switch {
	case s.take("{"):
		src.table = s.integer()
		s.need("}")
	case s.take("json_each"):
		s.need("(")
		src.each = s.expression()
		s.need(")")
	default:
		s.need("(")
		src.sub = s.selection()
		s.need(")")
	}
	if s.take("AS") {
		src.alias = s.word()
	}
	return src
}

// list parses expressions that commas separate.
func (s *scanner) list() []*node {
	out := []*node{s.expression()}
	for s.take(",") {
		out = append(out, s.expression())
	}
	return out
}

var levels = [][]string{{"OR"}, {"AND"}, nil, {"=", "<>"}, {"<", "<=", ">", ">="}, {"||", "->", "->>"}}

const (
	negationLevel = 2
	equalityLevel = 3
)

// expression parses an expression.
func (s *scanner) expression() *node { return s.level(0) }

// level parses an expression whose operators have at least the precedence of a level.
func (s *scanner) level(n int) *node {
	if n == len(levels) {
		return s.primary()
	}
	if n == negationLevel {
		if s.take("NOT") {
			return &node{op: "NOT", args: []*node{s.level(n)}}
		}
		return s.level(n + 1)
	}
	left := s.level(n + 1)
	for s.err == nil {
		op := s.next.text
		taken := false
		for _, candidate := range levels[n] {
			if op == candidate {
				taken = s.take(op)
				break
			}
		}
		switch {
		case taken:
			left = &node{op: op, args: []*node{left, s.level(n + 1)}}
		case n == equalityLevel && s.take("IS"):
			left = &node{op: absentNode, args: []*node{left}}
			if s.take("NOT") {
				left.op = presentNode
			}
			s.need("NULL")
		case n == equalityLevel && s.take("IN"):
			s.need("(")
			left = &node{op: withinNode, args: []*node{left}, sub: s.selection()}
			s.need(")")
		default:
			return left
		}
	}
	return left
}

// primary parses a literal, a parameter, a column, a call, a test for a row, or an expression in parentheses.
func (s *scanner) primary() *node {
	switch t := s.next; t.kind {
	case stringToken:
		s.advance()
		return &node{op: literalNode, value: t.text}
	case numberToken:
		return s.number("")
	case operatorToken:
		switch {
		case s.take("("):
			n := s.expression()
			s.need(")")
			return n
		case s.take("?"):
			return &node{op: paramNode, value: s.integer() - 1}
		case s.take("-"):
			return s.number("-")
		}
	case wordToken:
		s.advance()
		switch {
		case t.text == "NULL":
			return &node{op: literalNode}
		case t.text == "EXISTS":
			s.need("(")
			n := &node{op: existsNode, sub: s.selection()}
			s.need(")")
			return n
		case s.take("("):
			return s.call(t.text)
		case s.take("."):
			return &node{op: columnNode, text: t.text, value: s.word()}
		}
		return &node{op: columnNode, value: t.text}
	}
	s.fail("no expression")
	return &node{op: literalNode}
}

// number parses a numeric literal after its sign.
func (s *scanner) number(sign string) *node {
	digits := sign + s.next.text
	if s.next.kind != numberToken {
		s.fail("no number")
		return &node{op: literalNode}
	}
	s.advance()
	if n, err := strconv.ParseInt(digits, 10, 64); err == nil {
		return &node{op: literalNode, value: n}
	}
	f, err := strconv.ParseFloat(digits, 64)
	if err != nil {
		s.fail("the malformed number " + digits)
	}
	return &node{op: literalNode, value: f}
}

// call parses the arguments of a function after its opening parenthesis.
func (s *scanner) call(name string) *node {
	n := &node{op: name}
	if s.take(")") {
		return n
	}
	if s.take("*") {
		n.args = []*node{{op: starNode}}
	} else {
		n.distinct = s.take("DISTINCT")
		n.args = s.list()
	}
	s.need(")")
	return n
}
