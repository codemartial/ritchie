package check

import (
	"fmt"
	"slices"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/syntax"
)

// later is the part of the typing of an expression that needs fixed types.
type later struct {
	cell *syntax.Open
	run  func()
}

var literalTypes = map[syntax.Kind][]syntax.Type{
	syntax.IntLit:       {intType, named("Int8"), named("Int16"), named("Int32"), named("Byte"), named("BitSet"), decimalType},
	syntax.FloatLit:     {floatType, decimalType},
	syntax.StringLit:    {stringType},
	syntax.RawStringLit: {stringType},
	syntax.BytesLit:     {bytesType},
	syntax.RawBytesLit:  {bytesType},
	syntax.DurationLit:  {named("Duration")},
	syntax.DateLit:      {named("Date")},
	syntax.TimeLit:      {named("Time")},
	syntax.DateTimeLit:  {named("DateTime")},
	syntax.KwTrue:       {boolType},
	syntax.KwFalse:      {boolType},
}

// possible reports whether a type is one of a list.
func possible(of []syntax.Type, t syntax.Type) bool {
	return slices.ContainsFunc(of, func(u syntax.Type) bool { return Same(u, t) })
}

// solver fixes literal types and can undo what a rejected row fixed.
type solver struct {
	c     *checker
	trail []change
}

// change is a literal type as it was before a solver changed it.
type change struct {
	cell *syntax.Open
	was  syntax.Open
}

func (s *solver) save(o *syntax.Open) { s.trail = append(s.trail, change{o, *o}) }

func (s *solver) set(o *syntax.Open, t syntax.Type) {
	s.save(o)
	o.Is = t
}

func (s *solver) undo(n int) {
	for _, ch := range slices.Backward(s.trail[n:]) {
		*ch.cell = ch.was
	}
	s.trail = s.trail[:n]
}

// prune replaces each fixed literal type within a type by the type it has.
func prune(t syntax.Type) syntax.Type {
	switch t := t.(type) {
	case *syntax.Open:
		if t.Is != nil {
			return prune(t.Is)
		}
	case *syntax.Array:
		if e := prune(t.Elem); e != t.Elem {
			return &syntax.Array{Origin: t.Origin, Elem: e, Length: t.Length}
		}
	case *syntax.Dict:
		if k, v := prune(t.Key), prune(t.Value); k != t.Key || v != t.Value {
			return &syntax.Dict{Origin: t.Origin, Key: k, Value: v}
		}
	case *syntax.Nullable:
		if e := prune(t.Elem); e != t.Elem {
			return nullable(e)
		}
	}
	return t
}

func pruned(ts []syntax.Type) []syntax.Type {
	out := make([]syntax.Type, len(ts))
	for i, t := range ts {
		if t != nil {
			out[i] = prune(t)
		}
	}
	return out
}

// cells appends the literal types within a type that are not fixed.
func cells(t syntax.Type, out []*syntax.Open) []*syntax.Open {
	switch t := t.(type) {
	case *syntax.Open:
		if t.Is != nil {
			return cells(t.Is, out)
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	case *syntax.Array:
		return cells(t.Elem, out)
	case *syntax.Dict:
		return cells(t.Value, cells(t.Key, out))
	case *syntax.Nullable:
		return cells(t.Elem, out)
	}
	return out
}

func isOpen(t syntax.Type) bool { return t != nil && len(cells(t, nil)) > 0 }

// admits reports whether a type is among those possible for a literal.
func (c *checker) admits(o *syntax.Open, t syntax.Type) bool {
	return possible(o.Of, unwrap(c.plain(t)))
}

// meet returns the type that two types share, fixing the literal types within them.
func (s *solver) meet(a, b syntax.Type, inside bool) (syntax.Type, bool) {
	a, b = prune(a), prune(b)
	if a == b {
		return a, true
	}
	ao, aok := a.(*syntax.Open)
	bo, bok := b.(*syntax.Open)
	switch {
	case aok && bok:
		of := slices.DeleteFunc(slices.Clone(ao.Of), func(t syntax.Type) bool { return !possible(bo.Of, t) })
		if len(of) == 0 {
			return nil, false
		}
		s.save(ao)
		ao.Of = of
		s.set(bo, ao)
		return ao, true
	case bok:
		return s.meet(b, a, inside)
	case aok:
		if !s.c.admits(ao, b) {
			return nil, false
		}
		if inside {
			s.set(ao, b)
		} else {
			s.set(ao, unwrap(b))
		}
		return b, true
	case !isOpen(a) && !isOpen(b):
		if inside {
			return a, Same(a, b)
		}
		return join(a, b)
	}
	x, xn := a.(*syntax.Nullable)
	y, yn := b.(*syntax.Nullable)
	if xn || yn {
		if xn != yn && inside {
			return nil, false
		}
		if xn {
			a = x.Elem
		}
		if yn {
			b = y.Elem
		}
		e, ok := s.meet(a, b, inside)
		if !ok {
			return nil, false
		}
		return nullable(e), true
	}
	switch x := a.(type) {
	case *syntax.Array:
		y, ok := b.(*syntax.Array)
		if !ok {
			return nil, false
		}
		xn, xf := lengthOf(x)
		yn, yf := lengthOf(y)
		if xn != yn || xf != yf {
			return nil, false
		}
		e, ok := s.meet(x.Elem, y.Elem, true)
		return &syntax.Array{Elem: e, Length: x.Length}, ok
	case *syntax.Dict:
		y, ok := b.(*syntax.Dict)
		if !ok {
			return nil, false
		}
		k, kok := s.meet(x.Key, y.Key, true)
		v, vok := s.meet(x.Value, y.Value, true)
		return &syntax.Dict{Key: k, Value: v}, kok && vok
	}
	return nil, false
}

// one reports whether two array types are one type, fixing the literal types within them.
func (s *solver) one(a, b syntax.Type) bool {
	_, ok := s.meet(a, b, true)
	return ok
}

// try is meet that fixes nothing where the types share no type.
func (c *checker) try(a, b syntax.Type) (syntax.Type, bool) {
	s := &solver{c: c}
	t, ok := s.meet(a, b, false)
	if !ok {
		s.undo(0)
		return nil, false
	}
	return t, true
}

// one reports whether two types are one type, fixing the literal types within them where they are.
func (c *checker) one(a, b syntax.Type) bool {
	s := &solver{c: c}
	if !s.one(a, b) {
		s.undo(0)
		return false
	}
	return true
}

// column is the entries of a collection literal that have one type.
type column struct {
	xs    []syntax.Expr
	elem  syntax.Type
	types []syntax.Type
	bad   bool
}

// entry types one entry of a column, where the first entry whose type is fixed gives the column its type.
func (c *checker) entry(col *column, i int, sc *scope, r *routine) {
	if col.types == nil {
		col.types = make([]syntax.Type, len(col.xs))
	}
	x := col.xs[i]
	switch {
	case col.elem != nil:
		col.types[i] = c.assign(x, sc, r, col.elem)
	case empty(x):
		return
	default:
		if col.types[i] = c.inferOne(x, sc, r, nil); col.types[i] != nil && !isOpen(col.types[i]) {
			col.elem = col.types[i]
		}
	}
	col.bad = col.bad || col.types[i] == nil
}

// share returns the one type of the entries of a column.
func (c *checker) share(col *column, sc *scope, r *routine) syntax.Type {
	if col.bad {
		return nil
	}
	all := col.elem
	for i, t := range col.types {
		if t == nil || !isOpen(t) {
			continue
		}
		if all == nil {
			all = t
			continue
		}
		m, ok := c.try(all, t)
		if !ok || col.elem != nil && !Same(m, all) {
			c.mismatch(col.xs[i], t, all)
			return nil
		}
		all = m
	}
	for i, x := range col.xs {
		switch {
		case col.types[i] != nil:
		case all == nil:
			all = c.inferOne(x, sc, r, nil)
		case !isOpen(all):
			if c.assign(x, sc, r, all) == nil {
				return nil
			}
		default:
			t := c.inferOne(x, sc, r, all)
			if t == nil {
				return nil
			}
			if isNone(t) {
				c.faultAt(x, diagnostics.TypeMismatch, fmt.Sprintf("none cannot stand where %s is required", show(all)))
				return nil
			}
			if _, ok := c.try(all, t); !ok {
				c.mismatch(x, t, all)
				return nil
			}
		}
		if all == nil {
			return nil
		}
	}
	return prune(all)
}

// beside gives the unfixed operands of an operator the type that its fixed operands share, where they admit it.
func (c *checker) beside(types []syntax.Type) {
	var all syntax.Type
	for _, t := range types {
		if isOpen(t) || isNone(t) {
			continue
		}
		if all == nil {
			all = t
		} else if j, ok := join(all, t); ok {
			all = j
		}
	}
	if all == nil {
		return
	}
	for _, t := range types {
		if isOpen(t) {
			c.try(all, t)
		}
	}
}

// openResults selects among rows under types that are not all fixed, and returns the results that stay unfixed.
func (c *checker) openResults(rows []*builtin.Row, types []syntax.Type, want syntax.Type) ([]syntax.Type, bool) {
	var open []*syntax.Open
	fixed := false
	for _, t := range types {
		if isOpen(t) {
			open = cells(t, open)
		} else {
			fixed = true
		}
	}
	if len(open) == 0 {
		return nil, false
	}
	type solution struct {
		row            *builtin.Row
		cells, results []syntax.Type
	}
	var all []solution
	for _, row := range rows {
		s := &solver{c: c}
		got, bind, _ := c.selectRowUnder([]*builtin.Row{row}, types, s)
		if got == nil {
			continue
		}
		one := solution{row: row, cells: make([]syntax.Type, len(open))}
		for i, o := range open {
			one.cells[i] = prune(o)
		}
		for _, t := range row.Results {
			one.results = append(one.results, prune(instantiate(t, bind, want)))
		}
		all = append(all, one)
		s.undo(0)
		if fixed {
			break
		}
	}
	switch len(all) {
	case 0:
		return nil, false
	case 1:
		_, bind, _ := c.selectRowUnder([]*builtin.Row{all[0].row}, types, &solver{c: c})
		var out []syntax.Type
		for _, t := range all[0].row.Results {
			out = append(out, prune(instantiate(t, bind, want)))
		}
		return out, slices.ContainsFunc(types, isOpen)
	}
	for i, o := range open {
		o.Of = slices.DeleteFunc(slices.Clone(o.Of), func(t syntax.Type) bool {
			return !slices.ContainsFunc(all, func(s solution) bool { return isOpen(s.cells[i]) || Same(unwrap(s.cells[i]), t) })
		})
	}
	same := func(a, b syntax.Type) bool { return a == b || Same(a, b) }
	every := func(f func(solution) bool) bool {
		return !slices.ContainsFunc(all, func(s solution) bool { return !f(s) })
	}
	var out []syntax.Type
	for k, first := range all[0].results {
		var t syntax.Type
		if every(func(s solution) bool { return same(s.results[k], first) }) {
			t = first
		}
		for i := range open {
			if t == nil && every(func(s solution) bool { return same(s.results[k], s.cells[i]) }) {
				t = open[i]
			}
		}
		if t == nil {
			for _, o := range open {
				o.Is = fallback(o)
			}
			return nil, false
		}
		out = append(out, t)
	}
	for j := range open {
		for i := range j {
			if every(func(s solution) bool { return same(s.cells[i], s.cells[j]) }) {
				c.try(open[i], open[j])
			}
		}
	}
	return out, true
}

// fallback is the type of a literal that nothing fixes.
func fallback(o *syntax.Open) syntax.Type { return o.Of[0] }

// unfixed introduces the type of a numeric literal and the work that its value needs once the type is fixed.
func (c *checker) unfixed(at syntax.Expr, lit *syntax.Lit, negative bool) syntax.Type {
	o := &syntax.Open{Origin: lit.Origin, Of: literalTypes[lit.Kind]}
	c.pending = append(c.pending, later{o, func() {
		n := len(c.faults)
		t := c.literalValue(at, lit, negative, prune(o))
		c.attach(lit, t)
		c.attach(at, t)
		if negative && len(c.faults) > n {
			c.p.constant[at] = nil
		}
	}})
	return o
}

func (c *checker) after(run func()) { c.pending = append(c.pending, later{nil, run}) }

// whenFixed runs f with a type now, or once the literal types within it are fixed.
func (c *checker) whenFixed(t syntax.Type, f func(syntax.Type)) {
	if !isOpen(t) {
		f(prune(t))
		return
	}
	c.after(func() { f(prune(t)) })
}

// fix fixes what a root expression left unfixed and runs the work that waited for it.
func (c *checker) fix(mark int, types, want []syntax.Type) []syntax.Type {
	if len(c.pending) == mark {
		return types
	}
	for i, t := range types {
		if i < len(want) && want[i] != nil && t != nil {
			w := want[i]
			if f, ok := w.(*syntax.Future); ok {
				w = f.Elem
			}
			c.try(w, t)
		}
	}
	work := slices.Clone(c.pending[mark:])
	c.pending = c.pending[:mark]
	for _, l := range work {
		if l.cell != nil {
			if o, ok := prune(l.cell).(*syntax.Open); ok {
				o.Is = fallback(o)
			}
		}
	}
	for _, l := range work {
		l.run()
	}
	return pruned(types)
}

// empty reports whether an expression is none or an empty collection, or a conditional between two of them.
func empty(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Ternary:
		return empty(x.Then) && empty(x.Else)
	case *syntax.Lit:
		return x.Kind == syntax.KwNone
	case *syntax.ArrayLit, *syntax.DictLit:
		return contextual(x)
	}
	return false
}

// negated reports whether an expression is a negated numeric literal.
func negated(x syntax.Expr) bool {
	p, ok := x.(*syntax.Prim)
	if !ok || p.Op != "-" || len(p.Args) != 1 {
		return false
	}
	lit, ok := p.Args[0].(*syntax.Lit)
	return ok && (lit.Kind == syntax.IntLit || lit.Kind == syntax.FloatLit)
}

// holdsNarrow reports whether a type is or holds an integer type narrower than Int.
func (c *checker) holdsNarrow(t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.Array:
		return c.holdsNarrow(t.Elem)
	case *syntax.Dict:
		return c.holdsNarrow(t.Key) || c.holdsNarrow(t.Value)
	case *syntax.Nullable:
		return c.holdsNarrow(t.Elem)
	}
	w := width(c.plain(t))
	return w != 0 && w < 64
}
