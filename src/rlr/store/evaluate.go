//go:build ephemeral

// This file compiles a parsed SELECT statement to Go functions and evaluates it over
// the records of a snapshot, with the value and comparison rules of SQLite.
package store

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// plan is one compiled statement, which several executions share.
type plan struct {
	query *query
	slots int
	folds int
}

// execution is the state of one evaluation: the current row of each source and the results of the aggregates.
type execution struct {
	ctx       context.Context
	args      []any
	tables    [][][]any
	rows      [][]any
	results   []any
	documents map[string]*document
	steps     int
}

// eval computes one expression in the state of an execution.
type eval func(e *execution) (any, error)

// query is one compiled selection.
type query struct {
	columns []eval
	sources []*input
	filters [][]eval
	group   []eval
	folds   []*aggregate
	grouped bool
	having  eval
	order   []eval
	desc    []bool
	limit   eval
}

// input is one compiled source with the place of its current row.
type input struct {
	slot     int
	names    []string
	table    int
	sub      *query
	array    eval
	optional bool
	on       eval
}

// aggregate is one aggregate call with the place of its result.
type aggregate struct {
	slot  int
	arg   eval
	start func() Fold
}

// scalar is a function that a package of the runtime defines for statements.
type scalar struct {
	arity int32
	f     func(args []any) (any, error)
}

var (
	scalars    = map[string]scalar{}
	aggregates = map[string]func() Fold{}
)

// DefineScalar registers a deterministic function for every statement that a store prepares afterwards.
func DefineScalar(name string, arity int32, f func(args []any) (any, error)) error {
	scalars[name] = scalar{arity, f}
	return nil
}

// DefineAggregate registers a deterministic aggregate function of one argument for every statement that a store prepares afterwards.
func DefineAggregate(name string, start func() Fold) error {
	aggregates[name] = start
	return nil
}

// compiler assigns the places of a statement and resolves the columns of the selections that enclose an expression.
type compiler struct {
	plan   *plan
	tables int
	scopes []*query
	reach  int
	inside bool
}

// prepare compiles the statement of a query over a number of tables.
func prepare(statement string, tables int) (*plan, error) {
	parsed, err := parse(statement)
	if err != nil {
		return nil, err
	}
	c := &compiler{plan: &plan{}, tables: tables, reach: -1}
	c.plan.query, err = c.selection(parsed)
	return c.plan, err
}

// selection compiles one SELECT statement inside the scopes of the compiler.
func (c *compiler) selection(s *selection) (*query, error) {
	q := &query{desc: s.desc, filters: make([][]eval, len(s.from)+1)}
	c.scopes = append(c.scopes, q)
	defer func() { c.scopes = c.scopes[:len(c.scopes)-1] }()
	var fault error
	compile := func(n *node) eval {
		f, err := c.expression(n)
		fault = errors.Join(fault, err)
		return f
	}
	list := func(nodes []*node) []eval {
		var out []eval
		for _, n := range nodes {
			out = append(out, compile(n))
		}
		return out
	}
	for _, src := range s.from {
		in := &input{table: src.table, optional: src.optional}
		switch {
		case src.sub != nil:
			sub, err := c.selection(src.sub)
			if err != nil {
				return nil, err
			}
			in.sub, in.names = sub, qualified(src.alias, src.sub.names)
		case src.each != nil:
			in.array, in.names = compile(src.each), qualified(src.alias, []string{"value", "fullkey"})
		default:
			if src.table >= c.tables {
				return nil, fmt.Errorf("store: the statement reads the table %d of %d", src.table, c.tables)
			}
			in.names = qualified(src.alias, []string{"id", "s"})
		}
		in.slot = c.plan.slots
		c.plan.slots++
		q.sources = append(q.sources, in)
		if src.on != nil {
			in.on = compile(src.on)
		}
	}
	for _, n := range s.where {
		outer := c.reach
		c.reach = -1
		f := compile(n)
		depth := 0
		for i, in := range q.sources {
			if in.slot <= c.reach {
				depth = i + 1
			}
		}
		q.filters[depth] = append(q.filters[depth], f)
		c.reach = max(outer, c.reach)
	}
	q.group = list(s.group)
	q.columns = list(s.columns)
	if s.having != nil {
		q.having = compile(s.having)
	}
	q.grouped = len(q.group) > 0 || len(q.folds) > 0
	q.order = list(s.order)
	if s.limit != nil {
		q.limit = compile(s.limit)
	}
	return q, fault
}

// qualified returns the columns of a source, each with the alias of the source and a period before it.
func qualified(alias string, names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = alias + "." + n
	}
	return out
}

// column resolves a column in the nearest enclosing selection that has it.
func (c *compiler) column(qualifier, name string) (eval, error) {
	for _, q := range slices.Backward(c.scopes) {
		for _, in := range q.sources {
			for k, full := range in.names {
				if qualifier != "" && full == qualifier+"."+name || qualifier == "" && full[strings.IndexByte(full, '.')+1:] == name {
					c.reach = max(c.reach, in.slot)
					slot := in.slot
					return func(e *execution) (any, error) {
						if row := e.rows[slot]; row != nil {
							return row[k], nil
						}
						return nil, nil
					}, nil
				}
			}
		}
	}
	return nil, fmt.Errorf("store: the statement reads the unknown column %s.%s", qualifier, name)
}

// expression compiles one expression.
func (c *compiler) expression(n *node) (eval, error) {
	switch n.op {
	case literalNode:
		v := n.value
		return func(*execution) (any, error) { return v, nil }, nil
	case columnNode:
		return c.column(n.text, n.value.(string))
	case paramNode:
		at := n.value.(int)
		return func(e *execution) (any, error) {
			if at < 0 || at >= len(e.args) {
				return nil, fmt.Errorf("store: the statement reads the argument %d of %d", at+1, len(e.args))
			}
			return e.args[at], nil
		}, nil
	}
	if start := c.fold(n); start != nil {
		return c.aggregate(n, start)
	}
	args := make([]eval, len(n.args))
	for i, a := range n.args {
		var err error
		if args[i], err = c.expression(a); err != nil {
			return nil, err
		}
	}
	if n.sub != nil {
		sub, err := c.selection(n.sub)
		if err != nil {
			return nil, err
		}
		if n.op == existsNode {
			return exists(sub), nil
		}
		return within(args[0], sub), nil
	}
	switch n.op {
	case "AND", "OR":
		return logical(n.op == "OR", args[0], args[1]), nil
	case "coalesce":
		return func(e *execution) (any, error) {
			for _, a := range args {
				if v, err := a(e); err != nil || v != nil {
					return v, err
				}
			}
			return nil, nil
		}, nil
	case "json_object":
		return object(n.args, args)
	}
	f, err := function(n.op, len(args))
	if err != nil {
		return nil, err
	}
	return func(e *execution) (any, error) {
		var held [4]any
		values := held[:0]
		for _, a := range args {
			v, err := a(e)
			if err != nil {
				return nil, err
			}
			values = append(values, v)
		}
		return f(e, values)
	}, nil
}

// fold returns the start of the evaluation of an aggregate call, or nil for another node.
func (c *compiler) fold(n *node) func() Fold {
	if len(n.args) != 1 {
		return nil
	}
	switch n.op {
	case "count":
		return func() Fold { return &count{distinct: n.distinct} }
	case "sum", "avg":
		return func() Fold { return &sum{average: n.op == "avg"} }
	case "min":
		return func() Fold { return &extreme{sign: -1} }
	case "max":
		return func() Fold { return &extreme{sign: 1} }
	}
	return aggregates[n.op]
}

// aggregate compiles an aggregate call of the innermost selection.
func (c *compiler) aggregate(n *node, start func() Fold) (eval, error) {
	if c.inside {
		return nil, fmt.Errorf("store: the aggregate %s of the statement stands inside another one", n.op)
	}
	a := &aggregate{slot: c.plan.folds, start: start, arg: func(*execution) (any, error) { return int64(1), nil }}
	c.plan.folds++
	if n.args[0].op != starNode {
		c.inside = true
		arg, err := c.expression(n.args[0])
		c.inside = false
		if err != nil {
			return nil, err
		}
		a.arg = arg
	}
	q := c.scopes[len(c.scopes)-1]
	q.folds = append(q.folds, a)
	return func(e *execution) (any, error) { return e.results[a.slot], nil }, nil
}

// texts evaluates the statement and returns the first column of its rows as text.
func (p *plan) texts(e *execution) ([]string, error) {
	e.rows, e.results, e.documents = make([][]any, p.slots), make([]any, p.folds), map[string]*document{}
	var out []string
	err := p.query.each(e, func(row []any) error {
		if row[0] == nil {
			return errors.New("store: a row of the statement is absent")
		}
		out = append(out, text(row[0]))
		return nil
	})
	return out, err
}

var errEnough = errors.New("store: no further row is needed")

// each evaluates the selection and passes its rows to visit in their order.
func (q *query) each(e *execution, visit func(row []any) error) error {
	limit := int64(math.MaxInt64)
	if q.limit != nil {
		v, err := q.limit(e)
		if err != nil {
			return err
		}
		n, ok := v.(int64)
		if !ok {
			return errors.New("store: the limit of a query is not an integer")
		}
		limit = n
	}
	type ranked struct{ row, keys []any }
	var held []ranked
	emit := func() error {
		row, err := values(e, q.columns)
		if err != nil {
			return err
		}
		if len(q.order) > 0 {
			keys, err := values(e, q.order)
			held = append(held, ranked{row, keys})
			return err
		}
		if limit--; limit < 0 {
			return errEnough
		}
		return visit(row)
	}
	var err error
	if q.grouped {
		err = q.groups(e, emit)
	} else {
		err = q.join(e, 0, emit)
	}
	if len(q.order) > 0 && err == nil {
		slices.SortStableFunc(held, func(a, b ranked) int {
			for i := range a.keys {
				if c := compare(a.keys[i], b.keys[i]); c != 0 {
					if q.desc[i] {
						return -c
					}
					return c
				}
			}
			return 0
		})
		for _, r := range held[:min(limit, int64(len(held)))] {
			if err = visit(r.row); err != nil {
				break
			}
		}
	}
	if err == errEnough && limit < 0 {
		return nil
	}
	return err
}

// values evaluates several expressions.
func values(e *execution, from []eval) ([]any, error) {
	out := make([]any, len(from))
	for i, f := range from {
		var err error
		if out[i], err = f(e); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// step ends an evaluation whose context has ended.
func (e *execution) step() error {
	if e.steps++; e.steps&255 == 0 {
		return e.ctx.Err()
	}
	return nil
}

// join calls visit for every combination of rows of the sources from the i-th on that the conditions admit.
func (q *query) join(e *execution, i int, visit func() error) error {
	if err := e.step(); err != nil {
		return err
	}
	for _, f := range q.filters[i] {
		if ok, err := holds(e, f); err != nil || !ok {
			return err
		}
	}
	if i == len(q.sources) {
		return visit()
	}
	in := q.sources[i]
	found := false
	err := in.each(e, func(row []any) error {
		e.rows[in.slot] = row
		if in.on != nil {
			if ok, err := holds(e, in.on); err != nil || !ok {
				return errors.Join(err, e.step())
			}
		}
		found = true
		return q.join(e, i+1, visit)
	})
	if err != nil || found || !in.optional {
		return err
	}
	e.rows[in.slot] = nil
	return q.join(e, i+1, visit)
}

// each passes the rows of a source to visit.
func (in *input) each(e *execution, visit func(row []any) error) error {
	if in.sub != nil {
		return in.sub.each(e, visit)
	}
	if in.array == nil {
		for _, row := range e.tables[in.table] {
			if err := visit(row); err != nil {
				return err
			}
		}
		return nil
	}
	v, err := in.array(e)
	if err != nil || v == nil {
		return err
	}
	d, err := e.document(text(v))
	if err != nil {
		return err
	}
	for i, element := range d.elements {
		value, err := member(element)
		if err != nil {
			return err
		}
		if err := visit([]any{value, "$[" + strconv.Itoa(i) + "]"}); err != nil {
			return err
		}
	}
	return nil
}

// group is one group of rows with the row that represents it and the state of its aggregates.
type group struct {
	rows  [][]any
	folds []Fold
}

// groups calls emit for every admitted group of a grouped selection, which its first row represents, or the row that last moved its last min or max.
func (q *query) groups(e *execution, emit func() error) error {
	var held []*group
	at := map[string]*group{}
	lead := -1
	for i, a := range q.folds {
		if _, ok := a.start().(*extreme); ok {
			lead = i
		}
	}
	start := func() *group {
		g := &group{rows: make([][]any, len(q.sources))}
		for _, a := range q.folds {
			g.folds = append(g.folds, a.start())
		}
		held = append(held, g)
		return g
	}
	if len(q.group) == 0 {
		at[""] = start()
	}
	first := true
	var id []byte
	err := q.join(e, 0, func() error {
		id = id[:0]
		for _, f := range q.group {
			v, err := f(e)
			if err != nil {
				return err
			}
			id = appendIdentity(id, v)
		}
		g := at[string(id)]
		fresh := g == nil
		if fresh {
			g = start()
			at[string(id)] = g
		}
		for i, a := range q.folds {
			v, err := a.arg(e)
			if err != nil {
				return err
			}
			if err := g.folds[i].Step([]any{plain(v)}); err != nil {
				return err
			}
		}
		if fresh || first || lead >= 0 && g.folds[lead].(*extreme).moved {
			for i, in := range q.sources {
				g.rows[i] = e.rows[in.slot]
			}
		}
		first = false
		return nil
	})
	if err != nil {
		return err
	}
	for _, g := range held {
		for i, in := range q.sources {
			e.rows[in.slot] = g.rows[i]
		}
		for i, a := range q.folds {
			v, err := g.folds[i].Final()
			if err != nil {
				return err
			}
			if e.results[a.slot], err = stored(v); err != nil {
				return err
			}
		}
		if q.having != nil {
			if ok, err := holds(e, q.having); err != nil {
				return err
			} else if !ok {
				continue
			}
		}
		if err := emit(); err != nil {
			return err
		}
	}
	return nil
}

// appendIdentity appends the bytes of a value, which are equal for two values that compare as equal.
func appendIdentity(b []byte, v any) []byte {
	v = identity(v)
	b = append(b, byte(rank(v)))
	switch v := v.(type) {
	case int64:
		return binary.BigEndian.AppendUint64(append(b, 'i'), uint64(v))
	case float64:
		return binary.BigEndian.AppendUint64(append(b, 'r'), math.Float64bits(v))
	case string:
		return append(binary.AppendUvarint(b, uint64(len(v))), v...)
	case blob:
		return append(binary.AppendUvarint(b, uint64(len(v))), v...)
	}
	return b
}

// plain returns the form in which a function receives a value, where a byte string is a text.
func plain(v any) any {
	if b, ok := v.(blob); ok {
		return string(b)
	}
	return v
}

// truth reports whether a value is true and whether it is known.
func truth(v any) (value, known bool) {
	switch v := v.(type) {
	case int64:
		return v != 0, true
	case float64:
		return v != 0, true
	}
	return false, v != nil
}

// holds reports whether a condition is true, where an absent value is not.
func holds(e *execution, f eval) (bool, error) {
	v, err := f(e)
	value, _ := truth(v)
	return value, err
}

// number returns the integer that stands for a truth value.
func number(b bool) any {
	if b {
		return int64(1)
	}
	return int64(0)
}

// logical compiles AND, or OR, over conditions that can be absent.
func logical(or bool, left, right eval) eval {
	return func(e *execution) (any, error) {
		a, err := left(e)
		if err != nil {
			return nil, err
		}
		l, lknown := truth(a)
		if lknown && l == or {
			return number(or), nil
		}
		b, err := right(e)
		if err != nil {
			return nil, err
		}
		r, rknown := truth(b)
		switch {
		case rknown && r == or:
			return number(or), nil
		case !lknown || !rknown:
			return nil, nil
		}
		return number(!or), nil
	}
}

// exists compiles the test for a row of a subquery.
func exists(sub *query) eval {
	return func(e *execution) (any, error) {
		err := sub.each(e, func([]any) error { return errEnough })
		if err == errEnough {
			return number(true), nil
		}
		return number(false), err
	}
}

// within compiles the test for a value among the rows of a subquery.
func within(value eval, sub *query) eval {
	return func(e *execution) (any, error) {
		v, err := value(e)
		if err != nil {
			return nil, err
		}
		rows, absent := 0, false
		err = sub.each(e, func(row []any) error {
			rows++
			if row[0] == nil {
				absent = true
			} else if v != nil && compare(v, row[0]) == 0 {
				return errEnough
			}
			return nil
		})
		switch {
		case err == errEnough:
			return number(true), nil
		case err != nil:
			return nil, err
		case rows > 0 && (absent || v == nil):
			return nil, nil
		}
		return number(false), nil
	}
}

// object compiles json_object, where the value of a json call enters the object as it is.
func object(nodes []*node, args []eval) (eval, error) {
	if len(args)%2 != 0 {
		return nil, errors.New("store: json_object has a name without a value")
	}
	return func(e *execution) (any, error) {
		b := []byte{'{'}
		for i := 0; i < len(args); i += 2 {
			name, err := args[i](e)
			if err != nil {
				return nil, err
			}
			v, err := args[i+1](e)
			if err != nil {
				return nil, err
			}
			if i > 0 {
				b = append(b, ',')
			}
			if b, err = jsontext.AppendQuote(b, text(name)); err != nil {
				return nil, err
			}
			b = append(b, ':')
			if op := nodes[i+1].op; v != nil && (op == "json" || op == "->") {
				b = append(b, text(v)...)
			} else if b, err = appendJSON(b, v); err != nil {
				return nil, err
			}
		}
		return string(append(b, '}')), nil
	}, nil
}

// appendJSON appends the JSON text of a value.
func appendJSON(b []byte, v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return append(b, "null"...), nil
	case int64:
		return strconv.AppendInt(b, v, 10), nil
	case float64:
		if math.IsInf(v, 0) {
			return nil, errors.New("store: an infinite number has no JSON text")
		}
		n := len(b)
		b = strconv.AppendFloat(b, v, 'g', -1, 64)
		if bytes.IndexAny(b[n:], ".e") < 0 {
			b = append(b, ".0"...)
		}
		return b, nil
	case string:
		return jsontext.AppendQuote(b, v)
	}
	return nil, errors.New("store: a byte string has no JSON text")
}

var comparisons = map[string]func(c int) bool{
	"=":  func(c int) bool { return c == 0 },
	"<>": func(c int) bool { return c != 0 },
	"<":  func(c int) bool { return c < 0 },
	"<=": func(c int) bool { return c <= 0 },
	">":  func(c int) bool { return c > 0 },
	">=": func(c int) bool { return c >= 0 },
}

// call is a function of a statement over evaluated arguments.
type call func(e *execution, args []any) (any, error)

var builtins = map[string]struct {
	arity int
	f     call
}{
	absentNode:  {1, func(_ *execution, a []any) (any, error) { return number(a[0] == nil), nil }},
	presentNode: {1, func(_ *execution, a []any) (any, error) { return number(a[0] != nil), nil }},
	"NOT": {1, func(_ *execution, a []any) (any, error) {
		value, known := truth(a[0])
		if !known {
			return nil, nil
		}
		return number(!value), nil
	}},
	"||": {2, func(_ *execution, a []any) (any, error) {
		if a[0] == nil || a[1] == nil {
			return nil, nil
		}
		return text(a[0]) + text(a[1]), nil
	}},
	"->":  {2, func(e *execution, a []any) (any, error) { return e.extract(a[0], a[1], false) }},
	"->>": {2, func(e *execution, a []any) (any, error) { return e.extract(a[0], a[1], true) }},
	"json": {1, func(_ *execution, a []any) (any, error) {
		if s, ok := a[0].(string); ok && !jsontext.Value(s).IsValid() {
			return nil, fmt.Errorf("store: the text %q is not JSON", s)
		}
		return a[0], nil
	}},
	"json_quote": {1, func(_ *execution, a []any) (any, error) {
		b, err := appendJSON(nil, a[0])
		return string(b), err
	}},
	"hex": {1, func(_ *execution, a []any) (any, error) {
		return strings.ToUpper(hex.EncodeToString([]byte(text(a[0])))), nil
	}},
	"substr": {2, func(_ *execution, a []any) (any, error) {
		from, ok := a[1].(int64)
		if a[0] == nil || !ok || from < 1 {
			return nil, nil
		}
		s := text(a[0])
		for ; from > 1 && s != ""; from-- {
			_, n := utf8.DecodeRuneInString(s)
			s = s[n:]
		}
		return s, nil
	}},
	"max": {2, func(_ *execution, a []any) (any, error) {
		if a[0] == nil || a[1] == nil {
			return nil, nil
		}
		if compare(a[0], a[1]) < 0 {
			return a[1], nil
		}
		return a[0], nil
	}},
}

// function returns the function of a name for a number of arguments.
func function(name string, arity int) (call, error) {
	if test := comparisons[name]; test != nil {
		return func(_ *execution, a []any) (any, error) {
			if a[0] == nil || a[1] == nil {
				return nil, nil
			}
			return number(test(compare(a[0], a[1]))), nil
		}, nil
	}
	if b, known := builtins[name]; known && b.arity == arity {
		return b.f, nil
	}
	s, known := scalars[name]
	if !known || int(s.arity) != arity {
		return nil, fmt.Errorf("store: the statement calls the unknown function %s with %d arguments", name, arity)
	}
	return func(_ *execution, a []any) (any, error) {
		given := make([]any, len(a))
		for i, v := range a {
			given[i] = plain(v)
		}
		v, err := s.f(given)
		if err != nil {
			return nil, err
		}
		return stored(v)
	}, nil
}

// count is the aggregate count, which counts each value once when it is distinct.
type count struct {
	distinct bool
	seen     map[string]struct{}
	n        int64
}

func (c *count) Step(args []any) error {
	if args[0] == nil {
		return nil
	}
	if c.distinct {
		id := string(appendIdentity(nil, args[0]))
		if _, held := c.seen[id]; held {
			return nil
		}
		if c.seen == nil {
			c.seen = map[string]struct{}{}
		}
		c.seen[id] = struct{}{}
	}
	c.n++
	return nil
}

func (c *count) Final() (any, error) { return c.n, nil }

// sum is the aggregate sum of numbers, or their average, with the compensated summation of SQLite.
type sum struct {
	average    bool
	total, low float64
	n          int64
}

func (s *sum) Step(args []any) error {
	var f float64
	switch v := args[0].(type) {
	case nil:
		return nil
	case int64:
		f = float64(v)
	case float64:
		f = v
	default:
		return fmt.Errorf("store: a %T has no sum", v)
	}
	s.n++
	next := s.total + f
	if math.Abs(s.total) > math.Abs(f) {
		s.low += (s.total - next) + f
	} else {
		s.low += (f - next) + s.total
	}
	s.total = next
	return nil
}

func (s *sum) Final() (any, error) {
	if s.n == 0 {
		return nil, nil
	}
	total := s.total
	if !math.IsInf(s.low, 0) && !math.IsNaN(s.low) {
		total += s.low
	}
	if s.average {
		total /= float64(s.n)
	}
	return total, nil
}

// extreme is the aggregate min or max in the order of stored values, where moved reports whether the last step replaced the held one.
type extreme struct {
	sign  int
	held  any
	moved bool
}

func (x *extreme) Step(args []any) error {
	v := args[0]
	x.moved = x.held == nil || v != nil && compare(v, x.held)*x.sign > 0
	if x.moved {
		x.held = v
	}
	return nil
}

func (x *extreme) Final() (any, error) { return x.held, nil }

// document is one JSON object or array with the text of each part.
type document struct {
	members  map[string]string
	elements []string
}

// document returns the parts of a JSON text, which one execution reads once.
func (e *execution) document(s string) (*document, error) {
	if d := e.documents[s]; d != nil {
		return d, nil
	}
	d := &document{}
	r := jsontext.NewDecoder(strings.NewReader(s))
	kind := r.PeekKind()
	if kind == '{' || kind == '[' {
		if _, err := r.ReadToken(); err != nil {
			return nil, err
		}
		if kind == '{' {
			d.members = map[string]string{}
		}
		for r.PeekKind() != '}' && r.PeekKind() != ']' {
			name := ""
			if kind == '{' {
				t, err := r.ReadToken()
				if err != nil {
					return nil, err
				}
				name = t.String()
			}
			v, err := r.ReadValue()
			if err != nil {
				return nil, err
			}
			if kind == '{' {
				d.members[name] = string(v)
			} else {
				d.elements = append(d.elements, string(v))
			}
		}
	}
	e.documents[s] = d
	return d, nil
}

// extract returns the part of a JSON text at a path, as JSON text or as the value that it states.
func (e *execution) extract(from, path any, value bool) (any, error) {
	steps, ok := path.(string)
	if from == nil || !ok {
		return nil, nil
	}
	s := text(from)
	steps, rooted := strings.CutPrefix(steps, "$")
	if !rooted {
		return nil, fmt.Errorf("store: the JSON path %q does not begin at the root", steps)
	}
	for steps != "" {
		d, err := e.document(s)
		if err != nil {
			return nil, err
		}
		found := false
		if steps[0] == '[' {
			digits, rest, _ := strings.Cut(steps[1:], "]")
			i, err := strconv.Atoi(digits)
			if err != nil {
				return nil, fmt.Errorf("store: the JSON path has the malformed index %q", digits)
			}
			if found = i < len(d.elements); found {
				s = d.elements[i]
			}
			steps = rest
		} else {
			end := strings.IndexAny(steps[1:], ".[") + 1
			if end == 0 {
				end = len(steps)
			}
			var next string
			if next, found = d.members[steps[1:end]]; found {
				s = next
			}
			steps = steps[end:]
		}
		if !found {
			return nil, nil
		}
	}
	if value {
		return member(s)
	}
	return s, nil
}

// member returns the value that a JSON text states, where an object or an array is its own text.
func member(s string) (any, error) {
	if s == "" {
		return nil, errors.New("store: an empty text is not JSON")
	}
	switch s[0] {
	case 'n':
		return nil, nil
	case 't':
		return int64(1), nil
	case 'f':
		return int64(0), nil
	case '{', '[':
		return s, nil
	case '"':
		b, err := jsontext.AppendUnquote(nil, s)
		return string(b), err
	}
	if strings.IndexAny(s, ".eE") < 0 {
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, nil
		}
	}
	return strconv.ParseFloat(s, 64)
}
