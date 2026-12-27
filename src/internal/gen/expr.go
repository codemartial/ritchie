// This file writes expressions: every effect and every fallible operation is hoisted
// into a statement in evaluation order, so the Go expression that remains reads values
// only.
package gen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// attempt is the evaluation of a fallible operation.
type attempt struct {
	results []string
	err     string
	fault   string
	callee  *syntax.Func
}

// expr returns the Go expression of a single-valued kernel expression.
func (f *fn) expr(x syntax.Expr) string {
	if ix, ok := x.(*syntax.IndexRead); ok && f.e.p.Instances(ix.X) {
		return f.instance(x) + "." + identifierField
	}
	if f.moves(x) {
		return f.moved(x)
	}
	switch x := x.(type) {
	case *syntax.Lit:
		return f.e.literal(x, f.e.p.TypeOf(x))
	case *syntax.Endpoint:
		return f.e.endpoint(x)
	case *syntax.Name:
		return f.name(x)
	case *syntax.Self:
		if f.e.entityOf(f.self) != nil {
			return "self." + identifierField
		}
		return "(*self)"
	case *syntax.Prim:
		return f.prim(x)
	case *syntax.Logical:
		return f.logical(x)
	case *syntax.Format, *syntax.Call, *syntax.MethodCall, *syntax.ServiceCall, *syntax.IndexRead, *syntax.Slice, *syntax.Create, *syntax.Lookup, *syntax.GetOrCreate, *syntax.QueryCall, *syntax.Publish:
		a := f.attempt(x, true)
		f.propagate(a)
		return a.results[0]
	case *syntax.Send:
		return f.futures(x)[0]
	case *syntax.Wait:
		if s, ok := x.X.(*syntax.Send); ok {
			a := f.waitSend(s, true)
			f.propagate(a)
			return a.results[0]
		}
		return f.payload(x, f.wait(x))
	case *syntax.Closure:
		return f.closure(x)
	case *syntax.Construct:
		return f.construct(x)
	case *syntax.ArrayLit:
		t := f.e.p.TypeOf(x).(*syntax.Array)
		if futureOf(t.Elem) != nil {
			return f.collected(x, t)
		}
		elems := make([]syntax.Type, len(x.Elems))
		for i := range elems {
			elems[i] = t.Elem
		}
		return "rlr.ArrayOf[" + f.e.goType(t.Elem) + "](" + strings.Join(f.values(x.Elems, elems), ", ") + ")"
	case *syntax.DictLit:
		return f.dict(x)
	case *syntax.FieldRead:
		return f.payload(x, f.field(x))
	default:
		panic(fmt.Sprintf("gen: unexpected expression %T", x))
	}
}

// payload returns the present value of a nullable path that the kernel narrows.
func (f *fn) payload(x syntax.Expr, v string) string {
	if !f.e.p.Narrowed(x) {
		return v
	}
	if t := f.e.p.TypeOf(x); f.e.boxed(t) && f.e.modes.Of(x) == check.Consume {
		return v + ".Take(" + f.e.cloneFn(t) + ")"
	}
	return v + ".Value()"
}

// livePayload returns the place of the present value of a nullable path that the kernel narrows.
func (f *fn) livePayload(x syntax.Expr, at spot) spot {
	if !f.e.p.Narrowed(x) {
		return at
	}
	if t := f.e.p.TypeOf(x); f.e.boxed(t) {
		f.pin(at.write, f.e.cloneFn(t))
		return spot{"(*" + at.read + ".Ref())", "(*" + at.write + ".Place(" + f.e.cloneFn(t) + "))"}
	}
	return spot{"(*" + at.read + ".Place())", "(*" + at.write + ".Place())"}
}

// throughBox reports whether a place lies under the present value of a narrowed nullable that is an rlr.Box.
func (f *fn) throughBox(x syntax.Expr) bool {
	for {
		if f.e.p.Narrowed(x) && f.e.boxed(f.e.p.TypeOf(x)) {
			return true
		}
		switch y := x.(type) {
		case *syntax.FieldRead:
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		default:
			return false
		}
	}
}

// settle stores each value that is not stable in a temporary.
func (f *fn) settle(xs []syntax.Expr, vs []string) {
	for i, v := range vs {
		if !f.stable(xs[i], v) {
			vs[i] = f.spillText(v)
		}
	}
}

// settleShared stores each value that can hold a block of a collection in a temporary, before a write takes that block.
func (f *fn) settleShared(xs []syntax.Expr, vs []string) {
	for i, v := range vs {
		if f.e.deep(f.e.p.TypeOf(xs[i])) && !f.stable(xs[i], v) {
			vs[i] = f.spillText(v)
		}
	}
}

// name returns a local, a member of an enum, a module constant, or a top-level function as a function value.
func (f *fn) name(x *syntax.Name) string {
	if x.Owner != nil {
		if en := f.e.enumOf(f.e.t.Type(x.Owner)); en != nil {
			return memberName(en.Module, en.Name, x.Name)
		}
		f.e.unsupported(x)
		return "nil"
	}
	if _, ok := f.local(x.Name); ok && x.Module == "" {
		if f.e.p.Given(x) {
			return localName(x.Name) + "." + identifierField
		}
		return f.payload(x, localName(x.Name))
	}
	var en *resolve.Entry
	if x.Module != "" {
		en = f.e.t.Lookup(x.Module, x.Name)
	} else {
		en = f.e.t.Scope(f.module, x.Name)
	}
	if en.Kind == resolve.ConstantKind {
		return constName(en.Module, en.Name)
	}
	return f.bound(en.Decl.(*syntax.Func), f.e.p.TypeOf(x).(*syntax.FuncType))
}

// bound returns a top-level function as a function value of type ft.
func (f *fn) bound(fn *syntax.Func, ft *syntax.FuncType) string {
	params := make([]string, len(ft.Params))
	args := []string{invocation}
	for i, p := range ft.Params {
		a := "a" + strconv.Itoa(i)
		params[i] = a + " " + f.e.goType(p)
		args = append(args, a)
	}
	var results []string
	for _, r := range ft.Results {
		results = append(results, f.e.goType(r))
	}
	return fmt.Sprintf("func(%s) (%s) {\nreturn %s(%s)\n}", strings.Join(params, ", "), strings.Join(append(results, "error"), ", "), f.e.funcName(fn), strings.Join(args, ", "))
}

// propagate writes the test after a fallible operation that leaves the routine with its failure.
func (f *fn) propagate(a attempt) {
	if a.fault != "" {
		f.line("if %s != rlr.NoFault {", a.fault)
		f.leave(fmt.Sprintf("rlr.Origin(%s, %s, %s)", a.fault, f.loc, f.raiser), nil)
		f.line("}")
	}
	if a.err != "" {
		f.line("if %s != nil {", a.err)
		f.leave(f.passOn(a.err, a.callee), a.callee)
		f.line("}")
	}
}

// multi evaluates a call of any arity and returns its results, leaving the routine on failure.
func (f *fn) multi(x syntax.Expr) []string {
	a := f.attempt(x, true)
	f.propagate(a)
	return a.results
}

// discard evaluates an expression statement, whose results are not read.
func (f *fn) discard(x syntax.Expr) {
	if s, ok := x.(*syntax.Send); ok {
		f.send(s)
		return
	}
	f.propagate(f.attempt(x, false))
}

// failure returns the Go error of an attempt.
func (f *fn) failure(a attempt) (string, *syntax.Func) {
	if a.fault == "" {
		return a.err, a.callee
	}
	if a.err == "" {
		a.err = f.temp()
		f.line("var %s error", a.err)
	}
	f.line("if %s != rlr.NoFault {", a.fault)
	f.line("%s = rlr.Origin(%s, %s, %s)", a.err, a.fault, f.loc, f.raiser)
	f.line("}")
	return a.err, a.callee
}

// attempt evaluates a fallible operation without testing its failure.
func (f *fn) attempt(x syntax.Expr, keep bool) attempt {
	switch x := x.(type) {
	case *syntax.Call:
		return f.call(x, keep)
	case *syntax.MethodCall:
		return f.methodCall(x, keep)
	case *syntax.ServiceCall:
		return f.serviceCall(x, keep)
	case *syntax.Create:
		return f.create(x, keep)
	case *syntax.Lookup:
		return f.lookup(x, keep)
	case *syntax.Publish:
		return f.publish(x)
	case *syntax.GetOrCreate:
		return f.getOrCreate(x, keep)
	case *syntax.QueryCall:
		return f.queryCall(x, keep)
	case *syntax.Wait:
		return f.waitSend(x.X.(*syntax.Send), keep)
	case *syntax.IndexRead:
		if check.Futures(f.e.p.TypeOf(x.X)) {
			return f.element(x)
		}
		vals := f.operands([]syntax.Expr{x.X, x.Index})
		fault := f.temp()
		vals[0], vals[1] = f.elements(x.X, vals[0]), f.widened(x, vals[1])
		if key := f.e.p.Operation(x).Bindings["K"]; key != nil {
			p := f.e.project(key, vals[1])
			f.line("%s := rlr.CheckKey(%s, %s)", fault, vals[0], p)
			return attempt{results: []string{f.e.entryValue(key, vals[0], p)}, fault: fault}
		}
		vals[1] = f.indexKey(x.Index, vals[1])
		if f.e.p.Retained(x) {
			return attempt{results: []string{vals[0] + "[" + vals[1] + "]"}}
		}
		f.line("%s := rlr.CheckIndex(%s, %s)", fault, vals[0], vals[1])
		return attempt{results: []string{vals[0] + "[" + vals[1] + "]"}, fault: fault}
	case *syntax.Slice:
		return f.slice(x, keep)
	case *syntax.Format:
		return f.format(x, keep)
	case *syntax.Prim:
		if op := f.arithmetic(x); op != nil {
			return f.builtin(op, x, x.Args, keep)
		}
		return attempt{results: []string{f.prim(x)}}
	default:
		panic(fmt.Sprintf("gen: unexpected fallible expression %T", x))
	}
}

// invoke writes a call of a routine with a uniform error result.
func (f *fn) invoke(call string, results int, site check.RaiseSet, callee *syntax.Func, keep bool) attempt {
	var a attempt
	a.callee = callee
	var left []string
	for range results {
		if keep {
			t := f.temp()
			a.results = append(a.results, t)
			left = append(left, t)
		} else {
			left = append(left, "_")
		}
	}
	if !site.Empty() {
		a.err = f.temp()
		left = append(left, a.err)
	} else {
		left = append(left, "_")
	}
	switch {
	case len(a.results) == 0 && a.err == "" && results == 0:
		f.line("%s", call)
	case len(a.results) == 0 && a.err == "":
		f.line("%s = %s", strings.Join(left, ", "), call)
	default:
		f.line("%s := %s", strings.Join(left, ", "), call)
	}
	return a
}

// call writes a call of a declared function, a function value, a type-level method, or a built-in.
func (f *fn) call(x *syntax.Call, keep bool) attempt {
	if op := f.e.p.StreamOperation(x); op != nil {
		return f.streamOperation(op, x, keep)
	}
	if c := f.e.p.Cancellation(x); c != nil {
		return f.cancel(c, x)
	}
	if op := f.e.p.Operation(x); op != nil {
		if len(x.Args) > 0 && check.Futures(f.e.p.TypeOf(x.Args[0].Value)) {
			if op.Row.Name == "append" {
				return f.appendFuture(x, op.Bindings["T"])
			}
			return attempt{results: []string{"int64(" + f.expr(x.Args[0].Value) + ".Len())"}}
		}
		return f.builtin(op, x, argValues(x.Args), keep)
	}
	results := len(f.e.p.Results(x))
	if fn := f.e.p.CalleeOf(x).Func(); fn != nil {
		if k := f.e.p.CalleeOf(x); k.Remote() {
			xs, vs := f.argList(x.Args, fn)
			a := f.direct(fn, x, xs, vs, f.e.p.Results(x), keep)
			a.callee = fn
			return a
		}
		args := f.args(x.Args, fn, false)
		return f.invoke(f.e.funcName(fn)+"("+args+")", results, f.e.p.Site(x), fn, keep)
	}
	ft := f.e.p.TypeOf(x.Callee).(*syntax.FuncType)
	vals := f.operands(append([]syntax.Expr{x.Callee}, argValues(x.Args)...))
	for i, a := range x.Args {
		vals[i+1] = f.e.convert(f.e.p.TypeOf(a.Value), ft.Params[i], f.copy(a.Value, vals[i+1]))
	}
	return f.invoke(vals[0]+"("+strings.Join(vals[1:], ", ")+")", results, f.e.p.Site(x), nil, keep)
}

// methodCall writes a call on a receiver as a struct method, a type-level method, or a built-in method.
func (f *fn) methodCall(x *syntax.MethodCall, keep bool) attempt {
	if op := f.e.p.Operation(x); op != nil {
		return f.builtin(op, x, append([]syntax.Expr{x.Receiver}, argValues(x.Args)...), keep)
	}
	if f.e.p.CalleeOf(x) == nil && check.Transition(x.Name) != 0 {
		return f.transition(x)
	}
	fn := f.e.p.CalleeOf(x).Func()
	if f.e.p.CalleeOf(x).Remote() {
		return f.entityCall(x, fn, keep)
	}
	results := len(f.e.p.Results(x))
	if f.e.t.Of(fn).Level == resolve.TypeLevel {
		args := f.args(x.Args, fn, false)
		return f.invoke(f.e.funcName(fn)+"("+args+")", results, f.e.p.Site(x), fn, keep)
	}
	if f.joined(x.Receiver) {
		recv := f.instance(x.Receiver)
		return f.invoke(recv+"."+f.e.funcName(fn)+"("+f.args(x.Args, fn, false)+")", results, f.e.p.Site(x), fn, keep)
	}
	if f.e.p.PlaceSelectors(x) != nil && !f.e.throughError(x.Receiver) {
		return f.placeCall(x, fn, keep)
	}
	recv, root := f.rooted(f.e.p.Mutator(fn), func() string { return f.receiver(x.Receiver) })
	args := f.args(x.Args, fn, f.throughBox(x.Receiver) || writes(recv))
	if root != "" {
		f.line("%s", root)
	}
	return f.invoke(recv+"."+f.e.funcName(fn)+"("+args+")", results, f.e.p.Site(x), fn, keep)
}

// placeCall writes a method call on an element or entry receiver as one operation.
func (f *fn) placeCall(x *syntax.MethodCall, fn *syntax.Func, keep bool) attempt {
	var checks []string
	recv, root := f.rooted(f.e.p.Mutator(fn), func() string { return f.place(x.Receiver, &checks) })
	copies := f.takeCopies()
	args := f.args(x.Args, fn, f.throughBox(x.Receiver) || writes(recv) || len(copies) > 0)
	a := attempt{callee: fn, fault: f.temp(), err: f.temp()}
	f.line("%s := %s", a.fault, checks[0])
	for _, c := range checks[1:] {
		f.line("if %s == rlr.NoFault {", a.fault)
		if line, ok := strings.CutPrefix(c, copyLine); ok {
			f.line("%s", line)
		} else {
			f.line("%s = %s", a.fault, c)
		}
		f.line("}")
	}
	var left []string
	for _, t := range f.e.p.Results(x) {
		if !keep {
			left = append(left, "_")
			continue
		}
		r := f.temp()
		f.line("var %s %s", r, f.e.goType(t))
		a.results = append(a.results, r)
		left = append(left, r)
	}
	f.line("var %s error", a.err)
	f.line("if %s == rlr.NoFault {", a.fault)
	f.owns(copies)
	if root != "" {
		f.line("%s", root)
	}
	f.line("%s = %s.%s(%s)", strings.Join(append(left, a.err), ", "), recv, f.e.funcName(fn), args)
	f.writeBack(copies)
	f.line("}")
	return a
}

// receiver returns the addressable Go place of a method receiver, which is a temporary for a path that is not a place.
func (f *fn) receiver(x syntax.Expr) string {
	switch x := x.(type) {
	case *syntax.Self:
		return "self"
	case *syntax.Name:
		if x.Owner == nil {
			return f.place(x, nil)
		}
	case *syntax.FieldRead:
		if f.isPlace(x) {
			return f.place(x, nil)
		}
	case *syntax.IndexRead:
		if !f.isPlace(x) {
			break
		}
		if _, dict := f.e.p.TypeOf(x.X).(*syntax.Dict); dict {
			f.e.internal(x, "a method call on a dictionary entry did not go through placeCall")
			return "_"
		}
		return f.place(x, nil)
	}
	v, _ := f.rooted(false, func() string { return f.expr(x) })
	t := f.temp()
	f.line("%s := %s", t, v)
	return t
}

func argValues(args []*syntax.Arg) []syntax.Expr {
	out := make([]syntax.Expr, len(args))
	for i, a := range args {
		out[i] = a.Value
	}
	return out
}

// args returns the Go argument list of a call of a declared routine.
func (f *fn) args(args []*syntax.Arg, fn *syntax.Func, settled bool) string {
	xs, vs := f.argList(args, fn)
	if settled {
		f.settle(xs, vs)
	}
	first := []string{invocation}
	if f.entity && f.e.p.Extends(fn) {
		first = append(first, transaction)
	}
	return strings.Join(append(first, vs...), ", ")
}

// argList returns the kernel arguments of a call of a declared routine and their converted Go values.
func (f *fn) argList(args []*syntax.Arg, fn *syntax.Func) ([]syntax.Expr, []string) {
	xs := argValues(args)
	out := make([]string, len(xs))
	passed := func(i int) bool { return f.entity && f.e.p.Participant(fn.Params[i]) }
	for i, x := range xs {
		switch {
		case !passed(i):
			out[i] = f.expr(x)
		case f.e.p.Instance(x):
			out[i] = f.instance(x)
		default:
			out[i] = f.instances(x)
		}
	}
	for i, x := range xs {
		if !passed(i) {
			out[i] = f.e.convert(f.e.p.TypeOf(x), f.e.t.Type(fn.Params[i].Type), f.copy(x, out[i]))
		}
	}
	return xs, out
}

// sentArgs returns what argList returns for a call that another goroutine executes.
func (f *fn) sentArgs(args []*syntax.Arg, fn *syntax.Func) ([]syntax.Expr, []string) {
	xs, out := f.argList(args, fn)
	for i, p := range fn.Params {
		if !f.entity || !f.e.p.Participant(p) {
			out[i] = f.e.share(f.e.t.Type(p.Type), out[i])
		}
	}
	return xs, out
}

// converted returns the Go expression of an argument of a built-in call after its recorded conversion.
func (e *emitter) converted(c check.Conversion, v string) string {
	switch c.Kind {
	case check.Widening:
		return e.convert(c.From, c.To, v)
	case check.KeyProjection:
		return e.project(c.To, e.convert(c.From, c.To, v))
	case check.Display:
		return e.display(c.From, v)
	case check.Address:
		return "&" + v
	}
	return v
}

// builtin writes a call of the rlr function of a built-in operation.
func (f *fn) builtin(op *check.Operation, at syntax.Expr, args []syntax.Expr, keep bool) attempt {
	row := op.Row
	name, extras := f.e.rowFunction(op)
	if name == "" {
		f.e.internal(at, fmt.Sprintf("the built-in %s has no function in rlr for these arguments", row.Name))
		return attempt{results: []string{"nil"}}
	}
	var goArgs []string
	if slices.Contains(row.Extra, builtin.Formatting) {
		goArgs = append(goArgs, strconv.Quote(f.module))
	}
	inPlace := row.InPlaceGo != "" && f.consumes(args[0])
	if inPlace {
		key := op.Bindings["K"]
		name, extras = row.InPlaceFunction(op.Variant, key != nil && f.e.projected(key))
	}
	var vals []string
	var copies []entryCopy
	switch {
	case inPlace:
		vals = make([]string, 1, len(args))
		vals[0], copies = f.consumed(args[0])
		vals = append(vals, f.operands(args[1:])...)
		for i, x := range args[1:] {
			if op.Stores(i+1) && f.reads(x) && f.e.modes.Of(x) != check.Consume {
				vals[i+1] = f.e.clone(f.e.p.TypeOf(x), vals[i+1])
			}
		}
		f.settleShared(args[1:], vals[1:])
	case len(args) > 0 && op.Arguments[0].Kind == check.Address && f.isPlace(args[0]) && selects(args[0]):
		var recv string
		recv, copies = f.written(args[0])
		vals = append([]string{recv}, f.operands(args[1:])...)
	default:
		vals = f.operands(args)
	}
	for i, v := range vals {
		if inPlace && i == 0 {
			goArgs = append(goArgs, f.e.taken(f.e.p.TypeOf(args[0]), v))
			continue
		}
		c := op.Arguments[i]
		switch {
		case row.Name == "r::report" && f.relayed[v] != "":
			v = f.relayed[v]
		case c.Kind == check.Address && !isTemp(v) && (!isPlace(args[i]) || f.e.throughError(args[i])):
			v = f.e.converted(c, f.spillText(v))
		default:
			v = f.e.converted(c, v)
		}
		if collection(op.Input(i)) && c.Kind != check.Display {
			v = f.elements(args[i], v)
		}
		goArgs = append(goArgs, v)
	}
	for _, x := range extras {
		switch x {
		case builtin.Projection:
			goArgs = append(goArgs, f.e.projectFn(op.Bindings["K"]))
		case builtin.Clone:
			if inPlace && op.Stores(len(args)-1) {
				goArgs = append(goArgs, "nil")
			} else {
				goArgs = append(goArgs, f.e.copier(op))
			}
		case builtin.Equal:
			goArgs = append(goArgs, f.e.equalFn(op.Bindings["T"]))
		case builtin.Less:
			goArgs = append(goArgs, f.e.lessFn(op.Bindings["T"]))
		case builtin.Caller:
			goArgs = append(goArgs, invocation)
		case builtin.Formatting:
		default:
			panic(fmt.Sprintf("gen: unexpected extra parameter %d of %s", x, row.Name))
		}
	}
	f.owns(copies)
	call := "rlr." + name + "(" + strings.Join(goArgs, ", ") + ")"
	if f.e.unboxed(op) {
		call = "rlr.BoxOption(" + call + ")"
	}
	extends := inPlace && row.Name == "append"
	if extends {
		call = vals[0] + ".Append(" + goArgs[1] + ", " + f.e.elementCopy(f.e.p.TypeOf(args[0])) + ")"
	}
	a := f.rlrCall(call, row, keep, f.e.p.Retained(at))
	switch {
	case extends:
	case inPlace:
		f.reuse(a, vals[0])
	default:
		f.wrap(a, row)
	}
	f.writeBack(copies)
	return a
}

// consumes reports whether an operand gives its storage to its receiver.
func (f *fn) consumes(x syntax.Expr) bool {
	if f.e.modes.Of(x) != check.Consume {
		return false
	}
	return !isPlace(x) || f.isPlace(x) && f.e.stored(x)
}

// consumed returns the variable or place of a collection whose storage a built-in reuses.
func (f *fn) consumed(x syntax.Expr) (string, []entryCopy) {
	if isPlace(x) {
		return f.written(x)
	}
	return f.temporary(f.expr(x)), nil
}

// moves reports whether an operand gives away storage that it reaches through an element, an entry, or a box.
func (f *fn) moves(x syntax.Expr) bool {
	return f.e.modes.Of(x) == check.Consume && f.isPlace(x) && (selects(x) || f.throughBox(x))
}

// moved returns the value of an operand that moves reports, after its path leaves the storage that other values share.
func (f *fn) moved(x syntax.Expr) string {
	place, copies := f.written(x)
	f.owns(copies)
	v := f.spillText(place)
	f.writeBack(copies)
	return v
}

// written returns the place of an operand that a built-in changes and the entry copies that the place needs.
func (f *fn) written(x syntax.Expr) (string, []entryCopy) {
	outer := f.takeCopies()
	place, _ := f.rooted(true, func() string { return f.place(x, nil) })
	copies := f.takeCopies()
	f.copies = outer
	return place, copies
}

// reuse gives the result of a built-in that reused the storage of a collection the count of that collection.
func (f *fn) reuse(a attempt, v string) {
	if len(a.results) == 0 {
		return
	}
	a.results[0] = f.spillText(v + ".With(" + f.temporary(a.results[0]) + ")")
}

// wrap puts each result of a built-in that is a Go slice or a Go map in a collection.
func (f *fn) wrap(a attempt, row *builtin.Row) {
	for i, result := range a.results {
		if t := row.Results[i]; collection(t) {
			a.results[i] = constructor(t) + "(" + result + ")"
			if isTemp(result) {
				a.results[i] = f.spillText(a.results[i])
			}
		}
	}
}

// constructor returns the Go function that makes the value of a collection type from its Go slice or Go map.
func constructor(t syntax.Type) string {
	if _, dict := t.(*syntax.Dict); dict {
		return "rlr.NewDict"
	}
	return "rlr.NewArray"
}

// collection reports whether a type of a signature is an array or a dictionary.
func collection(t syntax.Type) bool {
	switch t.(type) {
	case *syntax.Array, *syntax.Dict:
		return true
	}
	return false
}

// selects reports whether a path selects an element or an entry.
func selects(x syntax.Expr) bool {
	for {
		switch y := x.(type) {
		case *syntax.FieldRead:
			x = y.X
		case *syntax.IndexRead:
			return true
		default:
			return false
		}
	}
}

// writes reports whether the Go text of a place gives a collection on its path a block of its own.
func writes(place string) bool { return strings.Contains(place, ".Own(") }

// stored reports whether every field that a path selects is a field of a struct of the program.
func (e *emitter) stored(x syntax.Expr) bool {
	for {
		switch y := x.(type) {
		case *syntax.FieldRead:
			if e.structOf(e.p.TypeOf(y.X)) == nil {
				return false
			}
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		default:
			return true
		}
	}
}

// isPlace reports whether a path starts at a variable, self, or a joined instance and selects no field of an error.
func (f *fn) isPlace(x syntax.Expr) bool {
	if f.e.throughError(x) {
		return false
	}
	for {
		switch y := x.(type) {
		case *syntax.Name:
			return y.Owner == nil
		case *syntax.Self:
			return true
		case *syntax.FieldRead:
			if f.joined(y.X) {
				return true
			}
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		default:
			return false
		}
	}
}

// throughError reports whether a path selects a field of an error, which is a value and not a place.
func (e *emitter) throughError(x syntax.Expr) bool {
	for {
		switch y := x.(type) {
		case *syntax.FieldRead:
			if isError(e.p.TypeOf(y.X)) {
				return true
			}
			x = y.X
		case *syntax.IndexRead:
			x = y.X
		default:
			return false
		}
	}
}

// copier returns the copy function that an rlr function of a built-in operation takes for its elements.
func (e *emitter) copier(op *check.Operation) string {
	if op.Variant == builtin.BlockCopy {
		return "nil"
	}
	return e.cloneFn(op.Element())
}

// rowFunction returns the rlr function of the variant of a built-in operation with its extra parameters.
func (e *emitter) rowFunction(op *check.Operation) (string, []builtin.Extra) {
	row := op.Row
	name, extras := row.Function(op.Variant)
	_, nullable := op.Element().(*syntax.Nullable)
	flat := nullable && row.FlatGo != ""
	if flat {
		name = row.FlatGo
	}
	if key := op.Bindings["K"]; name != "" && key != nil && e.projected(key) {
		name, extras = row.KeyedGo, row.KeyedExtra
		if flat {
			name = row.FlatKeyedGo
		}
	}
	return name, extras
}

// unboxed reports whether the rlr function of a built-in returns an rlr.Option that the code holds as an rlr.Box.
func (e *emitter) unboxed(op *check.Operation) bool {
	if len(op.Row.Results) != 1 {
		return false
	}
	n, nullable := op.Row.Results[0].(*syntax.Nullable)
	if !nullable {
		return false
	}
	letter, isLetter := builtin.Letter(n.Elem)
	return isLetter && op.Bindings[letter] != nil && e.boxed(op.Bindings[letter])
}

// isPlace reports whether an expression reads a place, whose Go expression has an address.
func isPlace(x syntax.Expr) bool {
	switch x.(type) {
	case *syntax.Name, *syntax.Self, *syntax.FieldRead, *syntax.IndexRead:
		return true
	}
	return false
}

// rlrCall writes the call of a row's rlr function by the results the row has.
func (f *fn) rlrCall(call string, row *builtin.Row, keep, retained bool) attempt {
	var a attempt
	var left []string
	for range row.Results {
		if keep {
			t := f.temp()
			a.results = append(a.results, t)
			left = append(left, t)
		} else {
			left = append(left, "_")
		}
	}
	switch {
	case len(row.Faults) > 0 && retained:
		f.line("%s := %s", strings.Join(append(left, "_"), ", "), call)
	case len(row.Faults) > 0:
		a.fault = f.temp()
		f.line("%s := %s", strings.Join(append(left, a.fault), ", "), call)
	case keep && len(left) == 1 && !row.Standalone:
		a.results = []string{call}
	case len(left) == 0:
		f.line("%s", call)
	case keep:
		f.line("%s := %s", strings.Join(left, ", "), call)
	default:
		f.line("%s = %s", strings.Join(left, ", "), call)
	}
	return a
}

// slice writes a slice through the rlr function of its row.
func (f *fn) slice(x *syntax.Slice, keep bool) attempt {
	op := f.e.p.Operation(x)
	parts := []syntax.Expr{x.X}
	for _, b := range []syntax.Expr{x.Lo, x.Hi} {
		if b != nil {
			parts = append(parts, b)
		}
	}
	inPlace := op.Row.InPlaceGo != "" && f.consumes(x.X)
	var vals []string
	var copies []entryCopy
	var held, whole string
	if inPlace {
		held, copies = f.consumed(x.X)
		vals = append([]string{f.e.taken(f.e.p.TypeOf(x.X), held)}, f.operands(parts[1:])...)
		whole = items(held)
	} else {
		vals = f.operands(parts)
		if collection(op.Input(0)) {
			vals[0] = items(vals[0])
		}
		whole = vals[0]
	}
	for i := range vals {
		vals[i] = f.e.converted(op.Arguments[i], vals[i])
	}
	lo, hi := "int64(0)", "int64(len("+whole+"))"
	rest := vals[1:]
	if x.Lo != nil {
		lo, rest = rest[0], rest[1:]
	}
	if x.Hi != nil {
		hi = rest[0]
	}
	args := []string{vals[0], lo, hi}
	name, extras := op.Row.Function(op.Variant)
	if inPlace {
		name, extras = op.Row.InPlaceFunction(op.Variant, false)
	}
	if slices.Contains(extras, builtin.Clone) {
		args = append(args, f.e.cloneFn(op.Element()))
	}
	f.owns(copies)
	a := f.rlrCall("rlr."+name+"("+strings.Join(args, ", ")+")", op.Row, keep, f.e.p.Retained(x))
	if inPlace {
		f.reuse(a, held)
	} else {
		f.wrap(a, op.Row)
	}
	f.writeBack(copies)
	return a
}

// format writes a formatted string through the rlr function of its row, with each slot as its display value.
func (f *fn) format(x *syntax.Format, keep bool) attempt {
	op := f.e.p.Operation(x)
	var slots []syntax.Expr
	for _, p := range x.Parts {
		if p.Slot != nil {
			slots = append(slots, p.Slot)
		}
	}
	vals := f.operands(slots)
	parts := []string{strconv.Quote(f.module)}
	i := 0
	for _, p := range x.Parts {
		if p.Slot == nil {
			parts = append(parts, strconv.Quote(p.Text))
			continue
		}
		parts = append(parts, f.e.converted(op.Arguments[i], vals[i]))
		i++
	}
	return f.rlrCall("rlr."+op.Row.Go+"("+strings.Join(parts, ", ")+")", op.Row, keep, false)
}

// arithmetic returns the operation of an operator whose rlr function computes its value, or nil.
func (f *fn) arithmetic(x *syntax.Prim) *check.Operation {
	op := f.e.p.Operation(x)
	if op == nil || op.Row.Go == "" {
		return nil
	}
	switch x.Op {
	case "<", ">", "<=", ">=", "==", "!=":
		return nil
	}
	return op
}

// prim writes an operator: through the rlr function of its row where it has one, as the Go operator otherwise.
func (f *fn) prim(x *syntax.Prim) string {
	if x.Op == "-" && len(x.Args) == 1 {
		if _, ok := x.Args[0].(*syntax.Lit); ok {
			return f.e.literal(x, f.e.p.TypeOf(x))
		}
	}
	if op := f.arithmetic(x); op != nil {
		a := f.builtin(op, x, x.Args, true)
		f.propagate(a)
		return a.results[0]
	}
	if test, ok := f.presenceTest(x); ok {
		return test
	}
	op := f.e.p.Operation(x)
	if op == nil {
		return strconv.FormatBool(x.Op == "==")
	}
	vals := f.operands(x.Args)
	for i := range vals {
		vals[i] = f.e.converted(op.Arguments[i], vals[i])
	}
	if op.Row.Go != "" {
		for i := range vals {
			if collection(op.Input(i)) {
				vals[i] = items(vals[i])
			}
		}
		call := "rlr." + op.Row.Go + "(" + strings.Join(vals, ", ") + ")"
		switch x.Op {
		case "<", ">", "<=", ">=":
			return "(" + call + " " + x.Op + " 0)"
		case "!=":
			return "!" + call
		}
		return call
	}
	switch {
	case len(vals) == 1 && x.Op == "not":
		return "!" + vals[0]
	case len(vals) == 1:
		return "(" + x.Op + vals[0] + ")"
	case x.Op == "==":
		return "(" + f.e.equal(op.Bindings["T"], vals[0], vals[1]) + ")"
	case x.Op == "!=":
		return "!(" + f.e.equal(op.Bindings["T"], vals[0], vals[1]) + ")"
	}
	return "(" + vals[0] + " " + x.Op + " " + vals[1] + ")"
}

// presenceTest writes the comparison of a nullable with the literal none as the presence flag of the nullable.
func (f *fn) presenceTest(x *syntax.Prim) (string, bool) {
	if len(x.Args) != 2 || x.Op != "==" && x.Op != "!=" {
		return "", false
	}
	for i, a := range x.Args {
		if _, ok := f.e.p.TypeOf(a).(*syntax.Nullable); ok && isNoneLit(x.Args[1-i]) {
			v := f.expr(a)
			if x.Op == "==" {
				return v + ".IsNone()", true
			}
			return v + ".IsSome()", true
		}
	}
	return "", false
}

// isNoneLit reports whether an expression is the literal none.
func isNoneLit(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	return ok && lit.Kind == syntax.KwNone
}

// logical writes and and or, evaluating the right operand only when the left one does not decide the result.
func (f *fn) logical(x *syntax.Logical) string {
	left := f.expr(x.Left)
	var right string
	pre := f.capture(func() { right = f.expr(x.Right) })
	op, test := "&&", ""
	if x.Op == "or" {
		op, test = "||", "!"
	}
	if pre == "" {
		return "(" + left + " " + op + " " + right + ")"
	}
	t := f.temp()
	f.line("%s := %s", t, left)
	f.line("if %s%s {", test, t)
	f.out.WriteString(pre)
	f.line("%s = %s", t, right)
	f.line("}")
	return t
}

// construct writes a struct value or an error value from its arguments in field order, where a catalog error.
func (f *fn) construct(x *syntax.Construct) string {
	t := f.e.p.TypeOf(x)
	en := f.e.entry(t)
	if en == nil {
		if n, ok := t.(*syntax.Named); ok && n.Module == "" && len(x.Args) == 0 && len(builtin.Lookup(builtin.ErrorRow, n.Name)) > 0 {
			return "rlr.NewError(" + f.e.errorID(t) + ", nil)"
		}
		f.e.internal(x, "the construction has no declared struct or error type")
		return "nil"
	}
	fields := resolve.FieldsOf(en.Decl)
	types := make([]syntax.Type, len(x.Args))
	names := make([]string, len(x.Args))
	for i, a := range x.Args {
		name := a.Name
		if name == "" {
			name = fields[i].Name
		}
		for _, fd := range fields {
			if fd.Name == name {
				types[i] = f.e.t.Type(fd.Type)
			}
		}
		names[i] = name
	}
	vals := f.values(argValues(x.Args), types)
	var inits []string
	for i, v := range vals {
		inits = append(inits, fieldName(names[i])+": "+v)
	}
	value := typeName(en.Module, en.Name) + "{" + strings.Join(inits, ", ") + "}"
	if en.Kind != resolve.ErrorKind {
		return value
	}
	if len(fields) == 0 {
		value = "nil"
	}
	return "rlr.NewError(" + f.e.errorID(t) + ", " + value + ")"
}

// dict writes a dictionary literal as a map filled entry by entry in order.
func (f *fn) dict(x *syntax.DictLit) string {
	t := f.e.p.TypeOf(x).(*syntax.Dict)
	if futureOf(t.Value) != nil {
		return f.futureDict(x, t)
	}
	var xs []syntax.Expr
	var types []syntax.Type
	for _, en := range x.Entries {
		xs = append(xs, en.Key, en.Value)
		types = append(types, t.Key, t.Value)
	}
	vals := f.values(xs, types)
	m := f.temp()
	f.line("%s := make(%s, %d)", m, f.e.mapType(t), len(x.Entries))
	for i := 0; i < len(vals); i += 2 {
		p := f.e.project(t.Key, vals[i])
		f.line("%s[%s] = %s", m, p, f.e.entryOf(t, m, p, vals[i], vals[i+1]))
	}
	return "rlr.NewDict(" + m + ")"
}

var errorMembers = map[string]string{
	"Error!.history": "rlr.NewArray(rlr.History(%s))", "ErrorStep.typ": "%s.Type()", "ErrorStep.location": "%s.Location()",
	"ErrorStep.fieldVals": "rlr.NewArray(%s.FieldVals())", "ErrorType.module": "%s.Module", "ErrorType.name": "%s.Name",
	"ErrorType.fields": "rlr.NewArray(%s.Fields)", "ErrorField.name": "%s.Name", "ErrorField.typeName": "%s.TypeName",
	"ErrorLocation.revision": "%s.Revision", "ErrorLocation.module": "%s.Module",
	"ErrorLocation.typeName": "%s.TypeName", "ErrorLocation.function": "%s.Function",
}

// field writes the read of a field or of a built-in member.
func (f *fn) field(x *syntax.FieldRead) string {
	t := f.e.p.TypeOf(x.X)
	if en := f.e.entityOf(t); en != nil && f.e.p.Instance(x.X) {
		if !f.e.entityField(t, x.Name) {
			return f.expr(x.X)
		}
		return f.instance(x.X) + "." + fieldName(x.Name)
	}
	v := f.expr(x.X)
	if en := f.e.entry(t); en != nil && en.Kind == resolve.ErrorKind {
		for _, fd := range resolve.FieldsOf(en.Decl) {
			if fd.Name == x.Name {
				return "rlr.Payload(" + v + ").(" + typeName(en.Module, en.Name) + ")." + fieldName(x.Name)
			}
		}
	}
	if f.e.structOf(t) != nil {
		return v + "." + fieldName(x.Name)
	}
	if en := f.e.entityOf(t); en != nil {
		declared := false
		for _, fd := range resolve.FieldsOf(en.Decl) {
			declared = declared || fd.Name == x.Name
		}
		if !declared && x.Name == identifier {
			return v
		}
	}
	owner := builtinName(t)
	if isError(t) {
		owner = "Error!"
	}
	if form, ok := errorMembers[owner+"."+x.Name]; ok {
		return fmt.Sprintf(form, v)
	}
	f.e.unsupported(x)
	return "nil"
}

// operands evaluates sibling expressions in order and writes the statements of each at its place.
func (f *fn) operands(xs []syntax.Expr) []string {
	out := make([]string, len(xs))
	for i, x := range xs {
		out[i] = f.expr(x)
	}
	return out
}

// stable reports whether the value of a Go expression cannot change before it is used.
func (f *fn) stable(x syntax.Expr, v string) bool {
	if isTemp(v) {
		return true
	}
	switch x := x.(type) {
	case *syntax.Lit, *syntax.Endpoint:
		return true
	case *syntax.Prim:
		_, lit := x.Args[0].(*syntax.Lit)
		return x.Op == "-" && len(x.Args) == 1 && lit
	case *syntax.Name:
		t, ok := f.local(x.Name)
		_, scalar := scalars[builtinName(t)]
		return ok && scalar
	}
	return false
}

// stableExpr returns a Go expression of a value that is read more than once, in a temporary unless it is stable.
func (f *fn) stableExpr(x syntax.Expr) string {
	v := f.expr(x)
	if f.stable(x, v) {
		return v
	}
	return f.spillText(v)
}

// widened returns the Go expression of an index or key operand under the type that its container requires.
func (f *fn) widened(x *syntax.IndexRead, v string) string {
	c := f.e.p.Operation(x).Arguments[1]
	return f.e.convert(c.From, c.To, v)
}

// indexKey returns the Go text of an array index, stored in a temporary when the index is a literal.
func (f *fn) indexKey(x syntax.Expr, v string) string {
	if literalIndex(x) {
		return f.spillText(v)
	}
	return v
}

// literalIndex reports whether an index expression is a literal or a negated literal.
func literalIndex(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Lit:
		return true
	case *syntax.Prim:
		if x.Op != "-" || len(x.Args) != 1 {
			return false
		}
		_, lit := x.Args[0].(*syntax.Lit)
		return lit
	}
	return false
}

// spillText stores a Go expression in a temporary and returns the temporary.
func (f *fn) spillText(v string) string {
	t := f.temp()
	f.line("%s := %s", t, v)
	return t
}

// temporary returns a Go expression that is a temporary as it is and stores any other in one.
func (f *fn) temporary(v string) string {
	if isTemp(v) {
		return v
	}
	return f.spillText(v)
}

func isTemp(v string) bool {
	if len(v) < 2 || v[0] != 't' {
		return false
	}
	_, err := strconv.Atoi(v[1:])
	return err == nil
}

// copy returns an independent copy of a value that reads a place or a constant when the mode of the operand is a copy.
func (f *fn) copy(x syntax.Expr, v string) string {
	switch {
	case !f.reads(x):
		return v
	case f.e.modes.Of(x) == check.Copy:
		return f.e.clone(f.e.p.TypeOf(x), v)
	case f.e.modes.Of(x) == check.Consume && ofSelf(x):
		return f.e.passed(&moving, f.e.p.TypeOf(x), v)
	}
	return v
}

// ofSelf reports whether a place lies in the receiver, which a loop of a caller can hold.
func ofSelf(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Self:
		return true
	case *syntax.FieldRead:
		return ofSelf(x.X)
	case *syntax.IndexRead:
		return ofSelf(x.X)
	}
	return false
}

// reads reports whether an expression reads a place or a constant, so that its value has another holder.
func (f *fn) reads(x syntax.Expr) bool {
	switch x := x.(type) {
	case *syntax.Name:
		_, ok := f.local(x.Name)
		return ok || f.e.p.Collection(x)
	case *syntax.Self, *syntax.FieldRead, *syntax.IndexRead:
		return true
	case *syntax.Wait:
		_, sent := x.X.(*syntax.Send)
		return !sent
	}
	return false
}
