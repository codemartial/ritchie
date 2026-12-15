// This file types views, queries, and query calls: the columns of each view, the
// sources of each query, every operand of its clauses, and the rules that relate
// the clauses to each other.
package check

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// QuerySource is one source variable of a query or of a view with a source, which ranges over the instances of an entity or over the rows of a view.
type QuerySource struct {
	Name     string
	Entity   *resolve.Entry
	View     *resolve.Entry
	Optional bool
}

// QueryRoot is what the first name of a path denotes in a clause, where a nil Source states that the name is the column of the result at the index Column.
type QueryRoot struct {
	Source *QuerySource
	Column int
}

// Columns returns the columns of the rows of a view in order, where the table holds the type of each column under the type node that the column carries.
func (p *Program) Columns(view *resolve.Entry) []*syntax.Field { return p.columns[view] }

// QueryRows returns the view whose rows a query returns, or nil for a query that the check rejected.
func (p *Program) QueryRows(q *syntax.Query) *resolve.Entry { return p.queryRows[q] }

// QuerySourceOf returns the source variable that a source of a from clause, or the name that the test exists declares, introduces.
func (p *Program) QuerySourceOf(n syntax.Node) *QuerySource { return p.querySources[n] }

// QueryRootOf returns what the first name of a path of a clause denotes, and reports whether the name is the root of a path.
func (p *Program) QueryRootOf(x *syntax.Name) (QueryRoot, bool) {
	r, ok := p.queryRoots[x]
	return r, ok
}

// QueryOf returns the declaration of the query that a query call reaches, or nil.
func (p *Program) QueryOf(x *syntax.QueryCall) *syntax.Query {
	if k := p.callees[x]; k != nil && k.query && k.entry != nil {
		q, _ := k.entry.Decl.(*syntax.Query)
		return q
	}
	return nil
}

var Aggregates = map[string]bool{"count": true, "sum": true, "avg": true, "min": true, "max": true}

var TextTests = map[string]bool{"startsWith": true, "endsWith": true, "contains": true}

var CaseFolds = map[string]bool{"toLower": true, "toUpper": true}

// clauses is the state of the typing of the clauses of one query or of one view with a source, which reports its first fault at the declaration and types the having clause against the columns of the result while outer is set.
type clauses struct {
	c          *checker
	decl       syntax.Node
	sc         *scope
	r          *routine
	vars       []*QuerySource
	result     []*syntax.Field
	outer      bool
	selecting  bool
	aggregated bool
	linked     map[string]bool
	failed     bool
}

// fail reports the first fault of the clauses at the declaration.
func (q *clauses) fail(format string, args ...any) syntax.Type {
	if !q.failed {
		q.c.faultAt(q.decl, diagnostics.UnsupportedSyntax, fmt.Sprintf(format, args...))
	}
	q.failed = true
	return nil
}

// newClauses returns the state for the clauses of a declaration of a module with the given parameters.
func (c *checker) newClauses(decl syntax.Node, params []*syntax.Param) *clauses {
	r := &routine{module: decl.Where().File.Module}
	sc := newScope(nil)
	for _, p := range params {
		pt := c.p.Table.Type(p.Type)
		sc.names[p.Name] = &binding{name: p.Name, typ: pt, decl: p, param: true}
		c.p.locals[p] = pt
	}
	return &clauses{c: c, decl: decl, sc: sc, r: r, linked: map[string]bool{}}
}

// views types every view and every query of the source set.
func (c *checker) views() {
	owning := c.owning
	defer func() { c.owning = owning }()
	c.declarations(func(d syntax.Decl) {
		switch d := d.(type) {
		case *syntax.Entity:
			if e := c.p.Table.Of(d); e != nil {
				if v := c.p.Table.Lookup(e.Module, resolve.ViewName(e)); v != nil && v.Implicit() {
					c.viewColumns(v)
				}
			}
		case *syntax.View:
			if e := c.p.Table.Of(d); e != nil {
				c.viewColumns(e)
			}
		}
	})
	c.declarations(func(d syntax.Decl) {
		if d, ok := d.(*syntax.Query); ok {
			c.query(d)
		}
	})
}

// viewColumns returns the columns of a view, or nil for a view that the check rejects, where the select clause of a view with a source is typed at the first demand.
func (c *checker) viewColumns(e *resolve.Entry) []*syntax.Field {
	if cols, done := c.p.columns[e]; done {
		return cols
	}
	t := c.p.Table
	switch d := e.Decl.(type) {
	case *syntax.Entity:
		var cols []*syntax.Field
		if !slices.ContainsFunc(d.Fields, func(f *syntax.Field) bool { return f.Name == "id" }) {
			id := &syntax.Named{Origin: d.Origin, Module: e.Module, Name: d.Name + "#"}
			t.Fix(id, id)
			cols = append(cols, &syntax.Field{Origin: d.Origin, Type: id, Name: "id"})
		}
		c.p.columns[e] = append(cols, d.Fields...)
	case *syntax.View:
		if d.Select == nil {
			c.p.columns[e] = d.Columns
			break
		}
		if c.viewing[e] {
			c.faultAt(d, diagnostics.UnsupportedSyntax, fmt.Sprintf("the projection %s is its own source", diagnostics.Code(d.Name)))
			return nil
		}
		c.viewing[e] = true
		cols := c.sourced(d)
		delete(c.viewing, e)
		c.p.columns[e] = cols
	}
	return c.p.columns[e]
}

// sourced types the select clause of a view with a source and returns its columns, where an entry that is a path takes the last name of the path as the name of its column.
func (c *checker) sourced(d *syntax.View) []*syntax.Field {
	owning := c.owning
	defer func() { c.owning = owning }()
	q := c.newClauses(d, nil)
	c.owning = q.r
	if len(d.From) != 1 {
		q.fail("the projection %s has one source", diagnostics.Code(d.Name))
		return nil
	}
	v := q.open(d.From[0].Type, c.p.Table.Type(d.From[0].Type), d.From[0].Name, d.From[0])
	if v == nil {
		return nil
	}
	q.vars = []*QuerySource{v}
	var cols []*syntax.Field
	for _, entry := range d.Select.Entries {
		t := q.operand(entry.Value, nil)
		name := entry.Name
		if names, _, ok := split(entry.Value); ok && name == "" && len(names) > 0 {
			name = names[len(names)-1]
		}
		switch {
		case name == "":
			q.fail("a select entry of the projection %s that is not a field has a name", diagnostics.Code(d.Name))
		case t != nil && c.reference(t):
			q.fail("the column %s of the projection %s is an entity; select its %s", diagnostics.Code(name), diagnostics.Code(d.Name), diagnostics.Code("id"))
		case slices.ContainsFunc(cols, func(f *syntax.Field) bool { return f.Name == name }):
			q.fail("the projection %s has two columns with the name %s", diagnostics.Code(d.Name), diagnostics.Code(name))
		}
		if t == nil || q.failed {
			q.failed = true
			continue
		}
		c.p.Table.Fix(t, t)
		cols = append(cols, &syntax.Field{Origin: entry.Origin, Type: t, Name: name})
	}
	if q.failed {
		return nil
	}
	return cols
}

// open returns the source variable of a source of a clause from its written type and the canonical form of that type, and records it under the node that declares it, or returns nil for a source that the check rejects.
func (q *clauses) open(written, canonical syntax.Type, name string, decl syntax.Node) *QuerySource {
	c := q.c
	named, ok := canonical.(*syntax.Named)
	if !ok {
		q.failed = true
		return nil
	}
	e := c.p.Table.Lookup(named.Module, named.Name)
	v := &QuerySource{Name: name}
	switch {
	case e == nil:
		q.failed = true
		return nil
	case e.Kind == resolve.EntityKind && !e.Identity:
		v.Entity = e
	case e.Kind == resolve.ViewKind && e.Implicit():
		v.Entity = c.p.Table.Of(e.Decl)
	case e.Kind == resolve.ViewKind:
		d := e.Decl.(*syntax.View)
		if d.Select == nil {
			q.fail("the projection %s declares columns and has no rows of its own; a query builds its rows with a select clause", diagnostics.Code(d.Name))
			return nil
		}
		if c.viewColumns(e) == nil {
			q.failed = true
			return nil
		}
		v.View = e
	default:
		q.fail("the source of a query is an entity or a projection, and %s is neither; a query does not read a stream", diagnostics.Code(syntax.Print(written)))
		return nil
	}
	c.p.querySources[decl] = v
	return v
}

// column returns the type of a column of a source variable by name, which is nullable for an optional source, or nil.
func (q *clauses) column(v *QuerySource, name string) syntax.Type {
	c := q.c
	view := v.View
	if v.Entity != nil {
		view = c.p.Table.Lookup(v.Entity.Module, resolve.ViewName(v.Entity))
	}
	if view == nil {
		return nil
	}
	for _, f := range c.viewColumns(view) {
		if f.Name == name {
			t := c.p.Table.Type(f.Type)
			if v.Optional && t != nil {
				return nullable(t)
			}
			return t
		}
	}
	return nil
}

// reference reports whether a type is an entity type, nullable or not.
func (c *checker) reference(t syntax.Type) bool {
	n, ok := unwrap(t).(*syntax.Named)
	if !ok {
		return false
	}
	e := c.p.Table.Lookup(n.Module, n.Name)
	return e != nil && e.Kind == resolve.EntityKind && !e.Identity
}

// split returns the field names and the first name of a variable with field selectors, and reports whether an expression is one.
func split(x syntax.Expr) (names []string, root *syntax.Name, ok bool) {
	for {
		switch n := x.(type) {
		case *syntax.FieldRead:
			names = append(names, n.Name)
			x = n.X
		case *syntax.Name:
			if n.Module != "" || n.Owner != nil {
				return nil, nil, false
			}
			slices.Reverse(names)
			return names, n, true
		default:
			return nil, nil, false
		}
	}
}

// source returns the source variable in scope with a name, or nil.
func (q *clauses) source(name string) *QuerySource {
	var v *QuerySource
	for _, candidate := range q.vars {
		if candidate.Name == name {
			v = candidate
		}
	}
	return v
}

// path types a field path of a source variable, a source variable alone, which is an entity, or a column of the result, and reports whether an expression is one, where the type is nil for a path that the check rejects.
func (q *clauses) path(x syntax.Expr) (syntax.Type, bool) {
	c := q.c
	names, root, ok := split(x)
	if !ok {
		return nil, false
	}
	if q.outer {
		if len(names) > 0 {
			return nil, false
		}
		for i, col := range q.result {
			if col.Name == root.Name {
				c.p.queryRoots[root] = QueryRoot{Column: i}
				return c.attach(x, c.p.Table.Type(col.Type)), true
			}
		}
		return nil, false
	}
	v := q.source(root.Name)
	if v == nil {
		return nil, false
	}
	c.p.queryRoots[root] = QueryRoot{Source: v}
	if len(names) == 0 {
		if v.Entity == nil {
			return q.fail("the source variable %s ranges over a projection and is not an entity", diagnostics.Code(root.Name)), true
		}
		var t syntax.Type = &syntax.Named{Module: v.Entity.Module, Name: v.Entity.Name}
		if v.Optional {
			t = nullable(t)
		}
		return c.attach(x, t), true
	}
	t := q.column(v, names[0])
	if t == nil {
		return q.fail("the source %s has no field %s", diagnostics.Code(root.Name), diagnostics.Code(names[0])), true
	}
	absent := false
	for i, name := range names[1:] {
		if _, n := t.(*syntax.Nullable); n {
			absent = true
		}
		under, _ := unwrap(t).(*syntax.Named)
		var e *resolve.Entry
		if under != nil {
			e = c.p.Table.Lookup(under.Module, under.Name)
		}
		t = nil
		switch {
		case e == nil:
		case e.Kind == resolve.EntityKind && !e.Identity && name == "id":
			t = &syntax.Named{Module: e.Module, Name: e.Name + "#"}
		case e.Kind == resolve.EntityKind && !e.Identity:
			link := root.Name + "." + strings.Join(names[:i+1], ".")
			return q.fail("reading the field %s of the entity type %s through the entity %s requires a join",
				diagnostics.Code(name), diagnostics.Code(e.Name), diagnostics.Code(link)), true
		case e.Kind == resolve.StructKind:
			for _, f := range resolve.FieldsOf(e.Decl) {
				if f.Name == name {
					t = c.p.Table.Type(f.Type)
				}
			}
		}
		if t == nil {
			return q.fail("the path %s has no member %s", diagnostics.Code(syntax.Print(x)), diagnostics.Code(name)), true
		}
	}
	if absent {
		t = nullable(t)
	}
	return c.attach(x, t), true
}

// anchor returns the type of the first field path or column in an expression, which the other operands of its comparison or arithmetic share, or nil when the expression has none.
func (q *clauses) anchor(x syntax.Expr) syntax.Type {
	if t, ok := q.path(x); ok {
		return t
	}
	prim, ok := x.(*syntax.Prim)
	if !ok {
		return nil
	}
	if prim.Op == "count" {
		return intType
	}
	for _, a := range prim.Args {
		if t := q.anchor(a); t != nil {
			return t
		}
	}
	return nil
}

// sources adds to a set the source variables that an expression or a predicate reads.
func (q *clauses) sources(x syntax.Expr, set map[string]bool) {
	if _, root, ok := split(x); ok {
		if q.source(root.Name) != nil {
			set[root.Name] = true
		}
		return
	}
	switch x := x.(type) {
	case *syntax.Prim:
		for _, a := range x.Args {
			q.sources(a, set)
		}
	case *syntax.Logical:
		q.sources(x.Left, set)
		q.sources(x.Right, set)
	case *syntax.Chain:
		for _, a := range x.Operands {
			q.sources(a, set)
		}
	}
}

// Conjuncts returns the predicates that the word and joins at the top of a predicate.
func Conjuncts(x syntax.Expr) []syntax.Expr {
	if l, ok := x.(*syntax.Logical); ok && l.Op == "and" {
		return append(Conjuncts(l.Left), Conjuncts(l.Right)...)
	}
	return []syntax.Expr{x}
}

func isNoneLiteral(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	return ok && lit.Kind == syntax.KwNone
}

// Absence reports whether a predicate is a comparison with none.
func Absence(x syntax.Expr) bool {
	prim, ok := x.(*syntax.Prim)
	if !ok || prim.Op != "==" && prim.Op != "!=" || len(prim.Args) != 2 {
		return false
	}
	return slices.ContainsFunc(prim.Args, isNoneLiteral)
}

// matched returns the last optional source that a conjunct of a where clause reads, whose match the conjunct then states, or nil for a conjunct that reads none or that compares with none, which tests the row after the match.
func (q *clauses) matched(x syntax.Expr) *QuerySource {
	if Absence(x) {
		return nil
	}
	set := map[string]bool{}
	q.sources(x, set)
	var last *QuerySource
	for _, v := range q.vars {
		if v.Optional && set[v.Name] {
			last = v
		}
	}
	return last
}

// QueryKind returns the numeric class of an operand of a query by the type under its distinct types, or the empty text for a type that is not numeric.
func (p *Program) QueryKind(t syntax.Type) string {
	switch name := builtinName(p.Plain(unwrap(t))); {
	case name == "Decimal":
		return "decimal"
	case strings.HasPrefix(name, "Float"):
		return "float"
	case strings.HasPrefix(name, "Int") || strings.HasPrefix(name, "UInt") || name == "Byte":
		return "int"
	}
	return ""
}

// Plain returns a type with the distinct types at its top replaced by the type under them that is not distinct, keeping its nullability.
func (p *Program) Plain(t syntax.Type) syntax.Type {
	if t == nil {
		return nil
	}
	c := &checker{p: p}
	return c.plain(t)
}

// plainName returns the name of the built-in type under the distinct types and the nullability of a type, or the empty text.
func (q *clauses) plainName(t syntax.Type) string {
	if t == nil {
		return ""
	}
	return builtinName(q.c.plain(unwrap(t)))
}

// agree reports a typed operand whose type does not stand beside the type that its position gives it, where nullability does not count, because an absent value fails every comparison.
func (q *clauses) agree(x syntax.Expr, got, want syntax.Type) {
	if got == nil || want == nil {
		return
	}
	a, b := unwrap(got), unwrap(want)
	if Assignable(a, b) || Assignable(b, a) || q.c.represents(a, b, q.r) {
		return
	}
	q.c.mismatch(x, got, want)
	q.failed = true
}

// slot types an operand that is neither a path nor a computation: a parameter, a constant, a literal, or an enum member, which enters the statement of the query as a bound value.
func (q *clauses) slot(x syntax.Expr, want syntax.Type) syntax.Type {
	c := q.c
	if _, root, ok := split(x); ok && q.outer && q.source(root.Name) != nil {
		return q.fail("the having clause and a sort key after a select clause read the columns that the select clause built, and %s is a source variable", diagnostics.Code(root.Name))
	}
	var t syntax.Type
	if want != nil {
		t = c.assign(x, q.sc, q.r, unwrap(want))
	} else {
		t = c.TypeOf(x, q.sc, q.r, nil)
	}
	if t == nil {
		q.failed = true
		return nil
	}
	if isNone(t) {
		return q.fail("an absent value is compared with %s or %s", diagnostics.Code("=="), diagnostics.Code("!="))
	}
	return t
}

// operand types a value of a clause under the type that its context gives it, where an operand that is neither a path nor a computation over paths is a slot.
func (q *clauses) operand(x syntax.Expr, want syntax.Type) syntax.Type {
	c := q.c
	if t, ok := q.path(x); ok {
		return t
	}
	prim, ok := x.(*syntax.Prim)
	if !ok {
		return q.slot(x, want)
	}
	switch {
	case Aggregates[prim.Op] && len(prim.Args) == 1:
		return c.attach(x, q.aggregate(prim))
	case CaseFolds[prim.Op] && len(prim.Args) == 1:
		arg := q.operand(prim.Args[0], stringType)
		if arg == nil {
			return nil
		}
		if q.plainName(arg) != "String" {
			return q.fail("the argument of %s is a String value", diagnostics.Code(prim.Op))
		}
		return c.attach(x, arg)
	case prim.Op == "bucket" && len(prim.Args) == 2:
		field := q.operand(prim.Args[0], nil)
		if field == nil {
			return nil
		}
		if name := q.plainName(field); name != "Date" && name != "DateTime" && name != "Time" {
			return q.fail("the first argument of %s is a field of a temporal type", diagnostics.Code("bucket"))
		}
		if q.slot(prim.Args[1], named("Duration")) == nil {
			return nil
		}
		return c.attach(x, unwrap(field))
	case len(prim.Args) == 2 && len(prim.Op) == 1 && strings.Contains("+-*/%", prim.Op):
		typ := q.anchor(x)
		if typ == nil {
			typ = want
		}
		var hint syntax.Type
		if typ != nil {
			hint = unwrap(typ)
		}
		left := q.operand(prim.Args[0], hint)
		if hint == nil && left != nil {
			hint = unwrap(left)
		}
		right := q.operand(prim.Args[1], hint)
		if left == nil || right == nil || hint == nil {
			q.failed = true
			return nil
		}
		if (prim.Op == "/" || prim.Op == "%") && zeroLiteral(prim.Args[1]) && !c.kernel {
			return q.fail("the divisor of %s is the constant zero", diagnostics.Code(syntax.Print(x)))
		}
		if c.p.QueryKind(hint) == "" {
			return q.fail("the arithmetic %s has numeric operands", diagnostics.Code(syntax.Print(x)))
		}
		q.agree(prim.Args[0], left, hint)
		q.agree(prim.Args[1], right, hint)
		return c.attach(x, hint)
	}
	return q.slot(x, want)
}

// zeroLiteral reports whether an expression is a numeric literal of the value zero.
func zeroLiteral(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	if !ok || lit.Kind != syntax.IntLit && lit.Kind != syntax.FloatLit {
		return false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(lit.Text, "_", ""), 64)
	return err == nil && v == 0
}

// aggregate types one aggregate of a select clause, where the avg, min, or max of a nullable field is nullable, because a group may hold no present value.
func (q *clauses) aggregate(prim *syntax.Prim) syntax.Type {
	c := q.c
	if !q.selecting || q.outer {
		return q.fail("the aggregate %s stands in a select clause of a query", diagnostics.Code(prim.Op))
	}
	q.aggregated = true
	if d, ok := prim.Args[0].(*syntax.Prim); ok && d.Op == "distinct" && len(d.Args) == 1 {
		if q.operand(d.Args[0], nil) == nil {
			return nil
		}
		return intType
	}
	arg := q.operand(prim.Args[0], nil)
	if arg == nil {
		return nil
	}
	typ := unwrap(arg)
	kind := c.p.QueryKind(typ)
	switch prim.Op {
	case "count":
		return intType
	case "sum":
		if kind == "" {
			return q.fail("the argument of %s is a numeric field", diagnostics.Code("sum"))
		}
		return typ
	case "avg":
		if kind != "float" && kind != "decimal" {
			return q.fail("the argument of %s is a Decimal or Float field; an integer average is %s divided by %s in the consuming code", diagnostics.Code("avg"), diagnostics.Code("sum"), diagnostics.Code("count"))
		}
		return arg
	}
	switch name := q.plainName(typ); {
	case kind != "" || name == "String" || name == "Date" || name == "Time" || name == "DateTime":
	default:
		return q.fail("the argument of %s is a field of a numeric, String, Date, Time, or DateTime type", diagnostics.Code(prim.Op))
	}
	return arg
}

// compare types one comparison, where a comparison with none tests for an absent value, every operand shares the type of the first path among the operands, and an equality between values of two source variables links those variables.
func (q *clauses) compare(op string, left, right syntax.Expr) {
	if isNoneLiteral(left) {
		left, right = right, left
	}
	if isNoneLiteral(right) {
		if op != "==" && op != "!=" {
			q.fail("an absent value is compared with %s or %s", diagnostics.Code("=="), diagnostics.Code("!="))
			return
		}
		q.operand(left, nil)
		return
	}
	typ := q.anchor(left)
	if typ == nil {
		typ = q.anchor(right)
	}
	if typ == nil {
		if !q.failed {
			q.fail("a comparison has a field of a source or a column of the result among its operands")
		}
		return
	}
	if q.plainName(typ) == "Duration" && op != "==" && op != "!=" {
		q.fail("an ordering comparison of a Duration field is not supported")
		return
	}
	hint := unwrap(typ)
	q.agree(left, q.operand(left, hint), hint)
	q.agree(right, q.operand(right, hint), hint)
	if op != "==" || q.outer {
		return
	}
	leftSet, rightSet := map[string]bool{}, map[string]bool{}
	q.sources(left, leftSet)
	q.sources(right, rightSet)
	crossing := false
	for a := range leftSet {
		for b := range rightSet {
			crossing = crossing || a != b
		}
	}
	if !crossing {
		return
	}
	if q.c.p.QueryKind(typ) == "float" {
		q.fail("a Float value does not link two sources, because it has no total equality")
		return
	}
	for name := range leftSet {
		q.linked[name] = true
	}
	for name := range rightSet {
		q.linked[name] = true
	}
}

var comparisons = map[string]bool{"==": true, "!=": true, "<": true, ">": true, "<=": true, ">=": true}

// predicate types a predicate of a where or having clause.
func (q *clauses) predicate(x syntax.Expr) {
	switch x := x.(type) {
	case *syntax.Logical:
		q.predicate(x.Left)
		q.predicate(x.Right)
		return
	case *syntax.Chain:
		if len(x.Operands) == 3 {
			q.compare(x.Ops[0], x.Operands[0], x.Operands[1])
			q.compare(x.Ops[1], x.Operands[1], x.Operands[2])
			return
		}
	case *syntax.Prim:
		switch {
		case x.Op == "not" && len(x.Args) == 1:
			q.predicate(x.Args[0])
			return
		case x.Op == "exists" && len(x.Args) == 2:
			q.exists(x)
			return
		case TextTests[x.Op] && len(x.Args) == 2:
			for _, a := range x.Args {
				if t := q.anchor(a); t != nil && q.plainName(t) != "String" {
					q.fail("the arguments of %s are String values", diagnostics.Code(x.Op))
					return
				}
			}
			q.operand(x.Args[0], stringType)
			q.operand(x.Args[1], stringType)
			return
		case x.Op == "in" && len(x.Args) == 2:
			typ := q.anchor(x.Args[0])
			if typ == nil {
				if !q.failed {
					q.fail("the left operand of %s is a field of a source or a column of the result", diagnostics.Code("in"))
				}
				return
			}
			q.operand(x.Args[0], unwrap(typ))
			q.slot(x.Args[1], &syntax.Array{Elem: unwrap(typ)})
			return
		case comparisons[x.Op] && len(x.Args) == 2:
			q.compare(x.Op, x.Args[0], x.Args[1])
			return
		}
	}
	q.fail("the predicate %s is not supported", diagnostics.Code(syntax.Print(x)))
}

// exists types the test for a row of another source, whose predicate reads the sources of the query and links its own source to one of them with an equality.
func (q *clauses) exists(x *syntax.Prim) {
	c := q.c
	source, ok := x.Args[0].(*syntax.Name)
	switch {
	case !ok || source.Owner == nil:
		q.fail("the test %s has a source and a predicate", diagnostics.Code("exists"))
		return
	case q.outer:
		q.fail("the test %s stands in a where clause", diagnostics.Code("exists"))
		return
	case q.source(source.Name) != nil:
		q.fail("two sources of a query have the variable %s", diagnostics.Code(source.Name))
		return
	}
	canonical := c.resolveType(source.Owner, q.r.module)
	if canonical == nil {
		q.failed = true
		return
	}
	v := q.open(source.Owner, canonical, source.Name, source)
	if v == nil {
		return
	}
	q.vars = append(q.vars, v)
	q.predicate(x.Args[1])
	q.vars = q.vars[:len(q.vars)-1]
	if !q.linked[source.Name] {
		q.fail("the predicate of %s links the source %s to a source of the query with an equality", diagnostics.Code("exists"), diagnostics.Code(source.Name))
	}
}

// rows returns the view whose rows a query returns: the view of its receiver, or the view that its result names.
func (c *checker) rows(d *syntax.Query) *resolve.Entry {
	if d.Receiver != nil {
		if e := c.p.Table.Of(d); e != nil {
			return e.Owner
		}
		return nil
	}
	n, ok := c.p.Table.Type(d.Result).(*syntax.Named)
	if !ok {
		return nil
	}
	e := c.p.Table.Lookup(n.Module, n.Name)
	if e == nil || e.Kind != resolve.ViewKind {
		c.faultAt(d, diagnostics.UnsupportedSyntax, "a query returns the rows of a projection")
		return nil
	}
	return e
}

// query types the clauses of one query against the columns of the view whose rows it returns.
func (c *checker) query(d *syntax.Query) {
	t := c.p.Table
	for _, p := range d.Params {
		if t.Type(p.Type) == nil {
			return
		}
	}
	rows := c.rows(d)
	if rows == nil {
		return
	}
	q := c.newClauses(d, d.Params)
	c.owning = q.r
	b := d.Clauses
	for _, s := range b.From {
		if q.source(s.Name) != nil {
			q.fail("two sources of a query have the variable %s", diagnostics.Code(s.Name))
			return
		}
		v := q.open(s.Type, t.Type(s.Type), s.Name, s)
		if v == nil {
			return
		}
		if s.Optional {
			if len(q.vars) == 0 {
				q.fail("the first source of a query is not optional, and %s is the first", diagnostics.Code(s.Name))
				return
			}
			v.Optional = true
		}
		q.vars = append(q.vars, v)
	}
	matches := map[string]int{}
	if b.Filter != nil {
		for _, part := range Conjuncts(b.Filter) {
			q.predicate(part)
			if v := q.matched(part); v != nil {
				matches[v.Name]++
			}
		}
	}
	for _, v := range q.vars {
		if v.Optional && matches[v.Name] == 0 && !q.failed {
			q.fail("the where clause states the match of the optional source %s in a predicate that %s joins at its top", diagnostics.Code(v.Name), diagnostics.Code("and"))
			return
		}
	}
	for _, v := range q.vars {
		if len(q.vars) > 1 && !q.linked[v.Name] && !q.failed {
			q.fail("the where clause links every source to another with an equality, and it does not link %s", diagnostics.Code(v.Name))
			return
		}
	}
	groupText := map[string]bool{}
	for _, g := range b.Group {
		_, isPath := q.path(g)
		prim, _ := g.(*syntax.Prim)
		if !isPath && (prim == nil || prim.Op != "bucket") {
			q.fail("the group key %s is a field of a source, a source variable over an entity, or a time bucket", diagnostics.Code(syntax.Print(g)))
			return
		}
		if c.p.QueryKind(q.operand(g, nil)) == "float" {
			q.fail("a Float value is not a group key, because it has no total equality")
			return
		}
		groupText[syntax.Print(g)] = true
	}
	target := c.viewColumns(rows)
	if target == nil || q.failed {
		return
	}
	if !c.selected(q, d, rows, target, groupText) {
		return
	}
	distinct := b.Select != nil && b.Select.Distinct
	if distinct {
		if len(b.Group) > 0 || q.aggregated {
			q.fail("a select distinct clause stands in a query without a group by clause and without an aggregate, because a grouped query has one row per group")
			return
		}
		for _, col := range target {
			if c.p.QueryKind(t.Type(col.Type)) == "float" {
				q.fail("the column %s of a select distinct clause is a Float value, which has no total equality", diagnostics.Code(col.Name))
				return
			}
		}
	}
	q.result = target
	for _, k := range b.Sort {
		names, root, isPath := split(k.Path)
		if isPath && len(names) == 0 && b.Select != nil && slices.ContainsFunc(target, func(f *syntax.Field) bool { return f.Name == root.Name }) {
			q.outer = true
			q.operand(k.Path, nil)
			q.outer = false
			continue
		}
		if distinct {
			q.fail("a sort key of a query with a select distinct clause is a column of its rows")
			return
		}
		if key := q.operand(k.Path, nil); key != nil && c.reference(key) {
			q.fail("an entity is not a sort key")
			return
		}
	}
	if b.Having != nil {
		if b.Select == nil {
			q.fail("a having clause follows a select clause")
			return
		}
		q.outer = true
		q.predicate(b.Having)
		q.outer = false
	}
	if b.Limit != nil {
		q.slot(b.Limit, intType)
	}
	if !q.failed {
		c.p.queryRows[d] = rows
	}
}

// selected types the select clause of a query against the columns of its rows, or checks that a query without one returns the rows of its one source, and reports whether the query stands.
func (c *checker) selected(q *clauses, d *syntax.Query, rows *resolve.Entry, target []*syntax.Field, groupText map[string]bool) bool {
	t := c.p.Table
	b := d.Clauses
	if b.Select == nil {
		if len(q.vars) != 1 || len(b.Group) > 0 {
			q.fail("a query that joins or groups builds its rows with a select clause")
			return false
		}
		own := q.vars[0].View
		if e := q.vars[0].Entity; e != nil {
			own = t.Lookup(e.Module, resolve.ViewName(e))
		}
		if own != rows {
			q.fail("a query without a select clause returns the rows of its source, %s", diagnostics.Code(own.Name))
			return false
		}
		return true
	}
	if len(b.Select.Entries) != len(target) {
		q.fail("the select clause has one entry for each column of the projection %s", diagnostics.Code(rows.Name))
		return false
	}
	filled := make([]bool, len(target))
	q.selecting = true
	defer func() { q.selecting = false }()
	for i, entry := range b.Select.Entries {
		at := i
		if entry.Name != "" {
			at = slices.IndexFunc(target, func(f *syntax.Field) bool { return f.Name == entry.Name })
		}
		if at < 0 || filled[at] {
			q.fail("the select entry %s is one column of the projection %s, and each column has one entry", diagnostics.Code(entry.Name), diagnostics.Code(rows.Name))
			return false
		}
		filled[at] = true
		want := t.Type(target[at].Type)
		if want == nil {
			return false
		}
		before := q.aggregated
		q.aggregated = false
		got := q.operand(entry.Value, want)
		folded := q.aggregated
		q.aggregated = before || folded
		if got == nil || q.failed {
			q.failed = true
			return false
		}
		set := map[string]bool{}
		q.sources(entry.Value, set)
		text := syntax.Print(entry.Value)
		keyed := groupText[text] || groupText[strings.TrimSuffix(text, ".id")]
		for name := range set {
			keyed = keyed || groupText[name]
		}
		unmatched := slices.ContainsFunc(q.vars, func(v *QuerySource) bool { return v.Optional && set[v.Name] })
		_, absent := got.(*syntax.Nullable)
		_, admits := want.(*syntax.Nullable)
		prim, _ := entry.Value.(*syntax.Prim)
		aggregate := prim != nil && Aggregates[prim.Op] && len(prim.Args) == 1
		switch {
		case c.reference(got):
			q.fail("the select entry %s is an entity; select its %s", diagnostics.Code(text), diagnostics.Code("id"))
		case unmatched && !folded && !admits:
			q.fail("the select entry %s is absent for a row without a match of its optional source, and the column %s is not nullable; declare the column as %s", diagnostics.Code(text), diagnostics.Code(target[at].Name), diagnostics.Code(show(want)+"?"))
		case absent && !admits && aggregate:
			q.fail("the select entry %s is absent for a group without a present value, and the column %s is not nullable; declare the column as %s", diagnostics.Code(text), diagnostics.Code(target[at].Name), diagnostics.Code(show(want)+"?"))
		case len(b.Group) > 0 && !folded && !keyed && len(set) > 0:
			q.fail("the select entry %s of a grouped query is a group key or an aggregate", diagnostics.Code(text))
		case !Assignable(got, want) && !c.represents(got, want, q.r):
			c.mismatch(entry.Value, got, want)
			q.failed = true
		}
		if q.failed {
			return false
		}
	}
	return true
}

// queryCall types a call of a query or one of its cursor steps, where a call yields the rows as an array and the step that opens a cursor yields its handle.
func (c *checker) queryCall(x *syntax.QueryCall, sc *scope, r *routine) ([]syntax.Type, bool) {
	t := c.p.Table
	var e *resolve.Entry
	if x.View != nil {
		view := c.resolveType(x.View, r.module)
		if view == nil {
			return nil, false
		}
		e = t.Method(view, x.Name)
		if e == nil || e.Kind != resolve.QueryKind {
			c.faultName(x, x.View.Where().End, x.Name, diagnostics.MemberUnknown, fmt.Sprintf("%s has no query %s", diagnostics.Code(show(view)), diagnostics.Code(x.Name)))
			return nil, false
		}
		if !c.visibleMethod(x, x.View.Where().End, e, r) {
			return nil, false
		}
	} else {
		e = t.Scope(r.module, x.Name)
		if e == nil || e.Kind != resolve.QueryKind {
			c.faultName(x, x.Start, x.Name, diagnostics.NameUnknownName, "unknown name "+x.Name)
			return nil, false
		}
	}
	d := e.Decl.(*syntax.Query)
	c.edge(r, x, &callee{kind: syntax.QueryCallee, entry: e, remote: true, query: true})
	rows := c.rows(d)
	if rows == nil {
		return nil, false
	}
	batch := &syntax.Array{Elem: &syntax.Named{Module: rows.Module, Name: rows.Name}}
	var results []syntax.Type
	ok := true
	switch x.Step {
	case "":
		ok = c.matchParams(x, x.Args, d.Params, sc, r, false)
		results = []syntax.Type{batch}
	case syntax.CursorOpen:
		ok = c.matchParams(x, x.Args, d.Params, sc, r, false)
		results = []syntax.Type{intType}
	default:
		if len(x.Args) != 1 || x.Args[0].Name != "" {
			c.faultAt(x, diagnostics.CallMissingArgument, "a cursor step takes the handle of its cursor")
			return nil, false
		}
		ok = c.assign(x.Args[0].Value, sc, r, intType) != nil
		if x.Step == syntax.CursorNext {
			results = []syntax.Type{batch}
		}
	}
	c.p.results[x] = results
	return results, ok
}
