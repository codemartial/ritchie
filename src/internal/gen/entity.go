// This file maps the entity forms: an entity declaration becomes the Go struct of
// its state, its entity type over the store, and a unit of the inventory, a method
// of an entity type a method of that struct, and a call on an entity, a creation,
// a lookup, and a get-or-create a dispatch to the unit of the entity type.
package gen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

const (
	identifier = "id"
	creation   = "made"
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
	name = strings.TrimPrefix(en.Name, "$")
	changes = name + "_Changes"
	if en.Module != "" {
		name, changes = en.Module+"."+name, en.Module+"."+changes
	}
	return name, changes
}

// declarationLine returns the line that states the declaration of an entity to the store, which holds the type of each field as the source writes it, so that a database is opened only by a build with the declarations of the build that wrote it.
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

// entity writes the Go declarations of an entity, where the struct of the state of an instance holds the identifier of the instance in the Go field identifier and its lifecycle state in the Go field life before the declared fields, the JSON text that the store holds is the display form of that struct with the lifecycle state in a member that the text of an active instance does not have, and the entity type receives the invariant of the entity when the program declares one.
func (e *emitter) entity(en *resolve.Entry) {
	name := typeName(en.Module, en.Name)
	fields := resolve.FieldsOf(en.Decl)
	var unique, names, cases []string
	for i, f := range fields {
		names = append(names, strconv.Quote(f.Name))
		cases = append(cases, fmt.Sprintf("case %d:\nv.%s, err = %s(in)", i, fieldName(f.Name), e.decoder(e.t.Type(f.Type))))
	}
	fmt.Fprintf(&e.decls, "type %s struct {\n%s rlr.UUId\nlife int64\n%s []string\n", name, identifier, eventsField)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "%s %s\n", fieldName(f.Name), e.goType(e.t.Type(f.Type)))
	}
	e.decls.WriteString("}\n\n")
	fmt.Fprintf(&e.decls, "func (v *%s) DisplayForm() rlr.StructValue {\nreturn rlr.StructValue{Module: %q, Name: %q, Fields: []rlr.Field{", name, en.Module, en.Name)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "{Name: %q, Value: %s}, ", f.Name, e.display(e.t.Type(f.Type), "v."+fieldName(f.Name)))
		if f.Unique {
			unique = append(unique, f.Name)
		}
	}
	e.decls.WriteString("}}\n}\n\n")
	fmt.Fprintf(&e.decls, "func %s(xs []*%s) []rlr.UUId {\nids := make([]rlr.UUId, len(xs))\nfor i, x := range xs {\nids[i] = x.%s\n}\nreturn ids\n}\n\n", identifiersName(en.Module, en.Name), name, identifier)
	names = append(names, strconv.Quote(lifeMember))
	cases = append(cases, fmt.Sprintf("case %d:\nv.life, err = rlr.DecodeInt[int64](in)", len(fields)))
	optional := make([]string, len(names))
	for i := range optional {
		optional[i] = strconv.FormatBool(i == len(fields))
	}
	stored, changes := table(en)
	fmt.Fprintf(&e.decls, "var %s = entity.New(entity.Spec{Table: %q, Changes: %q, Unique: %#v,\n", entityName(en.Module, en.Name), stored, changes, unique)
	fmt.Fprintf(&e.decls, "Form: func(state any) any {\nv := state.(*%s)\nform := v.DisplayForm()\nform.Fields = append(form.Fields, rlr.Field{Name: %q, Value: v.life})\nif len(v.%s) > 0 {\nform.Fields = append(form.Fields, rlr.Field{Name: %q, Value: rlr.Elements(v.%[3]s, rlr.Plain[string])})\n}\nreturn form\n},\n", name, lifeMember, eventsField, eventsMember)
	fmt.Fprintf(&e.decls, "Decode: func(in *rlr.Tokens) (any, error) {\nv := &%s{}\nerr := rlr.DecodeObject(in, []string{%s}, []bool{%s}, func(i int) (err error) {\nswitch i {\n%s\n}\nreturn err\n})\nreturn v, err\n},\n",
		name, strings.Join(names, ", "), strings.Join(optional, ", "), strings.Join(cases, "\n"))
	if m := e.invariant(en); m != nil {
		fmt.Fprintf(&e.decls, "Holds: func(inv rlr.Invocation, id rlr.UUId, state any) (bool, error) {\nself := state.(*%s)\nself.%s = id\nreturn self.%s(inv)\n},\nInvariant: %#v,\n", name, identifier, e.funcName(m), e.p.Reads(m))
	}
	e.decls.WriteString("})\n\n")
}

// invariant returns the method of an entity that every commit of an instance checks, or nil, from an index of the invariants of the program that the first call builds in one pass over the declarations.
func (e *emitter) invariant(en *resolve.Entry) *syntax.Func {
	if e.invariants == nil {
		e.invariants = map[*resolve.Entry]*syntax.Func{}
		for _, f := range e.p.Files {
			for _, d := range f.Decls {
				m, ok := d.(*syntax.Func)
				if !ok || m.Name != check.InvariantMethod {
					continue
				}
				if of := e.t.Of(m); of != nil && of.Routine == resolve.EntityMethod && e.invariants[of.Owner] == nil {
					e.invariants[of.Owner] = m
				}
			}
		}
	}
	return e.invariants[en]
}

// entityMethod writes the invocation of a method of an entity as its unit serves it, where the first argument is the identifier of the instance, the argument of a participant is the identifier or the array of identifiers of its instances, a method that has no participant and can change no instance executes on the committed state of its instance, any other method executes in a transaction over its instance and its participants, whose states the body receives in the order of the identifiers, a method without self has no such first argument and executes without a transaction when it has no participant and creates no instance, and an error of the load or of the commit is raised at the method, so that its history cites the method.
func (e *emitter) entityMethod(en *resolve.Entry, m *syntax.Func) string {
	name := typeName(en.Module, en.Name)
	results := resultNames(len(m.Results))
	unit := entityName(en.Module, en.Name)
	first, on, creates := 1, "self.", e.p.Creates(m)
	if e.t.Of(m).Level == resolve.TypeLevel {
		first, on = 0, ""
	}
	loc := []string{strconv.Itoa(e.location(m.Where().File.Module, en.Name, m.Name))}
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
		if creates {
			args = append([]string{creation}, args...)
		}
		fmt.Fprintf(&b, "%s := %s%s(%s)\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n}\n",
			strings.Join(append(results, "err"), ", "), on, e.funcName(m), strings.Join(append([]string{invocation}, args...), ", "), strings.Join(results, ", "))
	}
	if !e.p.Marks.Mutates(m) {
		var args []string
		for i, p := range m.Params {
			args = append(args, fmt.Sprintf("args[%d].(%s)", i+first, e.goType(e.t.Type(p.Type))))
		}
		if first == 0 {
			call(args)
			return strings.TrimSuffix(b.String(), "}\n")
		}
		fmt.Fprintf(&b, "body := func(state any) ([]any, error) {\nself := state.(*%s)\nself.%s = id\n", name, identifier)
		call(args)
		fmt.Fprintf(&b, "out, err := %s.Read(id, body)\n%s", unit, executed)
		return b.String()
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
	if creates {
		fmt.Fprintf(&b, "%s := &entity.Creation{}\n", creation)
	}
	fmt.Fprintf(&b, "ids := []rlr.UUId{%s}\n", strings.Join(ids, ", "))
	for _, i := range arrays {
		fmt.Fprintf(&b, "ids = append(ids, args[%d].([]rlr.UUId)...)\n", i+first)
	}
	fmt.Fprintf(&b, "body := func(states []any) ([]any, error) {\nall := make([]*%s, len(states))\nfor i, state := range states {\nall[i] = state.(*%[1]s)\nall[i].%s = ids[i]\n}\n", name, identifier)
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
			args = append(args, fmt.Sprintf("args[%d].(%s)", i+first, e.goType(e.t.Type(p.Type))))
		case array:
			fmt.Fprintf(&b, "p%d := all[at : at+len(args[%d].([]rlr.UUId))]\nat += len(p%[1]d)\n", i, i+first)
			args = append(args, fmt.Sprintf("p%d", i))
		default:
			single++
			args = append(args, fmt.Sprintf("all[%d]", single))
		}
	}
	call(args)
	form, decode := "nil", "nil"
	if len(m.Results) > 0 {
		var encoded, decoded, declared []string
		for i, r := range m.Results {
			t := e.t.Type(r)
			declared = append(declared, fmt.Sprintf("var %s %s", results[i], e.goType(t)))
			encoded = append(encoded, e.display(t, fmt.Sprintf("results[%d].(%s)", i, e.goType(t))))
			decoded = append(decoded, fmt.Sprintf("case %d:\nr%d, err = %s(in)", i, i, e.decoder(t)))
		}
		form = fmt.Sprintf("func(results []any) []any {\nreturn []any{%s}\n}", strings.Join(encoded, ", "))
		decode = fmt.Sprintf("func(in *rlr.Tokens) ([]any, error) {\n%s\nerr := rlr.DecodeResults(in, %d, func(i int) (err error) {\nswitch i {\n%s\n}\nreturn err\n})\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n}",
			strings.Join(declared, "\n"), len(results), strings.Join(decoded, "\n"), strings.Join(results, ", "))
	}
	operation := "Transact(inv"
	if creates {
		operation = "Establish(inv, " + creation
	}
	fmt.Fprintf(&b, "out, err := %s.%s, %q, ids, %#v, entity.Results{Form: %s, Decode: %s}, body)\n%s", unit, operation, m.Name, append([]string{}, e.p.Reads(m)...), form, decode, executed)
	return b.String()
}

// instance returns the Go expression of the pointer to the state of an instance of the transaction of the method being written.
func (f *fn) instance(x syntax.Expr) string {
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

// transition writes a lifecycle transition of an instance: freeze leaves an instance that is no longer active as it is, and archive ends the life of the instance.
func (f *fn) transition(x *syntax.MethodCall) attempt {
	v := f.instance(x.Receiver)
	if check.Transition(x.Name) == 1 {
		f.line("if %s.life < 1 {\n%[1]s.life = 1\n}", v)
	} else {
		f.line("%s.life = 2", v)
	}
	return attempt{}
}

// operation writes a call of a method of the unit of an entity and returns the attempt whose results have the given types.
func (f *fn) operation(en *resolve.Entry, method string, mutates bool, args []string, results []syntax.Type, keep bool) attempt {
	a := attempt{err: f.temp(), callee: unitOperation}
	values := "_"
	if keep && len(results) > 0 {
		values = f.temp()
	}
	f.line("%s, %s := %s.Call(%s, %q, %t, []any{%s})", values, a.err, invocation, locator(f.e.locatorOf(en)), method, mutates, strings.Join(args, ", "))
	if values != "_" {
		a.results = f.unboxed(values, a.err, results)
	}
	return a
}

// entityCall writes a call of a method on an entity, which the unit of its type executes on the instance that the entity identifies.
func (f *fn) entityCall(x *syntax.MethodCall, callee *syntax.Func, keep bool) attempt {
	recv := f.operands([]syntax.Expr{x.Receiver})[0]
	_, vs := f.argList(x.Args, callee)
	method, mutates := callee.Name, f.e.p.Marks.Mutates(callee)
	if x.Message {
		method, mutates = method+acceptSuffix, true
	}
	a := f.operation(f.e.t.Of(callee).Owner, method, mutates, append([]string{recv}, vs...), f.e.p.Results(x), keep)
	a.callee = callee
	return a
}

// state writes the state of a new instance and returns the Go expression of its pointer, where the initializers are evaluated in the order in which the program writes them, after the key of a get-or-create and before the default of each field that neither supplies.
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
		inits = append(inits, fieldName(names[i])+": "+v)
	}
	return "&" + typeName(en.Module, en.Name) + "{" + strings.Join(inits, ", ") + "}"
}

// create writes an entity creation, which joins the transaction of a method of the entity and is an operation of its unit elsewhere.
func (f *fn) create(x *syntax.Create, keep bool) attempt {
	t := f.e.p.TypeOf(x)
	en := f.e.entityOf(t)
	if f.entity {
		id := f.temp()
		f.line("%s := %s.Create(%s)", id, creation, f.state(en, x, "", nil))
		if !keep {
			f.line("_ = %s", id)
		}
		return attempt{results: []string{id}}
	}
	return f.operation(en, "create_", true, []string{f.state(en, x, "", nil)}, []syntax.Type{t}, keep)
}

// lookup writes an entity lookup by identifier or by the key of a unique field, which crosses to the unit in the form whose JSON text the field holds, where the unit returns whether the instance exists for a lookup that yields a nullable entity or a Bool.
func (f *fn) lookup(x *syntax.Lookup, keep bool) attempt {
	t := f.e.t.Type(x.Type)
	en := f.e.entityOf(t)
	v := f.operands([]syntax.Expr{x.Value})[0]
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
	a := f.operation(en, method, false, []string{v}, results, keep)
	if x.Form == syntax.Selecting || len(a.results) < 2 {
		return a
	}
	id, found := a.results[0], a.results[1]
	if x.Form == syntax.Testing {
		f.line("_ = %s", id)
		a.results = []string{found}
		return a
	}
	n := f.e.nullable(&syntax.Nullable{Elem: t})
	held := f.temp()
	f.line("%s := %s\nif %s {\n%s = %s(%s)\n}", held, n.none, found, held, n.some, id)
	a.results = []string{held}
	return a
}

// getOrCreate writes a get-or-create, whose results are the entity, whether the expression created the instance, or both, as its form states.
func (f *fn) getOrCreate(x *syntax.GetOrCreate, keep bool) attempt {
	t := f.e.p.TypeOf(x.Lookup)
	en := f.e.entityOf(t)
	results := []syntax.Type{t}
	switch {
	case x.Flag:
		results = []syntax.Type{t, f.e.p.TypeOf(x)}
	case x.Created:
		results = f.e.p.Results(x)
	}
	a := f.operation(en, "obtain_"+x.Lookup.Key+"_", true, []string{f.state(en, x.Create, x.Lookup.Key, x.Lookup.Value)}, results, keep)
	if x.Flag && len(a.results) == 2 {
		f.line("_ = %s", a.results[0])
		a.results = a.results[1:]
	}
	return a
}

// entityUnit writes the unit specification of an entity: its declared methods and the operations that create and find instances.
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
	fmt.Fprintf(out, "}, %s.Operations()...)},\n", entityName(u.Entity.Module, u.Entity.Name))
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
	for _, en := range e.entities() {
		name, _ := table(en)
		fmt.Fprintf(out, "prepared(%s, %s.Open(st, log))\n", strconv.Quote("prepare the data of "+name), entityName(en.Module, en.Name))
	}
}
