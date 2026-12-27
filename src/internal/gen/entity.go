// This file maps the entity forms: an entity declaration becomes the Go struct of
// its state, its entity type over the store, and a unit of the inventory, a method
// of an entity type a method of that struct, and a call on an entity, a creation,
// a lookup, and a get-or-create a dispatch to the unit of the entity type.
package gen

import (
	"fmt"
	"slices"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

const (
	identifier      = "id"
	identifierField = "Id"
	transaction     = "tx"
)

// entityOf returns the declaration of the entity type that a type is, or nil.
func (e *emitter) entityOf(t syntax.Type) *resolve.Entry {
	if en := e.entry(t); en != nil && en.Kind == resolve.EntityKind && !en.Identity {
		return en
	}
	return nil
}

// entities returns the entity declarations of the modules that the root modules reach, in declaration order.
func (e *emitter) entities() []*resolve.Entry {
	closure := e.closure()
	var out []*resolve.Entry
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if d, ok := d.(*syntax.Entity); ok && closure[f.File.Module] {
				out = append(out, e.t.Of(d))
			}
		}
	}
	return out
}

// table returns the name of the table that holds the instances of an entity, and of its change stream in the event log.
func table(en *resolve.Entry) (name, changes string) {
	name, changes = strings.TrimPrefix(en.Name, "$"), en.Name
	if en.Module != "" {
		name, changes = en.Module+"."+name, en.Module+"."+changes
	}
	return name, changes
}

// declarationLine returns the line that states the declaration of an entity to the store.
func declarationLine(en *resolve.Entry) string {
	name, _ := table(en)
	var parts []string
	for _, f := range resolve.FieldsOf(en.Decl) {
		o := f.Where()
		text := o.File.Text[o.Start:o.End]
		if value, _, found := strings.Cut(text, "="); found {
			text = value
		}
		text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "unique"))
		part := strings.TrimSpace(strings.TrimSuffix(text, f.Name)) + " " + f.Name
		if f.Unique {
			part = "unique " + part
		}
		parts = append(parts, part)
	}
	return "entity " + name + "(" + strings.Join(parts, ", ") + ")"
}

const lifeMember = "life_"

// entity writes the Go declarations of an entity.
func (e *emitter) entity(en *resolve.Entry) {
	name := typeName(en.Module, en.Name)
	fields := resolve.FieldsOf(en.Decl)
	if len(fields) >= fieldLimit {
		e.limit(en.Decl, fmt.Sprintf("an entity with more than %d fields is not supported", fieldLimit-1))
	}
	var unique, keys []string
	fmt.Fprintf(&e.decls, "type %s struct {\nentity.Header\n", name)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "%s %s\n", fieldName(f.Name), e.goType(e.t.Type(f.Type)))
	}
	e.decls.WriteString("}\n\n")
	fmt.Fprintf(&e.decls, "//go:noinline\nfunc (v *%s) DisplayForm() rlr.StructValue {\nreturn rlr.StructValue{Module: %q, Name: %q, Fields: []rlr.Field{", name, en.Module, en.Name)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "{Name: %q, Value: %s}, ", f.Name, e.display(e.t.Type(f.Type), "v."+fieldName(f.Name)))
		if f.Unique {
			unique = append(unique, f.Name)
			keys = append(keys, e.keyDescriptor(e.t.Type(f.Type)))
		}
	}
	e.decls.WriteString("}}\n}\n\n")
	fmt.Fprintf(&e.decls, "func %s(xs []*%s) []rlr.UUId {\nids := make([]rlr.UUId, len(xs))\nfor i, x := range xs {\nids[i] = x.%s\n}\nreturn ids\n}\n\n", identifiersName(en.Module, en.Name), name, identifierField)
	e.stateMethods(en)
	stored, changes := table(en)
	fmt.Fprintf(&e.decls, "var %s = entity.New(entity.Spec{Table: %q, Changes: %q, Unique: %#v, Keys: %#v, Names: %s, Widths: %#v,\nNew: func() entity.State { return &%s{} },\n",
		entityName(en.Module, en.Name), stored, changes, unique, keys, namesName(en.Module, en.Name), e.widths(en), name)
	if m := e.invariant(en); m != nil {
		fmt.Fprintf(&e.decls, "Holds: func(inv rlr.Invocation, id rlr.UUId, state entity.State) (bool, error) {\nself := state.(*%s)\nself.%s = id\nreturn self.%s(inv)\n},\nInvariant: %s,\n", name, identifierField, e.funcName(m), fieldSet(en, e.p.Reads(m)))
	}
	e.decls.WriteString("})\n\n")
}

// invariant returns the method of an entity that every commit of an instance checks, or nil.
func (e *emitter) invariant(en *resolve.Entry) *syntax.Func { return e.invariants[en] }

// entityMethod writes the invocation of an entity method by its unit, with a copy of the arguments for each execution.
func (e *emitter) entityMethod(en *resolve.Entry, m *syntax.Func) string {
	name := typeName(en.Module, en.Name)
	results := resultNames(len(m.Results))
	unit := entityName(en.Module, en.Name)
	first, on, extends := 1, "self.", e.p.Extends(m)
	if e.t.Of(m).Level == resolve.TypeLevel {
		first, on = 0, ""
	}
	loc := []string{e.location(m.Where().File.Module, en.Name, m.Name)}
	for i, p := range m.Params {
		t := e.t.Type(p.Type)
		loc = append(loc, fmt.Sprintf("rlr.Argument{Name: %q, Value: %s}", p.Name, e.display(t, fmt.Sprintf("args[%d].(%s)", i+first, e.goType(t)))))
	}
	executed := fmt.Sprintf("if err != nil {\nreturn nil, rlr.Executed(err, %s, rlr.Snapshot(%s))\n}\nreturn out, nil", loc[0], strings.Join(loc, ", "))
	var b strings.Builder
	if first == 1 {
		b.WriteString("id := args[0].(rlr.UUId)\n")
	}
	call := func(args []string) {
		if extends {
			args = append([]string{transaction}, args...)
		}
		fmt.Fprintf(&b, "%s := %s%s(%s)\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n}\n",
			strings.Join(append(results, "err"), ", "), on, e.funcName(m), strings.Join(append([]string{invocation}, args...), ", "), strings.Join(results, ", "))
	}
	if first == 0 && !extends && !e.p.Marks.Mutates(m) && !e.p.DeclaresParticipant(m) {
		var args []string
		for i, p := range m.Params {
			args = append(args, fmt.Sprintf("args[%d].(%s)", i, e.goType(e.t.Type(p.Type))))
		}
		call(args)
		return strings.TrimSuffix(b.String(), "}\n")
	}
	ids := []string{"id"}[:first]
	var arrays []int
	for i, p := range m.Params {
		_, array := e.t.Type(p.Type).(*syntax.Array)
		switch {
		case !e.p.Participant(p):
		case array:
			arrays = append(arrays, i)
		default:
			ids = append(ids, fmt.Sprintf("args[%d].(rlr.UUId)", i+first))
		}
	}
	if extends {
		fmt.Fprintf(&b, "%s := &entity.Transaction{}\n", transaction)
	}
	fmt.Fprintf(&b, "ids := []rlr.UUId{%s}\n", strings.Join(ids, ", "))
	for _, i := range arrays {
		fmt.Fprintf(&b, "ids = append(ids, args[%d].(rlr.Array[rlr.UUId]).Items()...)\n", i+first)
	}
	fmt.Fprintf(&b, "body := func(states []entity.State) ([]any, error) {\nall := make([]*%s, len(states))\nfor i, state := range states {\nall[i] = state.(*%[1]s)\nall[i].%s = ids[i]\n}\n", name, identifierField)
	if first == 1 {
		b.WriteString("self := all[0]\n")
	}
	if len(arrays) > 0 {
		fmt.Fprintf(&b, "at := %d\n", len(ids))
	}
	var args []string
	single := first - 1
	for i, p := range m.Params {
		_, array := e.t.Type(p.Type).(*syntax.Array)
		switch {
		case !e.p.Participant(p):
			t := e.t.Type(p.Type)
			args = append(args, e.clone(t, fmt.Sprintf("args[%d].(%s)", i+first, e.goType(t))))
		case array:
			fmt.Fprintf(&b, "p%d := all[at : at+len(args[%d].(rlr.Array[rlr.UUId]).Items())]\nat += len(p%[1]d)\n", i, i+first)
			args = append(args, fmt.Sprintf("p%d", i))
		default:
			single++
			args = append(args, fmt.Sprintf("all[%d]", single))
		}
	}
	call(args)
	if e.reader(m) {
		fmt.Fprintf(&b, "out, err := %s.Read(inv, ids, body)\n%s", unit, executed)
		return b.String()
	}
	operation := "Transact(inv"
	if extends {
		operation = "Establish(inv, " + transaction
	}
	reads, deltas := e.fieldSets(en, m)
	fmt.Fprintf(&b, "out, err := %s.%s, ids, %s, %s, body)\n%s", unit, operation, reads, deltas, executed)
	return b.String()
}

// instance returns the Go expression of the pointer to the state of an instance of the transaction.
func (f *fn) instance(x syntax.Expr) string {
	if f.joined(x) {
		return fmt.Sprintf("%s.At(%s).(*%s)", transaction, f.expr(x), typeName(f.owner.Module, f.owner.Name))
	}
	switch x := x.(type) {
	case *syntax.Self:
		return "self"
	case *syntax.Name:
		return localName(x.Name)
	}
	a := f.attempt(x, true)
	f.propagate(a)
	return a.results[0]
}

// joined reports whether an expression denotes an instance that joins the transaction by its identifier.
func (f *fn) joined(x syntax.Expr) bool { return f.entity && f.e.p.Instance(x) && !f.e.p.Given(x) }

// instances returns the Go expression of the pointers to the states of an array of instances.
func (f *fn) instances(x syntax.Expr) string {
	if f.e.p.Instances(x) {
		return f.expr(x)
	}
	return fmt.Sprintf("entity.Each[*%s](%s, %s)", typeName(f.owner.Module, f.owner.Name), transaction, items(f.expr(x)))
}

// transition writes a lifecycle transition of an instance.
func (f *fn) transition(x *syntax.MethodCall) attempt {
	v := f.instance(x.Receiver)
	life := fieldIndex(f.owner, lifeMember)
	if check.Transition(x.Name) == 1 {
		f.line("if %s.Life < 1 {\n%[1]s.Life = 1\n%[1]s.Dirty.Set(%d)\n}", v, life)
	} else {
		f.line("%s.Life = 2\n%[1]s.Dirty.Set(%d)", v, life)
	}
	return attempt{}
}

// operation writes a call of a method of the unit of an entity and returns its attempt.
func (f *fn) operation(en *resolve.Entry, method string, mutates bool, args []string, results []syntax.Type, keep bool) attempt {
	return f.sent(fmt.Sprintf("Call(%s, %q, %t, []any{%s})", locator(f.e.locatorOf(en)), method, mutates, strings.Join(args, ", ")), results, keep)
}

// sent writes a call of a method of the invocation that yields boxed results and returns its attempt.
func (f *fn) sent(call string, results []syntax.Type, keep bool) attempt {
	a := attempt{err: f.temp(), callee: unitOperation}
	values := "_"
	if keep && len(results) > 0 {
		values = f.temp()
	}
	f.line("%s, %s := %s.%s", values, a.err, invocation, call)
	if values != "_" {
		a.results = f.unboxed(values, a.err, results)
	}
	return a
}

// reader reports whether a method of an entity executes on the copies of the calling invocation.
func (e *emitter) reader(m *syntax.Func) bool {
	return m.Body != nil && !e.p.Marks.Mutates(m) && !e.p.Extends(m) && (e.t.Of(m).Level != resolve.TypeLevel || e.p.DeclaresParticipant(m))
}

// participants returns the Go expression of the identities of the participants of a call that pass a test, or nil.
func (f *fn) participants(callee *syntax.Func, args []string, test func(i int) bool) string {
	first := len(args) - len(callee.Params)
	var ids, arrays []string
	if first > 0 && test(0) {
		ids = append(ids, args[0])
	}
	for i, p := range callee.Params {
		if !f.e.p.Participant(p) || !test(first+i) {
			continue
		}
		if _, array := f.e.t.Type(p.Type).(*syntax.Array); array {
			arrays = append(arrays, items(args[first+i]))
		} else {
			ids = append(ids, args[first+i])
		}
	}
	list := "[]rlr.UUId{" + strings.Join(ids, ", ") + "}"
	switch {
	case len(arrays) > 0:
		return "rlr.Participants(" + list + ", " + strings.Join(arrays, ", ") + ")"
	case len(ids) == 0:
		return "nil"
	}
	return list
}

// obtain writes an operation that yields a reference, with a copy when the entity has a method that reads it.
func (f *fn) obtain(en *resolve.Entry, method string, mutates bool, args []string, results []syntax.Type, keep bool) attempt {
	if !f.e.readers[en] {
		return f.operation(en, method, mutates, args, results, keep)
	}
	return f.sent(fmt.Sprintf("Obtain(%s, %q, %t, []any{%s})", locator(f.e.locatorOf(en)), method, mutates, strings.Join(args, ", ")), results, keep)
}

// direct writes a call of a method of an entity, on the copies of the invocation or on the committed states.
func (f *fn) direct(callee *syntax.Func, x syntax.Expr, xs []syntax.Expr, args []string, results []syntax.Type, keep bool) attempt {
	en, mutates := f.e.t.Of(callee).Owner, f.e.p.Marks.Mutates(callee)
	participants, list := f.participants(callee, args, func(int) bool { return true }), strings.Join(args, ", ")
	switch {
	case f.e.reader(callee):
		return f.sent(fmt.Sprintf("Read(%s, %s, []any{%s}, %s)", locator(f.e.locatorOf(en)), participants, list, readerName(en.Module, en.Name, callee.Name)), results, keep)
	case !f.e.readers[en] || participants == "nil" && !(mutates && f.e.p.Loads(callee)):
		return f.operation(en, callee.Name, mutates, args, results, keep)
	}
	later := f.participants(callee, args, func(i int) bool { return f.e.readLater(x.Where(), xs[i]) })
	return f.sent(fmt.Sprintf("Change(%s, %q, %t, %s, %s, []any{%s})", locator(f.e.locatorOf(en)), callee.Name, mutates, participants, later, list), results, keep)
}

// entityCall writes a call of a method on an entity.
func (f *fn) entityCall(x *syntax.MethodCall, callee *syntax.Func, keep bool) attempt {
	recv := f.operands([]syntax.Expr{x.Receiver})[0]
	xs, vs := f.sentArgs(x.Args, callee)
	args, results := append([]string{recv}, vs...), f.e.p.Results(x)
	var a attempt
	if x.Message {
		a = f.operation(f.e.t.Of(callee).Owner, callee.Name+acceptSuffix, true, args, results, keep)
	} else {
		a = f.direct(callee, x, append([]syntax.Expr{x.Receiver}, xs...), args, results, keep)
	}
	a.callee = callee
	return a
}

// state writes the state of a new instance and returns the Go expression of its pointer.
func (f *fn) state(en *resolve.Entry, x *syntax.Create, key string, keyValue syntax.Expr) string {
	fields := resolve.FieldsOf(en.Decl)
	var xs []syntax.Expr
	var types []syntax.Type
	var names []string
	add := func(fd *syntax.Field, value syntax.Expr) {
		xs, types, names = append(xs, value), append(types, f.e.t.Type(fd.Type)), append(names, fd.Name)
	}
	supplied := map[string]bool{}
	if keyValue != nil {
		supplied[key] = true
	}
	for i, a := range x.Args {
		name := a.Name
		if name == "" {
			name = fields[i].Name
		}
		supplied[name] = true
	}
	for _, fd := range fields {
		if keyValue != nil && fd.Name == key {
			add(fd, keyValue)
		}
	}
	for j, a := range x.Args {
		for i, fd := range fields {
			if a.Name == fd.Name || a.Name == "" && j == i {
				add(fd, a.Value)
			}
		}
	}
	for _, fd := range fields {
		if !supplied[fd.Name] && fd.Default != nil {
			add(fd, fd.Default)
		}
	}
	vals := f.values(xs, types)
	var inits []string
	for i, v := range vals {
		if !f.entity {
			v = f.e.share(types[i], v)
		}
		inits = append(inits, fieldName(names[i])+": "+v)
	}
	return "&" + typeName(en.Module, en.Name) + "{" + strings.Join(inits, ", ") + "}"
}

// create writes an entity creation, which joins the transaction of a method of the entity.
func (f *fn) create(x *syntax.Create, keep bool) attempt {
	t := f.e.p.TypeOf(x)
	en := f.e.entityOf(t)
	if f.entity {
		id := f.temp()
		f.line("%s := %s.Create(%s)", id, transaction, f.state(en, x, "", nil))
		if !keep {
			f.line("_ = %s", id)
		}
		return attempt{results: []string{id}}
	}
	return f.obtain(en, "create_", true, []string{f.state(en, x, "", nil)}, []syntax.Type{t}, keep)
}

// lookup writes an entity lookup by identifier or by the key of a unique field.
func (f *fn) lookup(x *syntax.Lookup, keep bool) attempt {
	t := f.e.t.Type(x.Type)
	en := f.e.entityOf(t)
	v := f.operands([]syntax.Expr{x.Value})[0]
	if f.entity {
		return f.seek(x, en, v)
	}
	direct, keyed, results := "get_", "by_", []syntax.Type{t}
	if x.Form != syntax.Selecting {
		direct, keyed, results = "find_", "find_", []syntax.Type{t, &syntax.Named{Name: "Bool"}}
	}
	method := direct
	if x.Key != "" {
		method = keyed + x.Key + "_"
		fields := resolve.FieldsOf(en.Decl)
		if i := slices.IndexFunc(fields, func(fd *syntax.Field) bool { return fd.Name == x.Key }); i >= 0 {
			kt := f.e.t.Type(fields[i].Type)
			v = f.e.display(kt, f.e.convert(f.e.p.TypeOf(x.Value), kt, v))
		}
	}
	send := f.obtain
	if x.Form == syntax.Testing {
		send = f.operation
	}
	a := send(en, method, false, []string{v}, results, keep)
	if x.Form == syntax.Selecting || len(a.results) < 2 {
		return a
	}
	id, found := a.results[0], a.results[1]
	if x.Form == syntax.Testing {
		f.line("_ = %s", id)
		a.results = []string{found}
		return a
	}
	a.results = []string{f.optional(&syntax.Nullable{Elem: t}, id, found)}
	return a
}

// seek writes a lookup of an instance in the transaction of a method by its identifier or by a displayed key.
func (f *fn) seek(x *syntax.Lookup, en *resolve.Entry, v string) attempt {
	suffix, args := "", v
	if x.Key != "" {
		suffix = "By"
		for _, fd := range resolve.FieldsOf(en.Decl) {
			if fd.Name == x.Key {
				kt := f.e.t.Type(fd.Type)
				args = fmt.Sprintf("%q, %s", x.Key, f.e.display(kt, f.e.convert(f.e.p.TypeOf(x.Value), kt, v)))
			}
		}
	}
	id := f.temp()
	if x.Form == syntax.Selecting {
		a := attempt{results: []string{id}, err: f.temp(), callee: unitOperation}
		f.line("%s, %s := %s.Get%s(%s)\n_ = %[1]s", id, a.err, transaction, suffix, args)
		return a
	}
	found := f.temp()
	f.line("%s, %s := %s.Find%s(%s)\n_, _ = %[1]s, %[2]s", id, found, transaction, suffix, args)
	if x.Form == syntax.Testing {
		return attempt{results: []string{found}}
	}
	return attempt{results: []string{f.optional(f.e.p.TypeOf(x), id, found)}}
}

// optional returns a temporary that holds a value of a nullable type when a condition holds.
func (f *fn) optional(t syntax.Type, value, present string) string {
	n := f.e.nullable(t.(*syntax.Nullable))
	held := f.temp()
	f.line("%s := %s\nif %s {\n%s = %s(%s)\n}", held, n.none, present, held, n.some, value)
	return held
}

// getOrCreate writes a get-or-create, whose results follow its form.
func (f *fn) getOrCreate(x *syntax.GetOrCreate, keep bool) attempt {
	t := f.e.p.TypeOf(x.Lookup)
	en := f.e.entityOf(t)
	if f.entity {
		id, created := f.temp(), f.temp()
		f.line("%s, %s := %s.Obtain(%q, %s)", id, created, transaction, x.Lookup.Key, f.state(en, x.Create, x.Lookup.Key, x.Lookup.Value))
		f.line("_, _ = %s, %s", id, created)
		switch {
		case x.Flag:
			return attempt{results: []string{created}}
		case x.Created:
			return attempt{results: []string{id, created}}
		}
		return attempt{results: []string{id}}
	}
	results := []syntax.Type{t}
	switch {
	case x.Flag:
		results = []syntax.Type{t, f.e.p.TypeOf(x)}
	case x.Created:
		results = f.e.p.Results(x)
	}
	a := f.obtain(en, "obtain_"+x.Lookup.Key+"_", true, []string{f.state(en, x.Create, x.Lookup.Key, x.Lookup.Value)}, results, keep)
	if x.Flag && len(a.results) == 2 {
		f.line("_ = %s", a.results[0])
		a.results = a.results[1:]
	}
	return a
}

// entityUnit writes the unit specification of an entity.
func (e *emitter) entityUnit(out *strings.Builder, u *Unit) {
	calls := make([]string, len(u.Calls))
	for i, c := range u.Calls {
		calls[i] = locator(c)
	}
	fmt.Fprintf(out, "{Locator: %s, Module: %q, Kind: \"entity\", Route: %q, Calls: []rlr.Locator{%s}, Methods: append([]rlr.Method{\n", locator(u.Locator), u.Module, u.Route, strings.Join(calls, ", "))
	for _, m := range u.Methods {
		e.method(out, m, u.Entity)
		e.accepting(out, m)
	}
	fmt.Fprintf(out, "}, %s.Operations()...)}", entityName(u.Entity.Module, u.Entity.Name))
}

// entityLines returns the Go literal of the declaration lines of the entities of the program.
func (e *emitter) entityLines() []string {
	var lines []string
	for _, en := range e.entities() {
		lines = append(lines, declarationLine(en))
	}
	return lines
}

// opened writes, in the main function, the statements that open each entity type of the program over the store.
func (e *emitter) opened(out *strings.Builder) {
	entities := e.entities()
	if len(entities) == 0 {
		return
	}
	out.WriteString("for _, opened := range []struct {\nname string\nentity *entity.Type\n}{\n")
	for _, en := range entities {
		name, _ := table(en)
		fmt.Fprintf(out, "{%q, %s},\n", name, entityName(en.Module, en.Name))
	}
	out.WriteString("} {\nprepared(\"prepare the data of \"+opened.name, opened.entity.Open(st, log))\n}\n")
}
