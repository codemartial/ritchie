// This file infers raise sets as a fixpoint over the call graph and performs the kernel
// checks that read them: raise sets against declared sets, dead arms, and fallible
// operands of assignment targets.
package check

import (
	"cmp"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/rlr"
)

// RaiseSet is the set of nominal error types an operation can propagate.
type RaiseSet struct {
	Types   map[string]bool
	Opaque  bool
	origins []syntax.Node
}

// Names returns the error types of the set in order.
func (s RaiseSet) Names() []string { return slices.Sorted(maps.Keys(s.Types)) }

// Empty reports whether no failure is known or possible.
func (s RaiseSet) Empty() bool { return len(s.Types) == 0 && !s.Opaque }

// within reports whether o holds every error type of s.
func (s RaiseSet) within(o RaiseSet) bool {
	if len(s.Types) > len(o.Types) {
		return false
	}
	for n := range s.Types {
		if !o.Types[n] {
			return false
		}
	}
	return true
}

func (s RaiseSet) union(o RaiseSet) RaiseSet {
	out := RaiseSet{Types: s.Types, Opaque: s.Opaque || o.Opaque, origins: merged(s.origins, o.origins)}
	switch {
	case o.within(s):
	case s.within(o):
		out.Types = o.Types
	default:
		out.Types = maps.Clone(s.Types)
		maps.Copy(out.Types, o.Types)
	}
	return out
}

func (s RaiseSet) without(names map[string]bool) RaiseSet {
	out := RaiseSet{Types: map[string]bool{}, Opaque: s.Opaque, origins: s.origins}
	for n := range s.Types {
		if !names[n] {
			out.Types[n] = true
		}
	}
	return out
}

func (s RaiseSet) equal(o RaiseSet) bool {
	return s.Opaque == o.Opaque && len(s.Types) == len(o.Types) && s.within(o)
}

func setOf(names ...string) RaiseSet {
	if len(names) == 0 {
		return RaiseSet{}
	}
	out := RaiseSet{Types: map[string]bool{}}
	for _, n := range names {
		out.Types[n] = true
	}
	return out
}

// unknown is the set of an operation that can raise an error of an unknown type.
func unknown(n syntax.Node) RaiseSet { return RaiseSet{Opaque: true, origins: []syntax.Node{n}} }

// merged returns the operations of two lists, each once, and copies neither list where one holds the other.
func merged(a, b []syntax.Node) []syntax.Node {
	if len(a) < len(b) {
		a, b = b, a
	}
	out := a
	for _, n := range b {
		if !slices.Contains(a, n) {
			out = append(slices.Clip(out), n)
		}
	}
	return out
}

// meets reports whether a selection of failures can select a failure of another set.
func (s RaiseSet) meets(o RaiseSet) bool {
	if o.Opaque && !s.Empty() {
		return true
	}
	for n := range o.Types {
		if s.selectable(n) {
			return true
		}
	}
	return false
}

// selectable reports whether a failure of the set can have an error type.
func (s RaiseSet) selectable(name string) bool { return s.Types[name] || s.Opaque }

// errorName is the canonical name of an error type: its declaring module and name.
func errorName(t syntax.Type) string {
	n, ok := t.(*syntax.Named)
	if !ok {
		return ""
	}
	if n.Module == "" {
		return n.Name
	}
	return n.Module + "::" + n.Name
}

var runtimeTier = func() RaiseSet {
	set := RaiseSet{Types: map[string]bool{}}
	for _, r := range builtin.Rows {
		if r.Form == builtin.ErrorRow && r.Tier == builtin.Runtime {
			set.Types[r.Name] = true
		}
	}
	return set
}()

// domainErrors returns the canonical names of the error types that a program declares.
func domainErrors(t *resolve.Table) map[string]bool {
	out := map[string]bool{}
	for _, k := range t.Errors() {
		out[errorName(&syntax.Named{Module: k.Module, Name: k.Name})] = true
	}
	return out
}

// outcome is the raise summary of a statement: offered errors, escaping failures, and escaping returned errors.
type outcome struct {
	avail RaiseSet
	fails RaiseSet
	rets  RaiseSet
	live  bool
}

func plain(set RaiseSet, live bool) outcome {
	return outcome{avail: set, fails: set, rets: setOf(), live: live}
}

// escapes returns the errors that leave the routine when no enclosing handler selects them.
func (o outcome) escapes() RaiseSet { return o.fails.union(o.rets) }

func (o outcome) then(p outcome) outcome {
	return outcome{avail: o.avail.union(p.avail), fails: o.fails.union(p.fails), rets: o.rets.union(p.rets), live: p.live}
}

// join is the summary of two paths of which one runs: the union of their sets, live when either path is live.
func (o outcome) join(p outcome) outcome {
	return outcome{avail: o.avail.union(p.avail), fails: o.fails.union(p.fails), rets: o.rets.union(p.rets), live: o.live || p.live}
}

// raiser walks one routine for its raise sets.
type raiser struct {
	c      *checker
	r      Node
	report bool
	reads  map[*syntax.Func]bool
	outer  []selection
}

// selection is what the arms of an enclosing handler select.
type selection struct {
	types map[string]bool
	any   bool
}

// selectionOf returns what the arms of a handler select.
func (rs *raiser) selectionOf(arms []*syntax.Arm) selection {
	out := selection{types: map[string]bool{}}
	for _, arm := range arms {
		switch arm.Kind {
		case syntax.TypedArm:
			if t := rs.armType(arm); t != nil && isError(t) {
				out.types[errorName(t)] = true
			}
		case syntax.AnyArm:
			out.any = true
		}
	}
	return out
}

// armType returns the type that a typed arm selects, or nil when it does not resolve.
func (rs *raiser) armType(arm *syntax.Arm) syntax.Type {
	if t := rs.c.p.locals[arm]; t != nil {
		return t
	}
	return rs.c.p.Table.Type(arm.Type)
}

// unrecovered reports whether an enclosing handler does not select some failure of a set.
func (rs *raiser) unrecovered(set RaiseSet) bool {
	for _, h := range rs.outer {
		if h.any {
			return false
		}
		set = set.without(h.types)
	}
	return !set.Empty()
}

// inferRaises computes the raise set of every routine and closure as a fixpoint over the call graph.
func (c *checker) inferRaises() {
	stale := map[Node]bool{}
	for _, n := range c.nodes {
		c.p.raises[n] = setOf()
		stale[n] = true
	}
	readers := map[*syntax.Func]map[Node]bool{}
	for len(stale) > 0 {
		for _, n := range c.nodes {
			if !stale[n] {
				continue
			}
			delete(stale, n)
			rs := &raiser{c: c, r: n, reads: map[*syntax.Func]bool{}}
			set := rs.node(n)
			for fn := range rs.reads {
				if readers[fn] == nil {
					readers[fn] = map[Node]bool{}
				}
				readers[fn][n] = true
			}
			if set.equal(c.p.raises[n]) {
				continue
			}
			c.p.raises[n] = set
			if n.Func != nil {
				for reader := range readers[n.Func] {
					stale[reader] = true
				}
			}
		}
	}
}

// reportRaises walks every routine once more at the fixpoint and reports the faults of its raise sets.
func (c *checker) reportRaises() {
	for _, n := range c.nodes {
		rs := &raiser{c: c, r: n, report: true}
		set := rs.node(n)
		if n.Func != nil {
			c.declared(n.Func, set)
		}
	}
	var keys []origin
	for k := range c.seen {
		if !c.live[k] {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b origin) int {
		return cmp.Or(cmp.Compare(a.index, b.index), cmp.Compare(a.start, b.start))
	})
	for _, k := range keys {
		arm := c.deadAt[k]
		reason := diagnostics.HandleDeadArm
		if !c.handlerArm[arm] {
			reason = diagnostics.MatchDeadArm
		}
		o := arm.Origin
		end := o.End
		if i := strings.Index(o.File.Text[o.Start:o.End], "=>"); i >= 0 {
			end = o.Start + i
			for end > o.Start && o.File.Text[end-1] == ' ' {
				end--
			}
		}
		message := "no failure of the protected operations can select this arm"
		if c.headerArm[k] {
			message += ". Put the loop in a block and the arm in a handler on that block, because a handler on the loop does not protect the header, which can raise the error"
		}
		c.report(o, o.Start, end, reason, message)
	}
}

// declared checks the declared error set of a routine, where one is written, against its escaping set.
func (c *checker) declared(fn *syntax.Func, set RaiseSet) {
	if len(fn.Raises) == 0 {
		return
	}
	e := c.p.Table.Of(fn)
	if e == nil {
		return
	}
	name := diagnostics.Code(routineName(e))
	listed := map[string]bool{}
	for _, t := range fn.Raises {
		r := c.p.Table.Type(t)
		if r == nil {
			continue
		}
		n := errorName(r)
		if !c.domain[n] {
			c.report(t.Where(), t.Where().Start, t.Where().End, diagnostics.ContractInvalidError, fmt.Sprintf("%s is a catalog error, which a declared error set cannot list", n))
			continue
		}
		listed[n] = true
		if !set.Types[n] {
			c.report(t.Where(), t.Where().Start, t.Where().End, diagnostics.ContractUnraised, fmt.Sprintf("%s lists %s, which cannot escape it", name, n))
		}
	}
	var missing []string
	for _, n := range set.Names() {
		if c.domain[n] && !listed[n] {
			missing = append(missing, n)
		}
	}
	from := fn.Start
	if fn.Receiver != nil {
		from = fn.Receiver.Where().End
	}
	switch {
	case len(missing) > 0:
		c.reportName(fn, from, fn.Name, diagnostics.ContractUndeclared, fmt.Sprintf("%s can raise %s, which its declared error set does not list", name, strings.Join(missing, ", ")))
	case set.Opaque:
		cause := "due to missing error handling or conversion in some of its statements"
		if len(set.origins) > 0 {
			cause = "via " + sources(fn, set.origins) + " due to missing error handling or conversion"
		}
		c.reportName(fn, from, fn.Name, diagnostics.ContractUndeclared, fmt.Sprintf("%s raises errors beyond its declared error set %s", name, cause))
	}
}

// sources lists the operations of a routine that bring an error of an unknown type into its escaping set.
func sources(fn *syntax.Func, origins []syntax.Node) string {
	list := slices.Clone(origins)
	slices.SortFunc(list, func(a, b syntax.Node) int {
		return cmp.Or(cmp.Compare(a.Where().Start, b.Where().Start), cmp.Compare(a.Where().End, b.Where().End))
	})
	list = slices.CompactFunc(list, func(a, b syntax.Node) bool { return keyOf(a.Where()) == keyOf(b.Where()) })
	o := fn.Where()
	body := o.File.Text[o.Start:o.End]
	out := make([]string, len(list))
	count := map[string]int{}
	for i, n := range list {
		t, whole := brief(n)
		out[i] = diagnostics.Code(t)
		if !whole || strings.Count(body, t) > 1 {
			out[i] += fmt.Sprintf(" at line %d", n.Where().File.Pos(n.Where().Start).Line)
		}
		count[out[i]]++
	}
	for i, n := range list {
		if count[out[i]] > 1 {
			t, _ := brief(n)
			out[i] = diagnostics.Code(t) + " at " + where(n)
		}
	}
	return strings.Join(out, ", ")
}

// brief returns the source text of an operation, and whether it is the whole text.
func brief(n syntax.Node) (string, bool) {
	const limit = 40
	o := n.Where()
	t := o.File.Text[o.Start:o.End]
	line, _, _ := strings.Cut(t, "\n")
	if line == t && len(t) <= limit {
		return t, true
	}
	if i := strings.IndexByte(line, '('); i >= 0 && i <= limit {
		return line[:i] + "(...)", false
	}
	i := min(len(line), limit)
	for i > 0 && i < len(line) && !utf8.RuneStart(line[i]) {
		i--
	}
	return strings.TrimSpace(line[:i]) + "...", false
}

// routineName is the name of a routine as the source writes it.
func routineName(e *resolve.Entry) string {
	owner := ""
	if e.Owner != nil {
		owner = e.Owner.Name
	}
	return rlr.RoutineName(e.Module, owner, e.Name)
}

// node computes the escaping set of a routine or closure.
func (rs *raiser) node(n Node) RaiseSet {
	switch {
	case n.Func != nil && n.Func.Body != nil:
		return rs.stmts(n.Func.Body.Stmts, true).escapes()
	case n.Closure != nil && n.Closure.Body != nil:
		return rs.stmts(n.Closure.Body.Stmts, true).escapes()
	case n.Closure != nil && n.Closure.Expr != nil:
		return rs.expr(n.Closure.Expr)
	}
	return setOf()
}

// stmts walks a statement list, where a transfer ends the path and later statements contribute nothing.
func (rs *raiser) stmts(list []syntax.Stmt, live bool) outcome {
	out := plain(setOf(), live)
	for _, s := range list {
		if !out.live {
			break
		}
		out = out.then(rs.stmt(s))
	}
	return out
}

// stmt returns the raise summary of one statement and records the set that escapes it.
func (rs *raiser) stmt(s syntax.Stmt) outcome {
	o := rs.summary(s)
	rs.c.p.escapes[s] = o.escapes()
	return o
}

// summary computes the raise summary of one statement.
func (rs *raiser) summary(s syntax.Stmt) outcome {
	c := rs.c
	switch s := s.(type) {
	case *syntax.Bad, *syntax.Join:
		return plain(setOf(), true)
	case *syntax.Block:
		return rs.stmts(s.Stmts, true)
	case *syntax.VarDecl:
		return plain(rs.exprs(s.Values), true)
	case *syntax.ConstDecl:
		return plain(setOf(), true)
	case *syntax.Store:
		set := rs.exprs(s.Values)
		for _, t := range s.Targets {
			set = set.union(rs.target(t, false))
		}
		return plain(set, true)
	case *syntax.CompoundStore:
		set := rs.expr(s.Value).union(rs.target(s.Target, true))
		if k := c.p.callees[s.Target]; k != nil && k.op != nil && c.p.constant[s.Value] == nil && c.p.collections[s.Value] == nil {
			set = set.union(setOf(k.op.Row.Faults...))
		}
		return plain(set, true)
	case *syntax.ExprStmt:
		return plain(rs.expr(s.X), true)
	case *syntax.For:
		body := rs.loopBody(s.Body, setOf())
		body.live = hasBreak(s.Body)
		return body
	case *syntax.CondFor:
		cond := rs.expr(s.Cond)
		known, value := rs.constBool(s.Cond)
		body := rs.stmts(s.Body.Stmts, true)
		out := plain(cond, true).then(body)
		out.live = !known || !value || hasBreak(s.Body)
		if known && !value {
			out = plain(cond, true)
		}
		return out
	case *syntax.IterFor:
		source := rs.expr(s.Source)
		out := plain(source, true).then(rs.loopBody(s.Body, source))
		out.live = true
		return out
	case *syntax.Break, *syntax.Continue:
		return plain(setOf(), false)
	case *syntax.Return:
		set := rs.exprs(s.Values)
		out := plain(set, false)
		if len(s.Values) == 1 {
			if t := c.p.types[s.Values[0]]; t != nil && isError(t) {
				raised := rs.errorValue(s)
				out.avail = out.avail.union(raised)
				out.rets = raised
			}
		}
		return out
	case *syntax.Resume:
		return plain(rs.exprs(s.Values), false)
	case *syntax.If:
		cond := rs.expr(s.Cond)
		known, value := rs.constBool(s.Cond)
		then := rs.stmts(s.Then.Stmts, true)
		other := plain(setOf(), true)
		if s.Else != nil {
			other = rs.stmt(s.Else)
		}
		switch {
		case known && value:
			return plain(cond, true).then(then)
		case known:
			return plain(cond, true).then(other)
		}
		return plain(cond, true).then(then.join(other))
	case *syntax.Match:
		return rs.match(s)
	case *syntax.Handled:
		return rs.handled(s, setOf())
	}
	panic(fmt.Sprintf("check: unexpected statement %T", s))
}

// loopBody walks the body of a loop with the header failures of a handler that phase A moved from the loop.
func (rs *raiser) loopBody(b *syntax.Block, source RaiseSet) outcome {
	out := plain(setOf(), true)
	for _, s := range b.Stmts {
		if !out.live {
			break
		}
		h, ok := s.(*syntax.Handled)
		if !ok || h.Loop == nil {
			out = out.then(rs.stmt(s))
			continue
		}
		o := rs.handled(h, source.union(out.avail))
		rs.c.p.escapes[s] = o.escapes()
		out = out.then(o)
	}
	return out
}

// hasBreak reports whether a loop body contains a break of the loop itself.
func hasBreak(b *syntax.Block) bool {
	found := false
	var visit func(n syntax.Node) bool
	visit = func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Break:
			found = true
		case *syntax.For, *syntax.CondFor, *syntax.IterFor, *syntax.Closure:
			return false
		case *syntax.Handled:
			for _, arm := range n.Arms {
				if arm.Body != nil {
					if _, ok := arm.Body.(*syntax.Break); ok {
						found = true
					}
					syntax.Inspect(arm.Body, visit)
				}
			}
		}
		return !found
	}
	syntax.Inspect(b, visit)
	return found
}

// constBool reads the compile-time value of a condition that the typer evaluated.
func (rs *raiser) constBool(x syntax.Expr) (bool, bool) {
	lit, ok := rs.c.p.constant[x].(*syntax.Lit)
	if !ok {
		return false, false
	}
	return lit.Kind == syntax.KwTrue || lit.Kind == syntax.KwFalse, lit.Kind == syntax.KwTrue
}

// target returns the failures of an assignment target.
func (rs *raiser) target(x syntax.Expr, compound bool) RaiseSet {
	set := rs.path(x)
	if ix, ok := x.(*syntax.IndexRead); ok {
		own := rs.selector(ix, "[]=")
		if compound {
			own = own.union(rs.selector(ix, "[]"))
		}
		rs.c.p.sites[ix] = own
		set = set.union(own)
	}
	return set
}

// path returns the failures of the selectors of a target path that lead to its last selector.
func (rs *raiser) path(x syntax.Expr) RaiseSet {
	switch x := x.(type) {
	case *syntax.FieldRead:
		return rs.path(x.X).union(rs.read(x.X))
	case *syntax.IndexRead:
		return rs.path(x.X).union(rs.read(x.X)).union(rs.expr(x.Index))
	}
	return setOf()
}

// read returns the failures of reading an index selector inside a target path and records them as its site.
func (rs *raiser) read(x syntax.Expr) RaiseSet {
	ix, ok := x.(*syntax.IndexRead)
	if !ok {
		return setOf()
	}
	set := rs.selector(ix, "[]")
	rs.c.p.sites[ix] = set
	return set
}

// selector returns the fault set of the row of an index operator that reads or stores through a selector.
func (rs *raiser) selector(x *syntax.IndexRead, op string) RaiseSet {
	types := []syntax.Type{rs.c.p.types[x.X], rs.c.p.types[x.Index]}
	if op == "[]=" {
		types = append(types, rs.c.p.types[x])
	}
	row, _, _ := rs.c.selectRow(builtin.Operator, op, types)
	if row == nil {
		return setOf()
	}
	return setOf(row.Faults...)
}

// errorValue returns the possible nominal types of the error value that a return raises.
func (rs *raiser) errorValue(s *syntax.Return) RaiseSet {
	t := rs.c.p.types[s.Values[0]]
	if builtinName(t) == "Error!" {
		return unknown(s)
	}
	return setOf(errorName(t))
}

// exprs returns the union of the failures of a list of expressions.
func (rs *raiser) exprs(list []syntax.Expr) RaiseSet {
	set := setOf()
	for _, x := range list {
		set = set.union(rs.expr(x))
	}
	return set
}

// expr returns the failures an expression can propagate: those of its operands and its own operation.
func (rs *raiser) expr(x syntax.Expr) RaiseSet {
	c := rs.c
	if x == nil || c.p.constant[x] != nil || c.p.collections[x] != nil {
		return setOf()
	}
	switch x := x.(type) {
	case *syntax.Lit, *syntax.Name, *syntax.Self, *syntax.Closure, *syntax.Endpoint, *syntax.Bad:
		return setOf()
	case *syntax.Prim:
		return rs.exprs(x.Args).union(rs.own(x))
	case *syntax.Format:
		var slots []syntax.Expr
		for _, p := range x.Parts {
			if p.Slot != nil {
				slots = append(slots, p.Slot)
			}
		}
		return rs.exprs(slots).union(rs.own(x))
	case *syntax.Call:
		return rs.args(x.Args).union(rs.expr(x.Callee)).union(rs.own(x))
	case *syntax.MethodCall:
		return rs.expr(x.Receiver).union(rs.args(x.Args)).union(rs.own(x))
	case *syntax.ServiceCall:
		return rs.args(x.Args).union(rs.own(x))
	case *syntax.DotMember:
		return rs.args(x.Args).union(rs.own(x))
	case *syntax.Construct:
		return rs.args(x.Args)
	case *syntax.Create:
		return rs.args(x.Args).union(rs.own(x))
	case *syntax.Lookup:
		return rs.expr(x.Value).union(rs.own(x))
	case *syntax.Publish:
		if x.Delay != nil {
			return rs.expr(x.Value).union(rs.expr(x.Delay)).union(rs.own(x))
		}
		return rs.expr(x.Value).union(rs.own(x))
	case *syntax.ArrayLit:
		return rs.exprs(x.Elems)
	case *syntax.DictLit:
		set := setOf()
		for _, e := range x.Entries {
			set = set.union(rs.expr(e.Key)).union(rs.expr(e.Value))
		}
		return set
	case *syntax.FieldRead:
		return rs.expr(x.X)
	case *syntax.IndexRead:
		return rs.expr(x.X).union(rs.expr(x.Index)).union(rs.own(x))
	case *syntax.Slice:
		return rs.expr(x.X).union(rs.expr(x.Lo)).union(rs.expr(x.Hi)).union(rs.own(x))
	case *syntax.Ternary:
		return rs.expr(x.Cond).union(rs.expr(x.Then)).union(rs.expr(x.Else))
	case *syntax.Coalesce:
		return rs.expr(x.Left).union(rs.expr(x.Right))
	case *syntax.Logical:
		return rs.expr(x.Left).union(rs.expr(x.Right))
	case *syntax.Chain:
		return rs.exprs(x.Operands)
	case *syntax.GetOrCreate:
		return rs.expr(x.Lookup.Value).union(rs.args(x.Create.Args)).union(rs.own(x))
	case *syntax.QueryCall:
		return rs.args(x.Args).union(rs.own(x))
	case *syntax.Send:
		return rs.subjectArguments(x.X).union(rs.unsupplied(x))
	case *syntax.Wait:
		if s, ok := x.X.(*syntax.Send); ok {
			return rs.subjectArguments(s.X).union(rs.own(x))
		}
		return rs.expr(x.X)
	}
	panic(fmt.Sprintf("check: unexpected expression %T", x))
}

// unsupplied returns the failures of the read of a send that no arm of the send selects, which count at the send.
func (rs *raiser) unsupplied(x *syntax.Send) RaiseSet {
	selected := map[string]bool{}
	for _, arm := range x.Arms {
		t := rs.c.p.Table.Type(arm.Type)
		if arm.Type == nil || builtinName(t) == "Error!" {
			return setOf()
		}
		selected[errorName(t)] = true
	}
	return rs.own(x.X).without(selected)
}

func (rs *raiser) args(args []*syntax.Arg) RaiseSet {
	set := setOf()
	for _, a := range args {
		set = set.union(rs.expr(a.Value))
	}
	return set
}

// own returns the failures of the operation of an expression itself.
func (rs *raiser) own(x syntax.Expr) RaiseSet {
	c := rs.c
	if w, ok := x.(*syntax.Wait); ok {
		set := setOf()
		if s, ok := w.X.(*syntax.Send); ok {
			set = rs.own(s.X)
		}
		c.p.sites[x] = set
		return set
	}
	k := c.p.callees[x]
	if k == nil {
		return setOf()
	}
	if q, ok := x.(*syntax.QueryCall); ok && q.Step != "" && q.Step != syntax.CursorMore {
		c.p.sites[x] = setOf()
		return setOf()
	}
	set := setOf()
	switch {
	case k.message:
	case k.op != nil:
		set = setOf(k.op.Row.Faults...)
	case k.query:
		set = setOf(c.queryFaults(k.entry.Decl.(*syntax.Query))...)
	case k.fn != nil && k.remote && k.kind == syntax.EntityMethod:
		set = rs.raised(k.fn)
		loads := k.entry.Level != resolve.TypeLevel || c.p.DeclaresParticipant(k.fn) || c.p.Loads(k.fn)
		if loads {
			set = set.union(setOf("NotFound!"))
		}
		if c.commits(k.fn, map[*syntax.Func]bool{}) {
			set = set.union(setOf("Duplicate!", "Rejected!"))
			if loads {
				set = set.union(setOf("Frozen!"))
			}
		}
	case k.fn != nil:
		set = rs.raised(k.fn)
	case k.typ != nil:
		set = unknown(x)
	case k.lookup:
		if x.(*syntax.Lookup).Form == syntax.Selecting {
			set = setOf("NotFound!")
		}
	case k.create && k.remote:
		set = setOf("Duplicate!")
	}
	if set.Opaque {
		set.origins = []syntax.Node{x}
	}
	if k.remote {
		set = set.union(runtimeTier)
	}
	if m, ok := x.(*syntax.MethodCall); ok {
		for _, s := range c.p.PlaceSelectors(m) {
			set = set.union(rs.own(s))
		}
	}
	c.p.sites[x] = set
	return set
}

// raised returns the inferred set of a routine and records the read.
func (rs *raiser) raised(fn *syntax.Func) RaiseSet {
	if rs.reads != nil {
		rs.reads[fn] = true
	}
	return rs.c.p.raises[Node{Func: fn}]
}

// commits reports whether a call of an entity method can raise the failures of a commit.
func (c *checker) commits(fn *syntax.Func, seen map[*syntax.Func]bool) bool {
	if seen[fn] {
		return false
	}
	seen[fn] = true
	if c.mutating(fn) || c.p.DeclaresParticipant(fn) || c.p.Creates(fn) {
		return true
	}
	for _, e := range c.edges[Node{Func: fn}] {
		if k := e.Callee; k.fn != nil && !k.remote && k.kind == syntax.EntityMethod && c.commits(k.fn, seen) {
			return true
		}
	}
	return false
}

// handled returns the summary of a block handler.
func (rs *raiser) handled(s *syntax.Handled, header RaiseSet) outcome {
	c := rs.c
	b, ok := s.Stmt.(*syntax.Block)
	if !ok {
		panic(fmt.Sprintf("check: unexpected handled statement %T", s.Stmt))
	}
	protected := b.Stmts
	recovered := region(b)
	compound := recovered == nil
	inner := plain(setOf(), true)
	outer := rs.outer
	rs.outer = append(slices.Clip(outer), rs.selectionOf(s.Arms))
	var per []outcome
	for _, p := range protected {
		if !inner.live {
			per = append(per, plain(setOf(), false))
			continue
		}
		o := rs.stmt(p)
		per = append(per, o)
		inner = inner.then(o)
	}
	rs.outer = outer
	available := setOf()
	for _, o := range per {
		available = available.union(o.avail)
	}
	selected := map[string]bool{}
	remaining := available
	hasAny := false
	out := plain(setOf(), inner.live)
	for _, arm := range s.Arms {
		live := false
		var selects RaiseSet
		switch arm.Kind {
		case syntax.TypedArm:
			t := rs.armType(arm)
			if t == nil || !isError(t) {
				live = true
				break
			}
			name := errorName(t)
			live = !selected[name] && available.selectable(name)
			selects = setOf(name)
			if !selected[name] {
				selected[name] = true
				remaining = remaining.without(map[string]bool{name: true})
			}
		case syntax.AnyArm:
			live = !remaining.Empty()
			selects = remaining
			hasAny = true
		}
		rs.mark(arm, live, true)
		if rs.report {
			for n := range selects.Types {
				if header.Types[n] {
					c.headerArm[keyOf(arm.Origin)] = true
				}
			}
			for _, res := range resumes(arm.Body) {
				if compound {
					rs.replacement(res.Values, res, protected, per, selects)
				} else {
					rs.placeValue(recovered, res, selects)
				}
			}
			if assigned, ok := c.p.noop[arm]; ok {
				rs.noopStore(b, arm, selects, s.Arms)
				if compound {
					rs.noopReads(protected, per, selects, assigned)
				}
			}
		}
		a := rs.stmt(arm.Body)
		out.avail = out.avail.union(a.avail)
		if !a.avail.Empty() {
			out.avail = out.avail.union(selects)
		}
		if live && rs.unrecovered(a.fails) {
			out.fails = out.fails.union(selects)
		}
		out.rets = out.rets.union(a.rets)
		out.live = out.live || a.live
	}
	if hasAny {
		return out
	}
	out.avail = out.avail.union(remaining)
	out.fails = out.fails.union(inner.fails.without(selected))
	out.rets = out.rets.union(inner.rets.without(selected))
	return out
}

// noopStore reports a no-op arm that would leave the old content of a place where a store of a new value failed.
func (rs *raiser) noopStore(s syntax.Stmt, arm *syntax.Arm, selects RaiseSet, arms []*syntax.Arm) {
	c := rs.c
	caught := rs.selectionOf(arms)
	stores, failures := rs.placeStores(s)
	for _, st := range stores {
		target, value := setOf(), setOf()
		for _, f := range failures {
			switch {
			case !inside(f.at, st.node):
			case st.ofTarget(f.at):
				target = target.union(f.set)
			default:
				value = value.union(f.set)
			}
		}
		switch {
		case selects.meets(value):
			c.reportAt(arm, diagnostics.HandleNoOpStore, "a no-op arm cannot recover a failure of the value that a statement stores in an element, an entry, a receiver, or a field of an entity, because a later read would find the old value")
			return
		case selects.meets(target) && !caught.any && !target.without(caught.types).Empty():
			c.reportAt(arm, diagnostics.HandleNoOpStore, "a no-op arm can recover a failure of an assignment target only when its handler catches every failure of the target")
			return
		}
	}
}

// placeStore is a statement or a call that stores in a place, and whether an expression in it selects the place.
type placeStore struct {
	node     syntax.Node
	ofTarget func(at syntax.Expr) bool
}

// siteFailure is the set of errors of one operation that no handler inside the statement selects.
type siteFailure struct {
	at  syntax.Expr
	set RaiseSet
}

// placeStores returns the stores of places in a statement and the failures that leave it.
func (rs *raiser) placeStores(s syntax.Stmt) ([]placeStore, []siteFailure) {
	c := rs.c
	var stores []placeStore
	var failures []siteFailure
	var visit func(root syntax.Node, inner map[string]bool, all bool)
	visit = func(root syntax.Node, inner map[string]bool, all bool) {
		syntax.Inspect(root, func(n syntax.Node) bool {
			mutates := false
			switch n := n.(type) {
			case *syntax.Closure:
				return false
			case *syntax.Handled:
				own := rs.selectionOf(n.Arms)
				maps.Copy(own.types, inner)
				visit(n.Stmt, own.types, all || own.any)
				for _, a := range n.Arms {
					if a.Body != nil {
						visit(a.Body, inner, all)
					}
				}
				return false
			case *syntax.Store, *syntax.CompoundStore:
				var places placeStores
				for _, t := range targetsOf(n) {
					c.placeOf(t, &places)
				}
				if places.place {
					stores = append(stores, placeStore{n, ofTargets(targetsOf(n))})
				}
			case *syntax.MethodCall:
				if k := c.p.callees[n]; k != nil && k.kind == syntax.StructMethod && c.isMutand(n.Receiver) {
					mutates = true
					stores = append(stores, placeStore{n, func(at syntax.Expr) bool { return inside(at, n.Receiver) }})
				}
			}
			x, ok := n.(syntax.Expr)
			if set, site := c.p.sites[x]; ok && site && !all {
				if mutates {
					set = rs.raised(c.p.callees[x].fn)
				}
				failures = append(failures, siteFailure{x, set.without(inner)})
			}
			return true
		})
	}
	visit(s, map[string]bool{}, false)
	return stores, failures
}

// inside reports whether the source of a node lies in the source of another.
func inside(n, outer syntax.Node) bool {
	return n.Where().File == outer.Where().File && within(n, outer)
}

// targetsOf returns the assignment targets of a statement.
func targetsOf(n syntax.Node) []syntax.Expr {
	switch n := n.(type) {
	case *syntax.Store:
		return n.Targets
	case *syntax.CompoundStore:
		return []syntax.Expr{n.Target}
	}
	return nil
}

// ofTargets returns the test of whether an operation selects the place of a target or belongs to one of its keys.
func ofTargets(targets []syntax.Expr) func(at syntax.Expr) bool {
	places := map[origin]bool{}
	var keys []syntax.Node
	for _, t := range targets {
		for x := t; x != nil; {
			switch y := x.(type) {
			case *syntax.FieldRead:
				x = y.X
			case *syntax.IndexRead:
				places[keyOf(y.Origin)] = true
				keys = append(keys, y.Index)
				x = y.X
			default:
				x = nil
			}
		}
	}
	return func(at syntax.Expr) bool {
		_, selector := at.(*syntax.IndexRead)
		return selector && places[keyOf(at.Where())] || slices.ContainsFunc(keys, func(k syntax.Node) bool { return inside(at, k) })
	}
}

// noopReads reports a read of a variable that a protected statement stores and a no-op arm leaves unassigned.
func (rs *raiser) noopReads(protected []syntax.Stmt, per []outcome, selects RaiseSet, assigned map[variable]bool) {
	c := rs.c
	for i, p := range protected {
		o := per[i]
		selectable := o.avail.Opaque && !selects.Empty()
		for n := range selects.Types {
			selectable = selectable || o.avail.Types[n]
		}
		if !selectable {
			continue
		}
		unassigned := map[variable]bool{}
		for _, v := range c.storedPlaces(p).vars {
			if !assigned[v.variable] {
				unassigned[v.variable] = true
			}
		}
		for _, later := range protected[i+1:] {
			if len(unassigned) == 0 {
				break
			}
			syntax.Inspect(later, func(n syntax.Node) bool {
				switch n := n.(type) {
				case *syntax.Name:
					if b := c.p.bindings[n]; b != nil && unassigned[b.variable()] {
						c.reportAt(n, diagnostics.VariableUseBeforeAssign, diagnostics.Code(sourceName(n))+" cannot be read while unassigned, which it is after the no-op arm that recovers the statement storing it")
						delete(unassigned, b.variable())
					}
				case *syntax.Closure:
					return false
				}
				return true
			})
			if st, ok := later.(*syntax.Store); ok {
				for _, t := range st.Targets {
					if b := c.p.stored[t]; b != nil {
						delete(unassigned, b.variable())
					}
				}
			}
		}
	}
}

// resumes returns the resume statements with values of an arm body that target the arm itself.
func resumes(body syntax.Stmt) []*syntax.Resume {
	var out []*syntax.Resume
	if body == nil {
		return nil
	}
	var visit func(n syntax.Node) bool
	visit = func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Resume:
			if len(n.Values) > 0 {
				out = append(out, n)
			}
		case *syntax.Closure:
			return false
		case *syntax.Handled:
			syntax.Inspect(n.Stmt, visit)
			return false
		}
		return true
	}
	syntax.Inspect(body, visit)
	return out
}

// placeFails reports whether an arm can select a failure of a key of a target or of the validation of its place.
func (rs *raiser) placeFails(stmt syntax.Node, selects RaiseSet) bool {
	var targets []syntax.Expr
	var failures []siteFailure
	syntax.Inspect(stmt, func(n syntax.Node) bool {
		if st, ok := n.(*syntax.Store); ok {
			targets = append(targets, st.Targets...)
		}
		if x, ok := n.(syntax.Expr); ok {
			failures = append(failures, siteFailure{x, rs.c.p.sites[x]})
		}
		_, closure := n.(*syntax.Closure)
		return !closure
	})
	ofTarget := ofTargets(targets)
	return slices.ContainsFunc(failures, func(f siteFailure) bool { return selects.meets(f.set) && ofTarget(f.at) })
}

// placeValue rejects a resume that supplies values where its arm selects a failure of a target of the store.
func (rs *raiser) placeValue(stmt syntax.Node, at *syntax.Resume, selects RaiseSet) {
	if rs.placeFails(stmt, selects) {
		rs.c.reportAt(at, diagnostics.HandleIncompatibleReplacement, "an arm that recovers a failure of an assignment target must divert or return and cannot supply values")
	}
}

// replacement checks the values a resume supplies against the results of every statement its arm can recover.
func (rs *raiser) replacement(values []syntax.Expr, at *syntax.Resume, protected []syntax.Stmt, per []outcome, selects RaiseSet) {
	c := rs.c
	for i, p := range protected {
		o := per[i]
		selectable := o.avail.Opaque && !selects.Empty()
		for n := range selects.Types {
			selectable = selectable || o.avail.Types[n]
		}
		if !selectable {
			continue
		}
		results, has := c.statementResults(p)
		supplied := len(values)
		if supplied == 1 && isCall(values[0]) {
			supplied = len(c.p.results[values[0]])
			if supplied == 0 {
				continue
			}
		}
		if !has {
			c.reportAt(at, diagnostics.HandleIncompatibleReplacement, "the arm supplies values for a recovered statement without results")
			continue
		}
		rs.placeValue(p, at, selects)
		if supplied != len(results) {
			c.reportAt(at, diagnostics.HandleIncompatibleReplacement, fmt.Sprintf("the recovered statement has %d results and the replacement supplies %d", len(results), supplied))
			continue
		}
		if len(values) == 1 && isCall(values[0]) {
			for j, t := range c.p.results[values[0]] {
				if !Assignable(t, results[j]) {
					c.reportAt(values[0], diagnostics.HandleIncompatibleReplacement, fmt.Sprintf("result %d has type %s where %s is required", j+1, show(t), show(results[j])))
				}
			}
			continue
		}
		for j, v := range values {
			if d, ok := c.deferred[v]; ok && !c.typeAgainst(v, d, results[j]) {
				c.reportAt(v, diagnostics.HandleIncompatibleReplacement, fmt.Sprintf("the replacement cannot stand where %s is required", show(results[j])))
				continue
			}
			if !c.fits(v, results[j]) {
				c.reportAt(v, diagnostics.HandleIncompatibleReplacement, fmt.Sprintf("a replacement of type %s cannot stand where %s is required", show(c.p.types[v]), show(results[j])))
			}
		}
	}
}

// typeAgainst types a deferred arm value against the type a recovered statement requires, and reports success.
func (c *checker) typeAgainst(v syntax.Expr, d deferredValue, want syntax.Type) bool {
	faults, diags := len(c.faults), len(c.diags)
	c.TypeOf(v, d.sc, d.r, want)
	if len(c.faults) > faults || len(c.diags) > diags {
		c.faults, c.diags = c.faults[:faults], c.diags[:diags]
		return false
	}
	return true
}

// fits reports whether a typed value stands where a type is required.
func (c *checker) fits(v syntax.Expr, want syntax.Type) bool {
	t := c.p.types[v]
	if contextual(v) {
		if lit, ok := v.(*syntax.Lit); ok && lit.Kind == syntax.IntLit {
			return c.inRange(lit, false, want)
		}
		if p, ok := v.(*syntax.Prim); ok && len(p.Args) == 1 {
			if lit, ok := p.Args[0].(*syntax.Lit); ok && lit.Kind == syntax.IntLit {
				return c.inRange(lit, true, want)
			}
		}
	}
	return t != nil && !isNone(t) && Assignable(t, want)
}

// inRange reports whether an integer literal, negated or not, lies within the range of a type that it can take.
func (c *checker) inRange(lit *syntax.Lit, negative bool, want syntax.Type) bool {
	name := builtinName(unwrap(want))
	bounds, ok := integerBounds[name]
	if !ok {
		return name == "Decimal"
	}
	n, _ := new(big.Int).SetString(lit.Canonical(), 10)
	if negative {
		n.Neg(n)
	}
	return n.Cmp(bounds[0]) >= 0 && n.Cmp(bounds[1]) <= 0
}

// mark records whether an arm is live at this site, judged by its origin across every site.
func (rs *raiser) mark(arm *syntax.Arm, live bool, handler bool) {
	if !rs.report {
		return
	}
	c := rs.c
	k := keyOf(arm.Origin)
	c.seen[k] = true
	c.live[k] = c.live[k] || live
	c.deadAt[k] = arm
	c.handlerArm[arm] = handler
}

// isOutcome reports whether a match selects among the outcomes of its subject.
func (rs *raiser) isOutcome(s *syntax.Match) bool {
	if s.Subject == nil || !outcomeArms(s.Arms) {
		return false
	}
	if isCall(s.Subject) || sentOf(s.Subject) != nil {
		return true
	}
	k := rs.c.p.callees[s.Subject]
	return k != nil && k.op != nil && len(k.op.Row.Faults) > 0
}

// covered reports whether an arm list selects every value of its subject by an any arm.
func covered(arms []*syntax.Arm) bool {
	for _, arm := range arms {
		if arm.Kind == syntax.AnyArm {
			return true
		}
	}
	return false
}

// outcomes returns the summary of the subject of an outcome match, marking which arms its outcomes can select.
func (rs *raiser) outcomes(s *syntax.Match) (outcome, bool) {
	c := rs.c
	all := rs.own(s.Subject)
	remaining := all
	selected := map[string]bool{}
	successCovered, present, absent := false, false, false
	success := c.p.types[s.Subject]
	for _, arm := range s.Arms {
		live := true
		switch arm.Kind {
		case syntax.TypedArm:
			t := c.p.locals[arm]
			if t == nil {
				t = c.p.Table.Type(arm.Type)
			}
			switch {
			case t == nil:
			case isError(t):
				name := errorName(t)
				live = !selected[name] && all.selectable(name)
				selected[name] = true
				remaining = remaining.without(map[string]bool{name: true})
			case success != nil && presentMember(success, t):
				live = !successCovered && !present
				present = true
				successCovered = present && absent
			default:
				live = !successCovered
				successCovered = true
			}
		case syntax.NoneArm:
			if success != nil && nullable(success) == success {
				live = !successCovered && !absent
				absent = true
				successCovered = present && absent
			}
		case syntax.AnyArm, syntax.ResultsArm:
			live = !successCovered
			successCovered = true
		case syntax.AnyErrorArm:
			live = !remaining.Empty()
			remaining = setOf()
		}
		rs.mark(arm, live, false)
	}
	out := plain(rs.subjectArguments(s.Subject), false)
	out.avail = out.avail.union(remaining)
	out.fails = out.fails.union(remaining)
	return out, successCovered
}

// match returns the summary of a match.
func (rs *raiser) match(s *syntax.Match) outcome {
	if !rs.isOutcome(s) {
		out := plain(rs.expr(s.Subject), true)
		joined := plain(setOf(), false)
		cover := covered(s.Arms)
		for _, arm := range s.Arms {
			always, never := false, false
			if s.Subject == nil && arm.Kind == syntax.CaseArm {
				always, never = constantArm(arm.Patterns, rs.constBool)
			}
			if never {
				continue
			}
			a := plain(rs.exprs(arm.Patterns), true)
			if arm.Body != nil {
				a = a.then(rs.stmt(arm.Body))
			}
			joined = joined.join(a)
			if always {
				cover = true
				break
			}
		}
		joined.live = joined.live || !cover
		return out.then(joined)
	}
	out, successCovered := rs.outcomes(s)
	for _, arm := range s.Arms {
		if arm.Body != nil {
			out = out.join(rs.stmt(arm.Body))
		} else {
			out.live = true
		}
	}
	out.live = out.live || !successCovered
	return out
}

// subjectArguments returns the failures of evaluating the operands of a subject operation.
func (rs *raiser) subjectArguments(x syntax.Expr) RaiseSet {
	switch x := x.(type) {
	case *syntax.Wait:
		if s, ok := x.X.(*syntax.Send); ok {
			return rs.subjectArguments(s.X)
		}
	case *syntax.Call:
		return rs.args(x.Args).union(rs.expr(x.Callee))
	case *syntax.MethodCall:
		if selectors := rs.c.p.PlaceSelectors(x); selectors != nil {
			set := rs.args(x.Args)
			for _, s := range selectors {
				set = set.union(rs.expr(s.Index))
			}
			return set
		}
		return rs.expr(x.Receiver).union(rs.args(x.Args))
	case *syntax.ServiceCall:
		return rs.args(x.Args)
	case *syntax.DotMember:
		return rs.args(x.Args)
	case *syntax.Prim:
		return rs.exprs(x.Args)
	case *syntax.IndexRead:
		return rs.expr(x.X).union(rs.expr(x.Index))
	case *syntax.Slice:
		return rs.expr(x.X).union(rs.expr(x.Lo)).union(rs.expr(x.Hi))
	case *syntax.Format:
		var slots []syntax.Expr
		for _, p := range x.Parts {
			if p.Slot != nil {
				slots = append(slots, p.Slot)
			}
		}
		return rs.exprs(slots)
	}
	return setOf()
}

// sourceName returns a local name as the source writes it, without the suffix of a fresh name.
func sourceName(x *syntax.Name) string {
	o := x.Where()
	if text := o.File.Text[o.Start:o.End]; text != "" && strings.HasPrefix(x.Name, text) {
		return text
	}
	return x.Name
}
