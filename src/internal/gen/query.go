// This file maps the query forms: a view becomes the Go struct of its rows, a query
// one SQL statement over the stored state of its source entities and a unit of the
// inventory, and a query call or one of its cursor steps a dispatch to that unit.
package gen

import (
	"fmt"
	"slices"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/rlr"
)

// sqlOperand is one compiled value of a query: the SQL of its value, the SQL of its JSON text, and its type.
type sqlOperand struct {
	val, json string
	typ       syntax.Type
}

// sqlColumn is one column of a source or of a result.
type sqlColumn struct {
	name string
	sqlOperand
}

// sqlSource is one source variable in scope.
type sqlSource struct {
	src     *check.QuerySource
	id      string
	columns []sqlColumn
	table   int
}

// statement compiles the clauses of one query to SQL.
type statement struct {
	e          *emitter
	vars       []*sqlSource
	result     []sqlColumn
	aggregated bool
	tables     []string
	ids        []string
	slots      []syntax.Expr
}

// queries returns the query declarations of the modules that the root modules reach, in declaration order.
func (e *emitter) queries() []*syntax.Query {
	closure := e.closure()
	var out []*syntax.Query
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if d, ok := d.(*syntax.Query); ok && closure[f.File.Module] && e.p.QueryRows(d) != nil {
				out = append(out, d)
			}
		}
	}
	return out
}

// queryUnit returns the name of the unit of a query.
func queryUnit(en *resolve.Entry) string {
	if en.Owner != nil {
		return en.Owner.Name + "." + en.Name
	}
	return en.Name
}

// queryLocator returns the Locator of the unit of a query.
func (e *emitter) queryLocator(en *resolve.Entry) rlr.Locator {
	l := e.locatorOf(en)
	l.Unit = queryUnit(en)
	return l
}

// queryVar returns the Go name of the variable that holds the unit of a query.
func queryVar(en *resolve.Entry) string {
	owner := ""
	if en.Owner != nil {
		owner = en.Owner.Name
	}
	return queryName(en.Module, owner, en.Name)
}

// rows writes the Go struct of the rows of a view.
func (e *emitter) rows(view *resolve.Entry) {
	if cols := e.p.Columns(view); view != nil && cols != nil {
		e.record(view, cols)
	}
}

// open returns the source variable of a checked source and adds the table of its entity.
func (s *statement) open(src *check.QuerySource) *sqlSource {
	e := s.e
	if src.Entity != nil {
		alias := fmt.Sprintf("a%d", len(s.tables))
		name, _ := table(src.Entity)
		s.tables = append(s.tables, name)
		s.ids = append(s.ids, alias+".id")
		v := &sqlSource{src: src, id: alias + ".id", table: len(s.tables) - 1}
		declared := resolve.FieldsOf(src.Entity.Decl)
		for _, f := range e.p.Columns(e.t.Lookup(src.Entity.Module, resolve.ViewName(src.Entity))) {
			t := e.t.Type(f.Type)
			if !slices.Contains(declared, f) {
				v.columns = append(v.columns, sqlColumn{f.Name, sqlOperand{val: alias + ".id", json: "json_quote(" + alias + ".id)", typ: t}})
				continue
			}
			path := "'$." + f.Name + "'"
			v.columns = append(v.columns, sqlColumn{f.Name, sqlOperand{val: "(" + alias + ".s ->> " + path + ")", json: "(" + alias + ".s -> " + path + ")", typ: t}})
		}
		return v
	}
	d := src.View.Decl.(*syntax.View)
	inner := s.open(e.p.QuerySourceOf(d.From[0]))
	saved := s.vars
	s.vars = []*sqlSource{inner}
	v := &sqlSource{src: src, id: inner.id, table: inner.table}
	for i, col := range e.p.Columns(src.View) {
		op := s.operand(d.Select.Entries[i].Value)
		op.typ = e.t.Type(col.Type)
		v.columns = append(v.columns, sqlColumn{col.Name, op})
	}
	s.vars = saved
	return v
}

// path returns the operand of a field path of a source variable, of a source variable alone.
func (s *statement) path(x syntax.Expr) (sqlOperand, bool) {
	var names []string
	var root *syntax.Name
	for y := x; root == nil; {
		switch n := y.(type) {
		case *syntax.FieldRead:
			names = append([]string{n.Name}, names...)
			y = n.X
		case *syntax.Name:
			root = n
		default:
			return sqlOperand{}, false
		}
	}
	ref, ok := s.e.p.QueryRootOf(root)
	if !ok {
		return sqlOperand{}, false
	}
	if ref.Source == nil {
		return s.result[ref.Column].sqlOperand, true
	}
	var v *sqlSource
	for _, candidate := range s.vars {
		if candidate.src == ref.Source {
			v = candidate
		}
	}
	typ := s.e.p.TypeOf(x)
	if len(names) == 0 {
		return sqlOperand{val: v.id, json: "json_quote(" + v.id + ")", typ: typ}, true
	}
	var op sqlOperand
	for _, col := range v.columns {
		if col.name == names[0] {
			op = col.sqlOperand
		}
	}
	rest := names[1:]
	if len(rest) > 0 && s.e.entityOf(unwrapped(op.typ)) != nil {
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return sqlOperand{val: op.val, json: op.json, typ: typ}, true
	}
	member := "'$." + strings.Join(rest, ".") + "'"
	return sqlOperand{val: "(" + op.json + " ->> " + member + ")", json: "(" + op.json + " -> " + member + ")", typ: typ}, true
}

// unwrapped returns the element of a nullable type, or the type itself.
func unwrapped(t syntax.Type) syntax.Type {
	if n, ok := t.(*syntax.Nullable); ok {
		return n.Elem
	}
	return t
}

// plainName returns the name of the built-in type under the distinct types of a type, or the empty text.
func (s *statement) plainName(t syntax.Type) string {
	if t == nil {
		return ""
	}
	return builtinName(unwrapped(s.e.p.Plain(t)))
}

// key returns the SQL of a value in the form in which two values of its type compare and group as the type orders them.
func (s *statement) key(op sqlOperand, typ syntax.Type) string {
	if typ == nil {
		return op.val
	}
	switch desc := s.e.keyDescriptor(unwrapped(typ)); desc[0] {
	case rlr.KeyInt, rlr.KeyBool, rlr.KeyText, rlr.KeyTime, rlr.KeyRaw:
		return op.val
	case rlr.KeyFloat:
		return "ritchie_f(" + op.val + ")"
	default:
		return "ritchie_key('?" + desc + "', " + op.json + ")"
	}
}

// extreme returns the SQL of the least or the greatest value of a group in the order of the keys of its type.
func (s *statement) extreme(fold string, arg sqlOperand) string {
	width := map[byte]int{rlr.KeyDate: 16, rlr.KeyDateTime: 24}[s.e.keyDescriptor(unwrapped(arg.typ))[0]]
	if width == 0 {
		return fold + "(" + arg.val + ")"
	}
	desc := "?" + string(rune(rlr.KeyPart)) + s.e.keyDescriptor(unwrapped(arg.typ))
	return fmt.Sprintf("substr(%s(hex(ritchie_key('%s', %s)) || %s), %d)", fold, desc, arg.json, arg.val, width+1)
}

// slot makes a bound value of an operand and returns the operand that reads it.
func (s *statement) slot(x syntax.Expr) sqlOperand {
	s.slots = append(s.slots, x)
	n := len(s.slots)
	return sqlOperand{val: fmt.Sprintf("(?%d ->> '$')", n), json: fmt.Sprintf("?%d", n), typ: s.e.p.TypeOf(x)}
}

func computed(sql string, typ syntax.Type) sqlOperand {
	return sqlOperand{val: sql, json: "json_quote(" + sql + ")", typ: typ}
}

// computedFloat returns the operand of a computed Float, whose absent value is a NaN unless its type is nullable.
func computedFloat(sql string, typ syntax.Type) sqlOperand {
	admits := 0
	if _, ok := typ.(*syntax.Nullable); ok {
		admits = 1
	}
	return sqlOperand{val: sql, json: fmt.Sprintf("ritchie_fjson(%s, %d)", sql, admits), typ: typ}
}

// intName returns the name of the integer type of an operand, under which the runtime knows its range.
func (s *statement) intName(t syntax.Type) string {
	if name := s.plainName(t); name != "Int" {
		return name
	}
	return "Int64"
}

// operand compiles a value of a query to its statement text.
func (s *statement) operand(x syntax.Expr) sqlOperand {
	if op, ok := s.path(x); ok {
		return op
	}
	prim, ok := x.(*syntax.Prim)
	if !ok {
		return s.slot(x)
	}
	typ := s.e.p.TypeOf(x)
	switch {
	case check.Aggregates[prim.Op] && len(prim.Args) == 1:
		return s.aggregate(prim, typ)
	case check.CaseFolds[prim.Op] && len(prim.Args) == 1:
		arg := s.operand(prim.Args[0])
		return computed("ritchie_case('"+prim.Op+"', "+arg.val+")", typ)
	case prim.Op == "bucket" && len(prim.Args) == 2:
		field := s.operand(prim.Args[0])
		step := s.slot(prim.Args[1])
		return computed("ritchie_bucket("+field.val+", "+step.val+", '"+s.plainName(typ)+"')", typ)
	case len(prim.Args) == 2 && len(prim.Op) == 1 && strings.Contains("+-*/%", prim.Op):
		left, right := s.operand(prim.Args[0]), s.operand(prim.Args[1])
		operands := "'" + prim.Op + "', " + left.val + ", " + right.val + ")"
		switch s.e.p.QueryKind(typ) {
		case "decimal":
			return computed("ritchie_dec("+operands, typ)
		case "float":
			return computedFloat("ritchie_flt("+operands, typ)
		}
		return computed("ritchie_int('"+prim.Op+"', '"+s.intName(typ)+"', "+left.val+", "+right.val+")", typ)
	}
	return s.slot(x)
}

// aggregate compiles one aggregate of a select clause.
func (s *statement) aggregate(prim *syntax.Prim, typ syntax.Type) sqlOperand {
	s.aggregated = true
	if d, ok := prim.Args[0].(*syntax.Prim); ok && d.Op == "distinct" && len(d.Args) == 1 {
		arg := s.operand(d.Args[0])
		return computed("count(DISTINCT "+s.key(arg, arg.typ)+")", typ)
	}
	arg := s.operand(prim.Args[0])
	kind := s.e.p.QueryKind(arg.typ)
	switch prim.Op {
	case "count":
		return computed("count("+arg.val+")", typ)
	case "sum":
		switch kind {
		case "int":
			return computed("coalesce(ritchie_isum_"+strings.ToLower(s.intName(arg.typ))+"("+arg.val+"), 0)", typ)
		case "float":
			return computedFloat("coalesce(sum(ritchie_f("+arg.val+")), 0.0)", typ)
		}
		return computed("ritchie_dsum("+arg.val+")", typ)
	case "avg":
		if kind == "float" {
			return computedFloat("avg(ritchie_f("+arg.val+"))", typ)
		}
		return computed("ritchie_davg("+arg.val+")", typ)
	}
	switch kind {
	case "decimal":
		return computed("ritchie_d"+prim.Op+"("+arg.val+")", typ)
	case "float":
		return computedFloat(prim.Op+"(ritchie_f("+arg.val+"))", typ)
	}
	return computed(s.extreme(prim.Op, arg), typ)
}

var sqlOps = map[string]string{"==": "=", "!=": "<>", "<": "<", ">": ">", "<=": "<=", ">=": ">="}

func noneLiteral(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	return ok && lit.Kind == syntax.KwNone
}

// anchor returns the type of the first field path or column in an expression.
func (s *statement) anchor(x syntax.Expr) syntax.Type {
	switch x := x.(type) {
	case *syntax.Name, *syntax.FieldRead:
		for y := syntax.Expr(x); ; {
			switch n := y.(type) {
			case *syntax.FieldRead:
				y = n.X
				continue
			case *syntax.Name:
				if _, ok := s.e.p.QueryRootOf(n); ok {
					return s.e.p.TypeOf(x)
				}
			}
			return nil
		}
	case *syntax.Prim:
		if x.Op == "count" {
			return s.e.p.TypeOf(x)
		}
		for _, a := range x.Args {
			if t := s.anchor(a); t != nil {
				return t
			}
		}
	}
	return nil
}

// compare compiles one comparison, where a comparison with none tests for an absent value.
func (s *statement) compare(op string, left, right syntax.Expr) string {
	if noneLiteral(left) {
		left, right = right, left
	}
	if noneLiteral(right) {
		if op == "==" {
			return "(" + s.operand(left).val + " IS NULL)"
		}
		return "(" + s.operand(left).val + " IS NOT NULL)"
	}
	typ := s.anchor(left)
	if typ == nil {
		typ = s.anchor(right)
	}
	l, r := s.operand(left), s.operand(right)
	lk, rk := s.key(l, typ), s.key(r, typ)
	if op != "!=" || s.e.p.QueryKind(typ) != "float" {
		return "(" + lk + " " + sqlOps[op] + " " + rk + ")"
	}
	differs := "(" + lk + " IS NULL OR " + rk + " IS NULL OR " + lk + " <> " + rk + ")"
	for _, side := range []sqlOperand{l, r} {
		if _, absent := side.typ.(*syntax.Nullable); absent {
			differs = "(" + side.val + " IS NOT NULL AND " + differs + ")"
		}
	}
	return differs
}

// predicate compiles a predicate of a where or having clause.
func (s *statement) predicate(x syntax.Expr) string {
	switch x := x.(type) {
	case *syntax.Logical:
		return "(" + s.predicate(x.Left) + " " + strings.ToUpper(x.Op) + " " + s.predicate(x.Right) + ")"
	case *syntax.Chain:
		return "(" + s.compare(x.Ops[0], x.Operands[0], x.Operands[1]) + " AND " + s.compare(x.Ops[1], x.Operands[1], x.Operands[2]) + ")"
	case *syntax.Prim:
		switch {
		case x.Op == "not" && len(x.Args) == 1:
			return "(NOT coalesce(" + s.predicate(x.Args[0]) + ", 0))"
		case x.Op == "exists" && len(x.Args) == 2:
			return s.exists(x)
		case check.TextTests[x.Op] && len(x.Args) == 2:
			return s.textTest(x)
		case x.Op == "in" && len(x.Args) == 2:
			typ := s.anchor(x.Args[0])
			left := s.operand(x.Args[0])
			list := s.slot(x.Args[1])
			elem := sqlOperand{val: "j.value", json: "(" + list.json + " -> j.fullkey)"}
			return "(" + s.key(left, typ) + " IN (SELECT " + s.key(elem, typ) + " FROM json_each(" + list.json + ") AS j))"
		case sqlOps[x.Op] != "" && len(x.Args) == 2:
			return s.compare(x.Op, x.Args[0], x.Args[1])
		}
	}
	s.e.internal(x, "the predicate "+syntax.Print(x)+" has no SQL, and the kernel check accepts it")
	return "NULL"
}

// exists compiles the test for a row of another source.
func (s *statement) exists(x *syntax.Prim) string {
	ids := len(s.ids)
	v := s.open(s.e.p.QuerySourceOf(x.Args[0]))
	s.ids = s.ids[:ids]
	s.vars = append(s.vars, v)
	inner := s.predicate(x.Args[1])
	s.vars = s.vars[:len(s.vars)-1]
	return fmt.Sprintf("EXISTS (SELECT 1 FROM {%d} AS a%d WHERE %s)", v.table, v.table, inner)
}

// textTest compiles the test of a String value against a part.
func (s *statement) textTest(x *syntax.Prim) string {
	return "ritchie_text('" + x.Op + "', " + s.operand(x.Args[0]).val + ", " + s.operand(x.Args[1]).val + ")"
}

// sources adds to a set the source variables in scope that an expression or a predicate reads.
func (s *statement) sources(x syntax.Expr, set map[*check.QuerySource]bool) {
	syntax.Inspect(x, func(n syntax.Node) bool {
		if name, ok := n.(*syntax.Name); ok {
			if ref, found := s.e.p.QueryRootOf(name); found && ref.Source != nil {
				set[ref.Source] = true
			}
		}
		return true
	})
}

// matched returns the last optional source that a conjunct of a where clause reads.
func (s *statement) matched(x syntax.Expr) *sqlSource {
	if check.Absence(x) {
		return nil
	}
	set := map[*check.QuerySource]bool{}
	s.sources(x, set)
	var last *sqlSource
	for _, v := range s.vars {
		if v.src.Optional && set[v.src] {
			last = v
		}
	}
	return last
}

// compile returns the SQL statement of a query, the tables that it reads, and the operands that it binds.
func (e *emitter) compile(d *syntax.Query) (sql string, tables []string, slots []syntax.Expr) {
	s := &statement{e: e}
	b := d.Clauses
	for _, src := range b.From {
		s.vars = append(s.vars, s.open(e.p.QuerySourceOf(src)))
	}
	where := ""
	matches := map[*sqlSource][]string{}
	if b.Filter != nil {
		var kept []string
		for _, part := range check.Conjuncts(b.Filter) {
			text := s.predicate(part)
			if v := s.matched(part); v != nil {
				matches[v] = append(matches[v], text)
				continue
			}
			kept = append(kept, text)
		}
		if len(kept) > 0 {
			where = " WHERE " + strings.Join(kept, " AND ")
		}
	}
	var groups []string
	for _, g := range b.Group {
		op := s.operand(g)
		groups = append(groups, s.key(op, op.typ))
	}
	target := e.p.Columns(e.p.QueryRows(d))
	entries := make([]sqlOperand, len(target))
	if b.Select != nil {
		for i, entry := range b.Select.Entries {
			at := i
			if entry.Name != "" {
				at = slices.IndexFunc(target, func(f *syntax.Field) bool { return f.Name == entry.Name })
			}
			entries[at] = s.operand(entry.Value)
		}
	} else {
		for i, col := range s.vars[0].columns {
			entries[i] = col.sqlOperand
		}
	}
	for i := range entries {
		entries[i].typ = e.t.Type(target[i].Type)
	}
	distinct := b.Select != nil && b.Select.Distinct
	if distinct {
		for _, op := range entries {
			groups = append(groups, s.key(op, op.typ))
		}
	}
	grouped := len(groups) > 0 || s.aggregated
	var inner, members []string
	for i, op := range entries {
		inner = append(inner, fmt.Sprintf("%s AS c%d", op.json, i))
		members = append(members, fmt.Sprintf("'%s', json(c%d)", target[i].Name, i))
		s.result = append(s.result, sqlColumn{target[i].Name, sqlOperand{val: fmt.Sprintf("(c%d ->> '$')", i), json: fmt.Sprintf("c%d", i), typ: op.typ}})
	}
	var order []string
	for i, k := range b.Sort {
		var op sqlOperand
		root, bare := k.Path.(*syntax.Name)
		if ref, found := e.p.QueryRootOf(root); bare && found && ref.Source == nil {
			op = s.operand(k.Path)
		} else {
			hidden := s.operand(k.Path)
			inner = append(inner, fmt.Sprintf("%s AS k%d", hidden.json, i))
			op = sqlOperand{val: fmt.Sprintf("(k%d ->> '$')", i), json: fmt.Sprintf("k%d", i), typ: hidden.typ}
		}
		sorted := s.key(op, op.typ)
		term := "(" + op.val + " IS NULL), " + sorted
		if k.Order == "desc" {
			term += " DESC"
		}
		order = append(order, term)
	}
	ties := s.ids
	if grouped {
		ties = groups
	}
	for i, tie := range ties {
		inner = append(inner, fmt.Sprintf("%s AS t%d", tie, i))
		order = append(order, fmt.Sprintf("t%d", i))
	}
	var from []string
	joins := ""
	for _, v := range s.vars {
		if v.src.Optional {
			joins += fmt.Sprintf(" LEFT JOIN {%d} AS a%d ON %s", v.table, v.table, strings.Join(matches[v], " AND "))
			continue
		}
		from = append(from, fmt.Sprintf("{%d} AS a%d", v.table, v.table))
	}
	sql = "SELECT json_object(" + strings.Join(members, ", ") + ") FROM (SELECT " + strings.Join(inner, ", ") + " FROM " + strings.Join(from, ", ") + joins + where
	switch {
	case len(groups) > 0:
		sql += " GROUP BY " + strings.Join(groups, ", ")
	case grouped:
		sql += " HAVING count(*) > 0"
	}
	sql += ")"
	if b.Having != nil {
		sql += " WHERE " + s.predicate(b.Having)
	}
	if len(order) > 0 {
		sql += " ORDER BY " + strings.Join(order, ", ")
	}
	if b.Limit != nil {
		limit := s.slot(b.Limit)
		sql += " LIMIT max(" + limit.val + ", 0)"
	}
	return sql, s.tables, s.slots
}

// query writes the unit of a query with its statement and the decoder of its rows.
func (e *emitter) query(d *syntax.Query) {
	rows := e.p.QueryRows(d)
	if rows == nil {
		return
	}
	en := e.t.Of(d)
	sql, tables, slots := e.compile(d)
	f := &fn{e: e, out: &strings.Builder{}, module: d.Where().File.Module}
	f.push()
	for i, p := range d.Params {
		t := e.t.Type(p.Type)
		f.scopes[0][p.Name] = t
		f.line("%s := args[%d].(%s)\n_ = %[1]s", localName(p.Name), i, e.goType(t))
	}
	types := make([]syntax.Type, len(slots))
	for i, x := range slots {
		types[i] = e.p.TypeOf(x)
	}
	var bound []string
	for i, v := range f.values(slots, types) {
		bound = append(bound, e.display(types[i], v))
	}
	decoder := e.decoder(&syntax.Array{Elem: &syntax.Named{Module: rows.Module, Name: rows.Name}})
	fmt.Fprintf(&e.decls, "var %s = view.New(view.Statement{Tables: %#v, SQL: %q,\n", queryVar(en), append([]string{}, tables...), sql)
	fmt.Fprintf(&e.decls, "Bind: func(args []any) []any {\n%sreturn []any{%s}\n},\n", f.out.String(), strings.Join(bound, ", "))
	fmt.Fprintf(&e.decls, "Rows: func(in *rlr.Tokens) ([]any, error) {\nv, err := %s(in)\nif err != nil {\nreturn nil, err\n}\nreturn []any{v}, nil\n},\n})\n\n", decoder)
}

// cursor declares the variable of the cursor of a loop over a query, which holds the iterator of the loop.
func (f *fn) cursor(t *syntax.VarTarget, values []syntax.Expr) {
	name := localName(t.Name)
	if len(values) == 0 {
		f.line("var %s *view.Loop", name)
	} else {
		f.line("%s := %s", name, f.expr(values[0]))
	}
	f.declare(t.Name, f.e.p.LocalType(t), false)
	f.cursors = append(f.cursors, cursor{name: name, scopes: len(f.scopes), loops: len(f.loops)})
}

// queryOperands evaluates the arguments of a call of a query and returns the locator of its unit with them.
func (f *fn) queryOperands(x *syntax.QueryCall) (string, string) {
	d := f.e.p.QueryOf(x)
	xs := argValues(x.Args)
	args := ""
	for i, v := range f.operands(xs) {
		t := f.e.t.Type(d.Params[i].Type)
		args += ", " + f.e.share(t, f.e.convert(f.e.p.TypeOf(xs[i]), t, f.copy(xs[i], v)))
	}
	return locator(f.e.queryLocator(f.e.t.Of(d))), args
}

// queryCall writes a call of a query, which the unit of the query executes, or a step of the cursor of a loop.
func (f *fn) queryCall(x *syntax.QueryCall, keep bool) attempt {
	if x.Step != "" {
		return f.cursorStep(x)
	}
	locator, args := f.queryOperands(x)
	results := f.e.p.Results(x)
	a := attempt{err: f.temp(), callee: unitOperation}
	values := "_"
	if keep && len(results) > 0 {
		values = f.temp()
	}
	f.line("%s, %s := %s.Call(%s, %q, false, []any{%s})", values, a.err, invocation, locator, "run_", strings.TrimPrefix(args, ", "))
	if values != "_" {
		a.results = f.unboxed(values, a.err, results)
	}
	return a
}

// cursorStep writes a step of the cursor of a loop.
func (f *fn) cursorStep(x *syntax.QueryCall) attempt {
	if x.Step == syntax.CursorOpen {
		locator, args := f.queryOperands(x)
		rows := f.e.p.QueryRows(f.e.p.QueryOf(x))
		row := f.e.goType(&syntax.Named{Module: rows.Module, Name: rows.Name})
		return attempt{results: []string{fmt.Sprintf("view.OpenLoop[%s](func(step string, args ...any) ([]any, error) { return %s.Call(%s, step, false, args) }%s)", row, invocation, locator, args)}}
	}
	c := localName(x.Args[0].Value.(*syntax.Name).Name)
	if x.Step == syntax.CursorRow {
		return attempt{results: []string{fmt.Sprintf("view.Row[%s](%s)", f.e.goType(f.e.p.Results(x)[0]), c)}}
	}
	more, err := f.temp(), f.temp()
	f.line("%s, %s := %s.More()\n_ = %[1]s", more, err, c)
	return attempt{results: []string{more}, err: err, callee: unitOperation}
}
