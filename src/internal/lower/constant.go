// This file is the constants and defaults family of the Rewrites table.
package lower

import (
	"fmt"
	"slices"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// constant substitutes the literal of an expression that is a constant expression with a scalar value.
func (l *lowerer) constant(x syntax.Expr, want syntax.Type) (syntax.Expr, bool) {
	v := l.p.Constant(x)
	if v == nil && numeric(x) {
		v = x
	}
	if v == nil {
		return nil, false
	}
	o := x.Where()
	value := l.literal(v, o)
	if t := l.p.TypeOf(x); want == nil && (retyped(l.under(t)) || l.p.Wide(x) || needsContext(v) || fixedBytes(t)) {
		return l.typed(value, t), true
	}
	return value, true
}

// typed stores a literal in a declared temporary, which gives the literal its type, and returns the temporary.
func (l *lowerer) typed(value syntax.Expr, t syntax.Type) syntax.Expr {
	o := value.Where()
	tmp := l.fresh("c")
	l.hoist(&syntax.VarDecl{Origin: o, Targets: []*syntax.VarTarget{{Origin: o, Type: l.written(t, o), Name: tmp}}, Values: []syntax.Expr{value}})
	l.declare(tmp, t)
	return name(o, tmp)
}

// beside returns, for each operand of an operation, the type that the operands beside it give its literal.
func (l *lowerer) beside(xs []syntax.Expr, linked func(i, j int) bool) []syntax.Type {
	wants := make([]syntax.Type, len(xs))
	for i, x := range xs {
		t := l.p.TypeOf(x)
		if t == nil || l.p.Wide(x) || !numeric(x) && !(l.p.Constant(x) != nil && integer(l.under(t))) {
			continue
		}
		for j, y := range xs {
			if i != j && (linked == nil || linked(i, j)) && !l.scalar(y) && holds(l.p.TypeOf(y), t) {
				wants[i] = t
			}
		}
	}
	return wants
}

// given returns, for each operand of a built-in, the type that the call gives its literal.
func (l *lowerer) given(xs []syntax.Expr, row *builtin.Row) []syntax.Type {
	if slices.Contains(row.Extra, builtin.Formatting) {
		wants := make([]syntax.Type, len(xs))
		for i, x := range xs {
			if t := l.p.TypeOf(x); integer(l.under(t)) {
				wants[i] = t
			}
		}
		return wants
	}
	input := func(i int) syntax.Type { return row.Inputs[min(i, len(row.Inputs)-1)] }
	wants := l.beside(xs, func(i, j int) bool { return linked(input(i), input(j)) })
	if len(builtin.Lookup(row.Form, row.Name)) == 1 {
		for i := range xs {
			if t := input(i); len(letters(t)) == 0 {
				wants[i] = t
			}
		}
	}
	return wants
}

// integer reports whether a type is a built-in integer type or Byte.
func integer(t syntax.Type) bool {
	n, ok := t.(*syntax.Named)
	return ok && n.Module == "" && slices.Contains([]string{"Int8", "Int16", "Int32", "Int", "Int64", "Byte"}, n.Name)
}

// linked reports whether two parameter types of a built-in are one type or hold one letter.
func linked(a, b syntax.Type) bool {
	return check.Same(a, b) || slices.ContainsFunc(letters(a), func(letter string) bool { return slices.Contains(letters(b), letter) })
}

// letters returns the letters that a parameter type of a built-in holds.
func letters(t syntax.Type) []string {
	var out []string
	syntax.Inspect(t, func(n syntax.Node) bool {
		if t, ok := n.(syntax.Type); ok {
			if letter, ok := builtin.Letter(t); ok {
				out = append(out, letter)
			}
		}
		return true
	})
	return out
}

// scalar reports whether an expression is a numeric literal or a constant expression with a scalar value.
func (l *lowerer) scalar(x syntax.Expr) bool { return numeric(x) || l.p.Constant(x) != nil }

// numeric reports whether an expression is a numeric literal.
func numeric(x syntax.Expr) bool {
	lit, ok := x.(*syntax.Lit)
	return ok && (lit.Kind == syntax.IntLit || lit.Kind == syntax.FloatLit)
}

// holds reports whether a type is another type or holds it as an element, key, value, or payload.
func holds(t, part syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.Array:
		return holds(t.Elem, part)
	case *syntax.Dict:
		return holds(t.Key, part) || holds(t.Value, part)
	case *syntax.Nullable:
		return holds(t.Elem, part)
	}
	return t != nil && check.Same(t, part)
}

// initializer lowers the initializer of a constant whose value is a collection.
func (l *lowerer) initializer(x syntax.Expr, t syntax.Type, k *check.Constant) syntax.Expr {
	pre, v := l.sub(func() syntax.Expr { return l.expr(x, t) })
	if len(pre) > 0 {
		return l.literal(k.Literal(), x.Where())
	}
	return v
}

// moduleConstant lowers a module constant whose value is a collection, and returns nil for a scalar one.
func (l *lowerer) moduleConstant(d *syntax.Const) *syntax.Const {
	if !l.p.Collection(d.Value) {
		return nil
	}
	l.names = map[string]bool{}
	l.stopped = false
	l.scope = newScope(nil)
	l.results = nil
	v := l.initializer(d.Value, l.p.Table.Type(d.Type), l.p.Value(d))
	return &syntax.Const{Origin: d.Origin, Type: l.erase(d.Type), Name: d.Name, Value: v}
}

// constDecl lowers a local constant whose value is a collection, and lowers a scalar constant to nothing.
func (l *lowerer) constDecl(s *syntax.ConstDecl) []syntax.Stmt {
	k := l.p.Value(s)
	if k == nil || !k.Collection() {
		return nil
	}
	t := l.p.LocalType(s)
	v := l.initializer(s.Value, t, k)
	l.declare(s.Name, t)
	return []syntax.Stmt{&syntax.ConstDecl{Origin: s.Origin, Type: l.erase(s.Type), Name: s.Name, Value: v}}
}

// constants lowers a declaration of several local constants to the declaration of those whose value is a collection.
func (l *lowerer) constants(s *syntax.VarDecl) []syntax.Stmt {
	var targets []*syntax.VarTarget
	var values []syntax.Expr
	for i, t := range s.Targets {
		k := l.p.Value(t)
		if k == nil || !k.Collection() {
			continue
		}
		if len(s.Values) != len(s.Targets) {
			panic(fmt.Sprintf("lower: the constant %s is a collection among the results of one call", t.Name))
		}
		targets = append(targets, &syntax.VarTarget{Origin: t.Origin, Type: l.erase(t.Type), Name: t.Name, Implied: t.Implied})
		values = append(values, l.initializer(s.Values[i], l.p.LocalType(t), k))
		l.declare(t.Name, l.p.LocalType(t))
	}
	if len(targets) == 0 {
		return nil
	}
	if len(targets) == 1 {
		return []syntax.Stmt{&syntax.ConstDecl{Origin: s.Origin, Type: targets[0].Type, Name: targets[0].Name, Value: values[0]}}
	}
	return []syntax.Stmt{&syntax.VarDecl{Origin: s.Origin, Targets: targets, Values: values}}
}

// needsContext reports whether an evaluated value is or holds a none or an empty collection literal.
func needsContext(v syntax.Expr) bool {
	found := false
	syntax.Inspect(v, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.Lit:
			found = found || n.Kind == syntax.KwNone
		case *syntax.ArrayLit:
			found = found || len(n.Elems) == 0
		case *syntax.DictLit:
			found = found || len(n.Entries) == 0
		}
		_, construct := n.(*syntax.Construct)
		return !found && !construct
	})
	return found
}

// literal returns an evaluated value at an origin.
func (l *lowerer) literal(v syntax.Expr, o syntax.Origin) syntax.Expr {
	return rebuild(reorigin(v, o), func(x syntax.Expr) (syntax.Expr, bool) {
		switch x := x.(type) {
		case *syntax.Name:
			if x.Owner != nil {
				return &syntax.Name{Origin: o, Owner: l.written(x.Owner, o), Name: x.Name}, true
			}
		case *syntax.Construct:
			var args []*syntax.Arg
			for _, a := range x.Args {
				args = append(args, &syntax.Arg{Origin: o, Name: a.Name, Value: l.literal(a.Value, o)})
			}
			return &syntax.Construct{Origin: o, Type: l.written(x.Type, o), Args: args}, true
		}
		return nil, false
	}, nil)
}

// fieldsOf returns the fields of the struct or error type that a canonical type denotes.
func (l *lowerer) fieldsOf(t syntax.Type) []*syntax.Field {
	if n, ok := t.(*syntax.Named); ok {
		if e := l.p.Table.Lookup(n.Module, n.Name); e != nil && e.Decl != nil {
			return resolve.FieldsOf(e.Decl)
		}
	}
	return nil
}

// slot is one parameter or field as an argument list fills it.
type slot struct {
	name     string
	defaults syntax.Node
}

// paramSlots returns the slots of the parameters of a routine.
func paramSlots(params []*syntax.Param) []slot {
	out := make([]slot, len(params))
	for i, p := range params {
		out[i] = slot{name: p.Name}
		if p.Default != nil {
			out[i].defaults = p
		}
	}
	return out
}

// fieldSlots returns the slots of the fields of a struct or error type.
func fieldSlots(fields []*syntax.Field) []slot {
	out := make([]slot, len(fields))
	for i, f := range fields {
		out[i] = slot{name: f.Name}
		if f.Default != nil {
			out[i].defaults = f
		}
	}
	return out
}

// index returns the slot that each argument fills, or -1 for an argument beyond the slots.
func index(args []*syntax.Arg, slots []slot) []int {
	out := make([]int, len(args))
	for i, a := range args {
		out[i] = -1
		for j, s := range slots {
			if (a.Name == "" && j == i) || (a.Name != "" && s.name == a.Name) {
				out[i] = j
			}
		}
	}
	return out
}

// order places lowered arguments in the order of their slots, with the default of each slot left out in its place.
func (l *lowerer) order(o syntax.Origin, args []*syntax.Arg, sources []syntax.Expr, slots []slot, named bool) []*syntax.Arg {
	at := index(args, slots)
	if !slices.IsSorted(at) && sources != nil {
		values := make([]syntax.Expr, len(args))
		for i, a := range args {
			values[i] = a.Value
		}
		values = l.temporaries(sources, values, isRead)
		moved := make([]*syntax.Arg, len(args))
		for i, a := range args {
			moved[i] = &syntax.Arg{Origin: a.Origin, Name: a.Name, Value: values[i]}
		}
		args = moved
	}
	var out []*syntax.Arg
	for j, s := range slots {
		k := slices.Index(at, j)
		var arg *syntax.Arg
		switch {
		case k >= 0:
			arg = &syntax.Arg{Origin: args[k].Origin, Value: args[k].Value}
		case s.defaults != nil:
			v := l.p.Default(s.defaults)
			if v == nil {
				panic(fmt.Sprintf("lower: the default of %s has no value", s.name))
			}
			arg = &syntax.Arg{Origin: o, Value: l.literal(v, o)}
		default:
			continue
		}
		if named {
			arg.Name = s.name
		}
		out = append(out, arg)
	}
	for k, j := range at {
		if j < 0 {
			out = append(out, args[k])
		}
	}
	return out
}

// rowParams returns the parameters of a built-in by the names its row gives them, or nil when the row names none.
func rowParams(row *builtin.Row) []*syntax.Param {
	var out []*syntax.Param
	for _, n := range row.Names {
		out = append(out, &syntax.Param{Name: n})
	}
	return out
}

// retyped reports whether a type is one whose literal takes another type outside a typed position.
func retyped(t syntax.Type) bool {
	switch t := t.(type) {
	case *syntax.Array:
		return retyped(t.Elem)
	case *syntax.Dict:
		return retyped(t.Key) || retyped(t.Value)
	case *syntax.Nullable:
		return retyped(t.Elem)
	}
	n, ok := t.(*syntax.Named)
	return ok && n.Module == "" && slices.Contains([]string{"Decimal", "BitSet", "Int8", "Int16", "Int32", "Byte"}, n.Name)
}

// fixedBytes reports whether an array type has fixed byte arrays as its elements at some depth, or is one.
func fixedBytes(t syntax.Type) bool {
	a, ok := t.(*syntax.Array)
	if !ok {
		return false
	}
	if n, ok := a.Elem.(*syntax.Named); ok && n.Module == "" && n.Name == "Byte" {
		return a.Length != nil
	}
	return fixedBytes(a.Elem)
}

// call lowers a call, where the caller supplies the evaluated default of every parameter it leaves out.
func (l *lowerer) call(x *syntax.Call, want syntax.Type) syntax.Expr {
	var params []*syntax.Param
	var types []syntax.Type
	var row *builtin.Row
	var leading []operand
	if k := l.p.CalleeOf(x); k != nil && k.Func() != nil {
		params = k.Func().Params
		for _, p := range params {
			types = append(types, l.p.Table.Type(p.Type))
		}
	} else if k != nil && k.Row() != nil {
		row = k.Row()
		params = rowParams(row)
		types = l.parts(row, want)
	} else if ft, ok := l.p.TypeOf(x.Callee).(*syntax.FuncType); ok {
		types = ft.Params
		leading = []operand{{x: x.Callee}}
	}
	out := &syntax.Call{Origin: x.Origin, Kind: x.Kind}
	if leading == nil {
		out.Callee = l.expr(x.Callee, nil)
		out.Args = l.args(x.Origin, x.Args, nil, params, types, row)
	} else {
		lowered := l.args(x.Origin, x.Args, leading, params, types, nil)
		out.Callee, out.Args = lowered[0].Value, lowered[1:]
	}
	l.routines[out] = l.p.Operation(x) == nil
	return out
}

// parts returns the types that the position of a call of fill or zip gives its arguments, or nil.
func (l *lowerer) parts(row *builtin.Row, want syntax.Type) []syntax.Type {
	if want == nil || l.protected > 0 {
		return nil
	}
	if n, ok := want.(*syntax.Nullable); ok {
		want = n.Elem
	}
	switch t := want.(type) {
	case *syntax.Array:
		if row.Name == "fill" {
			return []syntax.Type{t.Elem}
		}
	case *syntax.Dict:
		if row.Name == "zip" {
			return []syntax.Type{&syntax.Array{Elem: t.Key}, &syntax.Array{Elem: t.Value}}
		}
	}
	return nil
}

// methodCall lowers a method call, where a method of a distinct type takes the receiver as its first argument.
func (l *lowerer) methodCall(x *syntax.MethodCall) syntax.Expr {
	var params []*syntax.Param
	var types []syntax.Type
	var row *builtin.Row
	k := l.p.CalleeOf(x)
	if k != nil && k.Func() != nil {
		params = k.Func().Params
		for _, p := range params {
			types = append(types, l.p.Table.Type(p.Type))
		}
	} else if k != nil && k.Row() != nil {
		row = k.Row()
		params = rowParams(row)
	}
	if k != nil && k.Func() != nil {
		if e := l.p.Table.Of(k.Func()); e != nil && e.Owner != nil && e.Owner.Kind == resolve.DistinctKind {
			owner := written(&syntax.Named{Module: e.Owner.Module, Name: e.Owner.Name}, l.module, x.Origin)
			call := &syntax.Call{Origin: x.Origin, Callee: &syntax.Name{Origin: x.Origin, Owner: owner, Name: x.Name}, Kind: syntax.TypeMethod}
			call.Args = l.args(x.Origin, x.Args, []operand{{x: x.Receiver}}, params, types, nil)
			l.routines[call] = true
			return call
		}
	}
	out := &syntax.MethodCall{Origin: x.Origin, Name: x.Name, Kind: x.Kind, Message: x.Message}
	l.routines[out] = l.p.Operation(x) == nil
	if l.p.ChangesReceiver(x) && l.isPlace(x.Receiver) {
		indexes := indexOperands(x.Receiver)
		leading := make([]operand, len(indexes))
		for i, index := range indexes {
			leading[i] = operand{index, l.p.TypeOf(index)}
		}
		lowered := l.args(x.Origin, x.Args, leading, params, types, nil)
		values := make([]syntax.Expr, len(indexes))
		for i := range indexes {
			values[i] = lowered[i].Value
		}
		out.Receiver, out.Args = established(x.Receiver, &values), lowered[len(indexes):]
		return out
	}
	recv := x.Receiver
	if l.p.ChangesReceiver(x) && l.p.ReadsConstant(recv) {
		recv = l.temporary(recv, l.expr(recv, nil))
	}
	lowered := l.args(x.Origin, x.Args, []operand{{x: recv}}, params, types, row)
	out.Receiver, out.Args = lowered[0].Value, lowered[1:]
	return out
}

// serviceCall lowers a call of a service method.
func (l *lowerer) serviceCall(x *syntax.ServiceCall) syntax.Expr {
	var params []*syntax.Param
	var types []syntax.Type
	if k := l.p.CalleeOf(x); k != nil && k.Func() != nil {
		params = k.Func().Params
		for _, p := range params {
			types = append(types, l.p.Table.Type(p.Type))
		}
	}
	out := &syntax.ServiceCall{Origin: x.Origin, Service: l.erase(x.Service), Name: x.Name, Args: l.args(x.Origin, x.Args, nil, params, types, nil), Message: x.Message}
	l.routines[out] = true
	return out
}

// operand is an expression that an operation uses, with the type that its position requires, or nil.
type operand struct {
	x    syntax.Expr
	want syntax.Type
}

// args lowers an argument list as the siblings that follow the leading operands of its call.
func (l *lowerer) args(o syntax.Origin, args []*syntax.Arg, leading []operand, params []*syntax.Param, types []syntax.Type, row *builtin.Row) []*syntax.Arg {
	slots := paramSlots(params)
	at := index(args, slots)
	var xs []syntax.Expr
	var wants []syntax.Type
	for _, x := range leading {
		xs, wants = append(xs, x.x), append(wants, x.want)
	}
	for i, a := range args {
		var want syntax.Type
		switch {
		case at[i] >= 0 && at[i] < len(types):
			want = types[at[i]]
		case a.Name == "" && i < len(types):
			want = types[i]
		}
		xs = append(xs, a.Value)
		wants = append(wants, want)
	}
	if row != nil && types == nil {
		wants = l.given(xs, row)
	}
	lowered := l.demanded(xs, wants)
	if !slices.IsSorted(at) {
		copy(lowered, l.temporaries(xs[:len(leading)], lowered[:len(leading)], isRead))
	}
	var out []*syntax.Arg
	for i, x := range leading {
		out = append(out, &syntax.Arg{Origin: x.x.Where(), Value: lowered[i]})
	}
	lowered, xs = lowered[len(leading):], xs[len(leading):]
	supplied := make([]*syntax.Arg, len(args))
	for i, a := range args {
		supplied[i] = &syntax.Arg{Origin: a.Origin, Name: a.Name, Value: lowered[i]}
	}
	return append(out, l.order(o, supplied, xs, slots, false)...)
}

// construct lowers a construction and lists every field in declared order with its default where left out.
func (l *lowerer) construct(x *syntax.Construct) syntax.Expr {
	fields := l.fieldsOf(l.p.TypeOf(x))
	slots := fieldSlots(fields)
	at := index(x.Args, slots)
	var xs []syntax.Expr
	var wants []syntax.Type
	for i, a := range x.Args {
		var want syntax.Type
		if at[i] >= 0 {
			want = l.p.Table.Type(fields[at[i]].Type)
		}
		xs = append(xs, a.Value)
		wants = append(wants, want)
	}
	lowered := l.demanded(xs, wants)
	out := make([]*syntax.Arg, len(x.Args))
	for i, a := range x.Args {
		out[i] = &syntax.Arg{Origin: a.Origin, Name: a.Name, Value: lowered[i]}
	}
	named := len(x.Args) > 0 && x.Args[0].Name != ""
	return &syntax.Construct{Origin: x.Origin, Type: l.erase(x.Type), Args: l.order(x.Origin, out, xs, slots, named)}
}
