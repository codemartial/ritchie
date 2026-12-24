package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// BadExpr reports the byte position where parsing failed.
type BadExpr struct{ At int }

func (e *BadExpr) Error() string { return fmt.Sprintf("bad expression at %d", e.At) }

type parser struct {
	text string
	pos  int
}

func (p *parser) peek() byte {
	if p.pos >= len(p.text) {
		return 0
	}
	return p.text[p.pos]
}

func (p *parser) number() (int, error) {
	start := p.pos
	for c := p.peek(); c >= '0' && c <= '9'; c = p.peek() {
		p.pos++
	}
	if p.pos == start {
		return 0, &BadExpr{At: start}
	}
	return strconv.Atoi(p.text[start:p.pos])
}

func (p *parser) factor() (int, error) {
	if p.peek() != '(' {
		return p.number()
	}
	p.pos++
	v, err := p.expr()
	if err != nil {
		return 0, err
	}
	if p.peek() != ')' {
		return 0, &BadExpr{At: p.pos}
	}
	p.pos++
	return v, nil
}

func (p *parser) term() (int, error) {
	v, err := p.factor()
	if err != nil {
		return 0, err
	}
	for op := p.peek(); op == '*' || op == '/'; op = p.peek() {
		p.pos++
		rhs, err := p.factor()
		if err != nil {
			return 0, err
		}
		if op == '*' {
			v *= rhs
		} else {
			v /= rhs
		}
	}
	return v, nil
}

func (p *parser) expr() (int, error) {
	v, err := p.term()
	if err != nil {
		return 0, err
	}
	for op := p.peek(); op == '+' || op == '-'; op = p.peek() {
		p.pos++
		rhs, err := p.term()
		if err != nil {
			return 0, err
		}
		if op == '+' {
			v += rhs
		} else {
			v -= rhs
		}
	}
	return v, nil
}

func eval(text string) (int, error) {
	p := &parser{text: text}
	v, err := p.expr()
	if err != nil {
		return 0, err
	}
	if p.pos != len(text) {
		return 0, &BadExpr{At: p.pos}
	}
	return v, nil
}

func solve() string {
	var lines []string
	for _, in := range []string{"1+2*3", "(1+2)*3", "20/(3+1)-2", "2*(3+4)*5", "7-", "4)"} {
		v, err := eval(in)
		var bad *BadExpr
		if errors.As(err, &bad) {
			lines = append(lines, fmt.Sprintf("%s -> error at %d", in, bad.At))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s -> %d", in, v))
	}
	return strings.Join(lines, "\n")
}

func main() {
	total := 0
	var last string
	for range 100000 {
		last = solve()
		total += len(last)
	}
	fmt.Println(last)
	fmt.Printf("checksum %d\n", total)
}
