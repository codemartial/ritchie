// This file is the rewrite of futures of phase B: it decides which reads are in
// flight, which locals hold a future, and which uses wait, and writes the kernel
// forms send, wait, and join with the future types of the locals.
package lower

import (
	"maps"
	"slices"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/syntax"
)

// local identifies a local of a body by its declaration and its name.
type local struct {
	decl syntax.Node
	name string
}

// holding is what a local holds: a value, a future of its value, or a collection whose elements are futures.
type holding uint8

const (
	value holding = iota
	whole
	elements
)

// flights is what the rewrite of futures decides for the bodies of a program after phase A.
type flights struct {
	p          *check.Program
	sequential bool
	inline     map[*syntax.Handled]bool
	sent       map[syntax.Expr]bool
	kept       map[syntax.Expr]bool
	valued     map[syntax.Expr]bool
	arms       map[syntax.Expr][]*syntax.SendArm
	held       map[local]holding
	fixed      map[local]bool
	indexed    map[local]bool
	merged     map[*syntax.Store][]*syntax.VarTarget
	dropped    map[syntax.Stmt]bool
	effects    map[syntax.Expr]bool
	shadows    map[local]string
}

func newFlights(p *check.Program, sequential bool, inline map[*syntax.Handled]bool) *flights {
	return &flights{p: p, sequential: sequential, inline: inline, sent: map[syntax.Expr]bool{}, kept: map[syntax.Expr]bool{}, valued: map[syntax.Expr]bool{},
		arms: map[syntax.Expr][]*syntax.SendArm{}, held: map[local]holding{}, fixed: map[local]bool{}, indexed: map[local]bool{},
		merged: map[*syntax.Store][]*syntax.VarTarget{}, dropped: map[syntax.Stmt]bool{}, effects: map[syntax.Expr]bool{}, shadows: map[local]string{}}
}

// pass is one walk of a body under the holdings found so far.
type pass struct {
	*flights
	b        *outcomes
	hs       []handler
	recovers map[syntax.Stmt]int
	orig     *original
	results  []syntax.Type
	blocked  map[syntax.Expr]bool
	grew     bool
}

// analyse decides the futures of one routine or closure body with its parameters and the result types of its routine.
func (fl *flights) analyse(b *outcomes, body *syntax.Block, params []*syntax.Param, results []syntax.Type) []syntax.Stmt {
	fl.places(body)
	for {
		w := &pass{flights: &flights{p: fl.p, sequential: fl.sequential, inline: fl.inline, sent: map[syntax.Expr]bool{}, kept: map[syntax.Expr]bool{}, valued: map[syntax.Expr]bool{},
			arms: map[syntax.Expr][]*syntax.SendArm{}, held: fl.held, fixed: fl.fixed, indexed: fl.indexed, merged: map[*syntax.Store][]*syntax.VarTarget{}, dropped: map[syntax.Stmt]bool{}},
			b: b, results: results, blocked: map[syntax.Expr]bool{}, recovers: map[syntax.Stmt]int{}}
		w.stmts(body.Stmts)
		if w.grew {
			continue
		}
		maps.Copy(fl.sent, w.sent)
		maps.Copy(fl.kept, w.kept)
		maps.Copy(fl.valued, w.valued)
		maps.Copy(fl.arms, w.arms)
		maps.Copy(fl.merged, w.merged)
		maps.Copy(fl.dropped, w.dropped)
		break
	}
	var shadows []syntax.Stmt
	for _, p := range params {
		l := local{p, p.Name}
		if fl.held[l] == value {
			continue
		}
		fl.shadows[l] = b.fresh(p.Name)
		t := &syntax.VarTarget{Origin: p.Origin, Type: fl.futureType(p.Type, fl.held[l]), Name: fl.shadows[l]}
		shadows = append(shadows, &syntax.VarDecl{Origin: p.Origin, Targets: []*syntax.VarTarget{t}, Values: []syntax.Expr{name(p.Origin, p.Name)}})
	}
	return shadows
}

// places records the locals of a body that hold no future.
func (fl *flights) places(body *syntax.Block) {
	root := func(x syntax.Expr, selected bool) {
		indexed := false
		for {
			switch y := x.(type) {
			case *syntax.FieldRead:
				x, selected = y.X, true
				continue
			case *syntax.IndexRead:
				_, plain := y.X.(*syntax.Name)
				x, selected, indexed = y.X, selected || !plain, true
				continue
			case *syntax.Name:
				if l, ok := fl.local(y); ok {
					fl.fixed[l] = fl.fixed[l] || selected
					fl.indexed[l] = fl.indexed[l] || indexed
				}
			}
			return
		}
	}
	syntax.Inspect(body, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Closure:
			inside := map[syntax.Node]bool{}
			syntax.Inspect(n, func(m syntax.Node) bool {
				inside[m] = true
				return true
			})
			syntax.Inspect(n, func(m syntax.Node) bool {
				if x, ok := m.(*syntax.Name); ok {
					if l, ok := fl.local(x); ok && !inside[l.decl] {
						fl.fixed[l] = true
					}
				}
				return true
			})
			return false
		case *syntax.Store:
			for _, t := range n.Targets {
				root(t, false)
			}
		case *syntax.MethodCall:
			if fl.p.ChangesReceiver(n) {
				root(n.Receiver, true)
			}
		}
		return true
	})
}

// local returns the local that a plain name refers to.
func (fl *flights) local(x syntax.Expr) (local, bool) {
	n, ok := x.(*syntax.Name)
	if !ok || n.Module != "" || n.Owner != nil {
		return local{}, false
	}
	d := fl.p.Local(n)
	return local{d, n.Name}, d != nil
}

// typeOf returns the type of a local without its holding.
func (fl *flights) typeOf(l local) syntax.Type {
	if loop, ok := l.decl.(*syntax.IterFor); ok {
		return fl.p.LoopVarTypes(loop)[slices.Index(loop.Vars, l.name)]
	}
	return fl.p.LocalType(l.decl)
}

// element returns the type of the elements of a collection type that can hold futures.
func element(t syntax.Type) syntax.Type {
	switch t := t.(type) {
	case *syntax.Array:
		return t.Elem
	case *syntax.Dict:
		return t.Value
	}
	return nil
}

// holds reports whether a local can hold a future.
func (w *pass) holds(l local) bool {
	switch l.decl.(type) {
	case *syntax.VarTarget, *syntax.Param:
		return !w.fixed[l]
	}
	return false
}

// hold records that a local holds a future or futures as elements.
func (w *pass) hold(l local, h holding) bool {
	if !w.holds(l) || h == elements && element(w.typeOf(l)) == nil || h == whole && w.indexed[l] {
		return false
	}
	if w.held[l] < h {
		w.held[l], w.grew = h, true
	}
	return w.held[l] == h
}

// read reports whether a call is a remote read or a call of a reader whose future can stay in flight.
func (w *pass) read(x syntax.Expr) bool {
	if !w.p.Read(x) && !w.p.Reader(x) || w.sequential || w.blocked[x] {
		return false
	}
	return !w.b.selects(x, ctx{hs: w.hs, orig: w.orig}, nil, false)
}

// future returns the type of the value of an expression of a future type.
func (fl *flights) future(x syntax.Expr) syntax.Type {
	switch x := x.(type) {
	case *syntax.Name:
		if l, ok := fl.local(x); ok && fl.held[l] == whole {
			return fl.typeOf(l)
		}
	case *syntax.IndexRead:
		if l, ok := fl.local(x.X); ok && fl.held[l] == elements {
			return element(fl.typeOf(l))
		}
	}
	return nil
}

// moves reports whether a value put into a place of a type is a move of a future.
func (w *pass) moves(x syntax.Expr, t syntax.Type) bool {
	switch x.(type) {
	case *syntax.ServiceCall, *syntax.Call:
		rs := w.p.Results(x)
		return w.read(x) && len(rs) == 1 && check.Same(rs[0], t)
	}
	f := w.future(x)
	if _, element := x.(*syntax.IndexRead); element && (len(w.hs) > 0 || w.orig != nil) {
		return false
	}
	return f != nil && check.Same(f, t)
}

// futures reports whether a value put into a collection place of a type holds a future as an element.
func (w *pass) futures(x syntax.Expr, t syntax.Type, mark bool) bool {
	elem := element(t)
	if elem == nil {
		return false
	}
	found := false
	each := func(el syntax.Expr) {
		moved := w.moves(el, elem)
		found = found || moved
		if moved && mark {
			w.keep(el)
		}
	}
	switch x := x.(type) {
	case *syntax.Name:
		l, ok := w.local(x)
		return ok && w.held[l] == elements && check.Same(w.typeOf(l), t)
	case *syntax.ArrayLit:
		for _, el := range x.Elems {
			each(el)
		}
	case *syntax.DictLit:
		for _, en := range x.Entries {
			each(en.Value)
		}
	}
	return found
}

// keep records that an expression of a future type stays a future.
func (w *pass) keep(x syntax.Expr) {
	w.kept[x] = true
	if ix, ok := x.(*syntax.IndexRead); ok {
		w.kept[ix.X] = true
	}
}

// put records the store of a value into a local of a type.
func (w *pass) put(l local, x syntax.Expr, t syntax.Type) {
	switch {
	case w.held[l] != elements && w.moves(x, t) && w.hold(l, whole):
		w.keep(x)
	case w.futures(x, t, false) && w.hold(l, elements):
		w.futures(x, t, true)
		w.kept[x] = true
	}
}

// appended returns the appended value of a store of append to its own first argument.
func (w *pass) appended(target, x syntax.Expr) syntax.Expr {
	c, ok := x.(*syntax.Call)
	if !ok || len(c.Args) != 2 {
		return nil
	}
	op := w.p.Operation(c)
	l, plain := w.local(target)
	first, same := w.local(c.Args[0].Value)
	if op == nil || op.Row.Name != "append" || !op.Row.Futures || !plain || !same || first != l {
		return nil
	}
	return c.Args[1].Value
}

// store records the stores of a declaration or a store into its targets.
func (w *pass) store(targets, values []syntax.Expr, at func(i int) (local, syntax.Type, bool)) {
	if len(values) == 1 && len(targets) > 1 {
		rs := w.p.Results(values[0])
		moved := w.read(values[0]) && len(rs) == len(targets)
		locals := make([]local, len(targets))
		for i := 0; moved && i < len(targets); i++ {
			l, t, ok := at(i)
			locals[i] = l
			moved = ok && w.holds(l) && check.Same(rs[i], t) && w.held[l] != elements && !w.indexed[l]
		}
		if moved {
			w.keep(values[0])
			for _, l := range locals {
				w.hold(l, whole)
			}
		}
		return
	}
	for i, x := range values {
		if l, t, ok := at(i); ok {
			w.put(l, x, t)
			continue
		}
		ix, ok := targets[i].(*syntax.IndexRead)
		if !ok {
			continue
		}
		if l, ok := w.local(ix.X); ok {
			if elem := element(w.typeOf(l)); elem != nil && w.moves(x, elem) && w.hold(l, elements) {
				w.keep(x)
			}
		}
	}
}

// stmts walks a statement list and decides where the routine waits for each read.
func (w *pass) stmts(list []syntax.Stmt) {
	for i, s := range list {
		if d, ok := s.(*syntax.VarDecl); ok && i+1 < len(list) && len(d.Targets) == 1 && len(d.Values) == 1 {
			if c, ok := d.Values[0].(*syntax.Call); ok && w.p.Reader(c) && computesOn(first(list[i+1]), d.Targets[0].Name) {
				w.blocked[c] = true
			}
		}
		w.stmt(s)
		h, ok := s.(*syntax.Handled)
		if !ok || !w.inline[h] {
			continue
		}
		st := w.supplied(h)
		if st == nil || i < len(st.Targets) {
			continue
		}
		decls := list[i-len(st.Targets) : i]
		var targets []*syntax.VarTarget
		for j, d := range decls {
			v, ok := d.(*syntax.VarDecl)
			t, plain := st.Targets[j].(*syntax.Name)
			if !ok || !plain || len(v.Values) != 0 || len(v.Targets) != 1 || v.Targets[0].Name != t.Name {
				targets = nil
				break
			}
			targets = append(targets, v.Targets[0])
		}
		if targets != nil {
			w.merged[st] = targets
			for _, d := range decls {
				w.dropped[d] = true
			}
		}
	}
}

// first returns the expression that a statement evaluates first when the statement has one value, or nil.
func first(s syntax.Stmt) syntax.Expr {
	switch s := s.(type) {
	case *syntax.VarDecl:
		if len(s.Values) == 1 {
			return s.Values[0]
		}
	case *syntax.Store:
		if len(s.Values) == 1 {
			return s.Values[0]
		}
	case *syntax.Return:
		if len(s.Values) == 1 {
			return s.Values[0]
		}
	}
	return nil
}

// computesOn reports whether an expression is a primitive operation over literals and plain names that include a local.
func computesOn(x syntax.Expr, name string) bool {
	if _, ok := x.(*syntax.Prim); !ok {
		return false
	}
	uses, simple := false, true
	syntax.Inspect(x, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Prim, *syntax.Lit:
		case *syntax.Name:
			uses = uses || n.Name == name && n.Module == "" && n.Owner == nil
		default:
			simple = false
		}
		return simple
	})
	return uses && simple
}

// supplied returns the store of an inline handler whose read carries the arms of the handler, or nil.
func (w *pass) supplied(h *syntax.Handled) *syntax.Store {
	last := protectedStatement(h)
	st, ok := last.(*syntax.Store)
	if !ok || len(st.Values) != 1 || w.arms[st.Values[0]] == nil {
		return nil
	}
	return st
}

// protectedStatement returns the last statement of the one region that an inline handler protects.
func protectedStatement(h *syntax.Handled) syntax.Stmt {
	blk, ok := h.Stmt.(*syntax.Block)
	if !ok || len(blk.Stmts) != 1 {
		return nil
	}
	region, ok := blk.Stmts[0].(*syntax.Block)
	if !ok || !region.Region || len(region.Stmts) == 0 {
		return nil
	}
	return region.Stmts[len(region.Stmts)-1]
}

// block marks the reads of one statement that an effect of the same statement follows in evaluation order.
func (w *pass) block(xs ...syntax.Expr) {
	var order []syntax.Node
	for _, x := range xs {
		if x != nil {
			syntax.Inspect(x, func(n syntax.Node) bool {
				if _, closure := n.(*syntax.Closure); closure {
					return false
				}
				order = append(order, n)
				return true
			})
		}
	}
	last := -1
	for i, n := range order {
		if x, ok := n.(syntax.Expr); ok && w.p.Marks.Effect(x) {
			last = i
		}
	}
	for i, n := range order {
		x, ok := n.(syntax.Expr)
		if !ok || i >= last || !w.p.Read(x) && !w.p.Reader(x) {
			continue
		}
		size := 0
		syntax.Inspect(n, func(syntax.Node) bool { size++; return true })
		if i+size <= last {
			w.blocked[x] = true
		}
	}
}

// stmt walks one statement of the program after phase A.
func (w *pass) stmt(s syntax.Stmt) {
	switch s := s.(type) {
	case *syntax.VarDecl:
		w.belongs(s)
		w.block(s.Values...)
		targets := make([]syntax.Expr, len(s.Targets))
		w.store(targets, s.Values, func(i int) (local, syntax.Type, bool) {
			t := s.Targets[i]
			return local{t, t.Name}, w.p.LocalType(t), true
		})
		w.exprs(s.Values, true)
	case *syntax.Store:
		w.belongs(s)
		w.block(append(slices.Clone(s.Targets), s.Values...)...)
		if len(s.Targets) == 1 && len(s.Values) == 1 {
			if y := w.appended(s.Targets[0], s.Values[0]); y != nil {
				l, _ := w.local(s.Targets[0])
				if elem := element(w.typeOf(l)); w.moves(y, elem) && w.hold(l, elements) {
					w.keep(y)
				}
				if w.held[l] == elements {
					w.kept[s.Values[0]], w.kept[s.Values[0].(*syntax.Call).Args[0].Value] = true, true
				}
				w.target(s.Targets[0])
				w.exprs(s.Values, false)
				return
			}
		}
		locals := true
		w.store(s.Targets, s.Values, func(i int) (local, syntax.Type, bool) {
			l, ok := w.local(s.Targets[i])
			locals = locals && ok
			if !ok {
				return l, nil, false
			}
			return l, w.typeOf(l), true
		})
		for _, t := range s.Targets {
			w.target(t)
		}
		w.exprs(s.Values, locals && len(s.Values) == 1)
	case *syntax.ExprStmt:
		w.belongs(s)
		w.block(s.X)
		if w.read(s.X) {
			w.keep(s.X)
		}
		w.exprs([]syntax.Expr{s.X}, true)
	case *syntax.Return:
		w.block(s.Values...)
		w.exprs(s.Values, false)
	case *syntax.Resume:
		w.exprs(s.Values, false)
	case *syntax.Block:
		w.stmts(s.Stmts)
	case *syntax.For:
		w.stmts(s.Body.Stmts)
	case *syntax.IterFor:
		w.block(s.Source)
		v := local{s, s.Vars[len(s.Vars)-1]}
		if l, ok := w.local(s.Source); ok && w.held[l] == elements && !w.fixed[v] && !w.indexed[v] {
			w.kept[s.Source] = true
			if w.held[v] != whole {
				w.held[v], w.grew = whole, true
			}
		}
		w.exprs([]syntax.Expr{s.Source}, false)
		w.stmts(s.Body.Stmts)
	case *syntax.Match:
		if s.Subject != nil {
			w.block(s.Subject)
			w.exprs([]syntax.Expr{s.Subject}, false)
		}
		for _, arm := range s.Arms {
			w.exprs(arm.Patterns, false)
			if arm.Body != nil {
				w.stmt(arm.Body)
			}
		}
	case *syntax.Handled:
		w.handled(s)
	}
}

// target marks the names of an assignment target that are no uses of a value.
func (w *pass) target(t syntax.Expr) {
	switch t := t.(type) {
	case *syntax.Name:
		w.kept[t] = true
	case *syntax.IndexRead:
		if l, ok := w.local(t.X); ok && w.held[l] == elements {
			w.kept[t], w.kept[t.X] = true, true
		}
		w.exprs([]syntax.Expr{t.X, t.Index}, false)
	case *syntax.FieldRead:
		w.exprs([]syntax.Expr{t.X}, false)
	}
}

// handled walks a handler on a block, with its protected statements and its arm bodies.
func (w *pass) handled(s *syntax.Handled) {
	blk, ok := s.Stmt.(*syntax.Block)
	if !ok {
		return
	}
	outer, orig := w.hs, w.orig
	for _, st := range blk.Stmts {
		if l := w.leaf(st); l != nil {
			w.recovers[l]++
		}
	}
	w.hs = append([]handler{{arms: s.Arms}}, outer...)
	w.stmts(blk.Stmts)
	w.hs, w.orig = outer, &original{}
	for _, arm := range s.Arms {
		if arm.Body != nil {
			w.stmt(arm.Body)
		}
	}
	w.orig = orig
}

// leaf returns the statement whose results a handler supplies when it recovers a statement.
func (w *pass) leaf(st syntax.Stmt) syntax.Stmt {
	switch s := st.(type) {
	case *syntax.VarDecl, *syntax.Store, *syntax.ExprStmt:
		return st
	case *syntax.Block:
		if s.Region && len(s.Stmts) > 0 {
			return w.leaf(s.Stmts[len(s.Stmts)-1])
		}
	case *syntax.Handled:
		if blk, ok := s.Stmt.(*syntax.Block); ok && w.inline[s] && len(blk.Stmts) == 1 {
			return w.leaf(blk.Stmts[0])
		}
	}
	return nil
}

// belongs records the arms of the enclosing handlers on the read of a statement whose failures they resolve.
func (w *pass) belongs(st syntax.Stmt) {
	var read syntax.Expr
	var locals []local
	plain := true
	switch st := st.(type) {
	case *syntax.VarDecl:
		if len(st.Values) == 1 {
			read = st.Values[0]
			for _, t := range st.Targets {
				locals = append(locals, local{t, t.Name})
			}
		}
	case *syntax.Store:
		if len(st.Values) == 1 {
			read = st.Values[0]
			for _, t := range st.Targets {
				l, ok := w.local(t)
				plain = plain && ok
				locals = append(locals, l)
			}
		}
	case *syntax.ExprStmt:
		read = st.X
	}
	if read == nil || !plain || len(w.hs) == 0 || w.sequential || !w.p.Read(read) && !w.p.Reader(read) {
		return
	}
	w.block(read)
	rs := w.p.Results(read)
	if w.blocked[read] || len(rs) != len(locals) {
		return
	}
	for i, l := range locals {
		if !w.holds(l) || w.indexed[l] || w.held[l] == elements || !check.Same(rs[i], w.typeOf(l)) {
			return
		}
	}
	set := w.p.Site(read)
	exclude := map[string]bool{}
	all := false
	var arms []*syntax.SendArm
	for i, h := range w.hs {
		for _, arm := range h.arms {
			key, selecting := "", false
			switch arm.Kind {
			case syntax.TypedArm:
				key = w.b.errorKey(arm.Type)
				selecting = !all && !exclude[key] && (set.Types[key] || set.Opaque)
			case syntax.AnyArm:
				selecting = !all && remaining(set, exclude)
			default:
				return
			}
			out := w.sendArm(arm, len(rs), i < w.recovers[st])
			switch {
			case out == nil && selecting:
				return
			case out == nil, !selecting && (i > 0 || w.recovers[st] == 0):
				continue
			}
			arms = append(arms, out)
			exclude[key] = true
			all = all || arm.Kind == syntax.AnyArm || key == "Error!"
		}
	}
	if len(arms) == 0 || w.orig != nil && !all && remaining(set, exclude) {
		return
	}
	for _, l := range locals {
		if !w.hold(l, whole) {
			return
		}
	}
	w.arms[read] = arms
	w.keep(read)
}

// sendArm returns the arm of a send for a handler arm that only supplies want known values.
func (w *pass) sendArm(arm *syntax.Arm, want int, supplies bool) *syntax.SendArm {
	out := &syntax.SendArm{Origin: arm.Origin, Type: arm.Type}
	out.Construct = syntax.SendArmNode
	if arm.Kind == syntax.AnyArm {
		out.Type = nil
	}
	body, ok := arm.Body.(*syntax.Block)
	if !ok || len(body.Stmts) > 1 {
		return nil
	}
	if len(body.Stmts) == 1 {
		switch st := body.Stmts[0].(type) {
		case *syntax.Resume:
			out.Values = st.Values
		case *syntax.Return:
			out.Values, out.Return, want, supplies = st.Values, true, len(w.results), true
		default:
			return nil
		}
	}
	if !supplies || len(out.Values) != want || len(body.Stmts) == 0 && want > 0 {
		return nil
	}
	for _, v := range out.Values {
		if !w.known(v) {
			return nil
		}
	}
	out.Values = copies(out.Values)
	return out
}

// known reports whether a handler value is a known value.
func (w *pass) known(x syntax.Expr) bool {
	if t, ok := w.p.TypeOf(x).(*syntax.Named); ok && len(t.Name) > 1 && t.Name[len(t.Name)-1] == '!' {
		return false
	}
	switch x := x.(type) {
	case *syntax.Lit:
		return true
	case *syntax.Prim:
		return plain(x) && isLit(x.Args[0])
	case *syntax.ArrayLit:
		return !slices.ContainsFunc(x.Elems, func(e syntax.Expr) bool { return !w.known(e) })
	case *syntax.DictLit:
		return !slices.ContainsFunc(x.Entries, func(e *syntax.DictEntry) bool { return !w.known(e.Key) || !w.known(e.Value) })
	case *syntax.Name:
		if l, ok := w.local(x); ok {
			return w.held[l] == value
		}
		return w.p.Collection(x) || w.p.Constant(x) != nil
	case *syntax.Construct:
		return !slices.ContainsFunc(x.Args, func(a *syntax.Arg) bool { return !w.known(a.Value) })
	}
	return false
}

// exprs walks the values of a statement.
func (w *pass) exprs(xs []syntax.Expr, whole bool) {
	for _, x := range xs {
		if c, ok := x.(*syntax.Call); ok && (whole && len(xs) == 1 || w.kept[x]) && w.p.Reader(c) {
			w.sent[x] = true
		}
		w.expr(x)
	}
}

// expr walks an expression outside its closures and records each remote read as sent.
func (w *pass) expr(x syntax.Expr) {
	if x == nil {
		return
	}
	syntax.Inspect(x, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Closure:
			return false
		case *syntax.Send:
			if c, ok := n.X.(*syntax.Call); ok {
				for _, a := range c.Args {
					w.expr(a.Value)
				}
			}
			if c, ok := n.X.(*syntax.ServiceCall); ok {
				for _, a := range c.Args {
					w.expr(a.Value)
				}
			}
			return false
		case *syntax.ServiceCall:
			w.sent[n] = w.sent[n] || w.p.Read(n)
		case *syntax.Call:
			if w.kept[n] && w.p.Reader(n) {
				w.sent[n] = true
			}
			if op := w.p.Operation(n); op != nil && op.Row.Futures && op.Row.Name != "append" && len(n.Args) == 1 {
				if l, ok := w.local(n.Args[0].Value); ok && w.held[l] == elements {
					w.kept[n.Args[0].Value] = true
				}
			}
		case *syntax.IndexRead:
			if l, ok := w.local(n.X); ok && w.held[l] == elements {
				if w.kept[n] || len(w.hs) == 0 && w.orig == nil {
					w.kept[n.X] = true
				} else {
					w.valued[n] = true
				}
			}
		}
		return true
	})
}

// futureType returns a written type under a holding.
func (fl *flights) futureType(t syntax.Type, h holding) syntax.Type {
	o := t.Where()
	o.Construct = syntax.FutureType
	switch h {
	case whole:
		return &syntax.Future{Origin: o, Elem: t}
	case elements:
		switch c := t.(type) {
		case *syntax.Array:
			return &syntax.Array{Origin: c.Origin, Elem: &syntax.Future{Origin: o, Elem: c.Elem}, Length: c.Length}
		case *syntax.Dict:
			return &syntax.Dict{Origin: c.Origin, Key: c.Key, Value: &syntax.Future{Origin: o, Elem: c.Value}}
		}
	}
	return t
}

// targets returns the targets of a declaration with the type of each under its holding.
func (fl *flights) targets(ts []*syntax.VarTarget) []*syntax.VarTarget {
	out := make([]*syntax.VarTarget, len(ts))
	for i, t := range ts {
		out[i] = t
		if w := fl.futureType(t.Type, fl.held[local{t, t.Name}]); w != t.Type {
			out[i] = &syntax.VarTarget{Origin: t.Origin, Type: w, Name: t.Name, Implied: t.Implied}
		}
	}
	return out
}

// rewrite returns the kernel form of a sub-expression that the rewrite of futures changes.
func (fl *flights) rewrite(y syntax.Expr, inner func(syntax.Expr) syntax.Expr) (syntax.Expr, bool) {
	o := y.Where()
	if l, ok := fl.local(y); ok && fl.shadows[l] != "" {
		var out syntax.Expr = name(o, fl.shadows[l])
		if !fl.kept[y] {
			o.Construct = syntax.WaitExpr
			out = &syntax.Wait{Origin: o, X: out}
		}
		return out, true
	}
	switch {
	case fl.sent[y]:
		o.Construct = syntax.SendExpr
		var out syntax.Expr = &syntax.Send{Origin: o, X: inner(y), Arms: fl.arms[y]}
		if !fl.kept[y] {
			o.Construct = syntax.WaitExpr
			out = &syntax.Wait{Origin: o, X: out}
		}
		return out, true
	case !fl.kept[y] && !fl.valued[y] && (fl.future(y) != nil || fl.collection(y)):
		o.Construct = syntax.WaitExpr
		return &syntax.Wait{Origin: o, X: inner(y)}, true
	case fl.p.Marks.Effect(y):
		out := inner(y)
		fl.effects[out] = true
		return out, true
	}
	return nil, false
}

// collection reports whether an expression is a local collection of futures.
func (fl *flights) collection(x syntax.Expr) bool {
	l, ok := fl.local(x)
	return ok && fl.held[l] == elements
}

// effect reports whether a call of the program that phase B built is an effect.
func (fl *flights) effect(x syntax.Expr) bool { return fl.effects[x] || fl.p.Marks.Effect(x) }

// joined returns a body with a join in front of each statement that holds an effect or returns, and at its end.
func (fl *flights) joined(body *syntax.Block) *syntax.Block {
	need := map[syntax.Stmt]bool{}
	end := false
	check.Reached(body, fl.effect, func(s syntax.Stmt) {
		if s == nil {
			end = true
		}
		need[s] = true
	})
	if len(need) == 0 {
		return body
	}
	out := block(body.Origin, joins(body.Stmts, need))
	if end {
		o := body.Origin
		o.Start = max(o.Start, o.End-1)
		out.Stmts = append(out.Stmts, join(o))
	}
	return out
}

// join returns a join at an origin.
func join(o syntax.Origin) syntax.Stmt {
	o.Construct = syntax.JoinStmt
	return &syntax.Join{Origin: o}
}

// joins returns a statement list with a join in front of each statement that needs one.
func joins(list []syntax.Stmt, need map[syntax.Stmt]bool) []syntax.Stmt {
	out := make([]syntax.Stmt, 0, len(list))
	for _, s := range list {
		if need[s] {
			out = append(out, join(s.Where()))
		}
		out = append(out, within(s, need))
	}
	return out
}

// within returns a statement with the joins that the statements inside it need, where a loop keeps its node.
func within(s syntax.Stmt, need map[syntax.Stmt]bool) syntax.Stmt {
	switch s := s.(type) {
	case *syntax.Block:
		return &syntax.Block{Origin: s.Origin, Stmts: joins(s.Stmts, need), Region: s.Region}
	case *syntax.For:
		s.Body = within(s.Body, need).(*syntax.Block)
	case *syntax.IterFor:
		s.Body = within(s.Body, need).(*syntax.Block)
	case *syntax.Match:
		out := &syntax.Match{Origin: s.Origin, Subject: s.Subject, Arms: make([]*syntax.Arm, len(s.Arms))}
		for i, arm := range s.Arms {
			a := *arm
			switch {
			case arm.Body == nil:
			case need[arm.Body]:
				a.Body = block(arm.Body.Where(), joins([]syntax.Stmt{arm.Body}, need))
			default:
				a.Body = within(arm.Body, need)
			}
			out.Arms[i] = &a
		}
		return out
	}
	return s
}
