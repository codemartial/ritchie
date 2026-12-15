// This file maps the two K2 service forms: a service declaration becomes a unit of
// the inventory, and a service call a dispatch through the caller's invocation.
package gen

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/rlr"
)

const invocation = "inv"

// Options are the build inputs of one generation, where Publication and Publications are the publication of the root modules and of each dependency module, Route is the module component of the routes of a program without modules, and EveryCopy reports whether the test facility asks for every copy, which withholds the table of operand modes.
type Options struct {
	Main         *syntax.Func
	Publication  string
	Publications map[string]string
	Route        string
	EveryCopy    bool
}

// Unit is one resident unit of the application with its methods in declaration order and the units its methods call, where the field Entity, Query, or Stream holds the declaration of a unit of that kind and a service has none of the three.
type Unit struct {
	Locator rlr.Locator
	Module  string
	Name    string
	Route   string
	Entity  *resolve.Entry
	Query   *resolve.Entry
	Stream  *resolve.Entry
	Methods []*syntax.Func
	Calls   []rlr.Locator
}

// Inventory is the units of an application and the units its entry calls.
type Inventory struct {
	Entry      bool
	Units      []*Unit
	EntryCalls []rlr.Locator
}

// Units derives the inventory of a checked kernel program: one unit per service declaration and per entity declaration of the modules that the root modules reach, one call per unit that a method reaches through the local routines it calls.
func Units(p *check.Program, opts Options) Inventory {
	e := &emitter{p: p, t: p.Table, opts: opts}
	return e.inventory()
}

// inventory derives the inventory of the program being generated.
func (e *emitter) inventory() Inventory {
	closure := e.closure()
	inv := Inventory{Entry: e.opts.Main != nil}
	index := map[*resolve.Entry]*Unit{}
	consumed := e.streams()
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if !closure[f.File.Module] {
				continue
			}
			var en, entity, query, log *resolve.Entry
			switch d := d.(type) {
			case *syntax.Service:
				en = e.t.Of(d)
			case *syntax.Stream:
				en = e.t.Of(d)
				log = en
			case *syntax.Entity:
				en = e.t.Of(d)
				entity = en
				if changes := e.t.Lookup(en.Module, syntax.ChangeStream(en.Name)); changes != nil && slices.Contains(consumed, changes) {
					u := &Unit{Locator: e.locatorOf(changes), Module: changes.Module, Name: changes.Name, Route: cmp.Or(changes.Module, e.opts.Route), Stream: changes}
					inv.Units = append(inv.Units, u)
				}
			case *syntax.Query:
				if en = e.t.Of(d); en == nil || e.p.QueryRows(d) == nil {
					continue
				}
				query = en
			default:
				continue
			}
			u := &Unit{Locator: e.locatorOf(en), Module: en.Module, Name: en.Name, Route: en.Module, Entity: entity, Query: query, Stream: log}
			if query != nil {
				u.Locator = e.queryLocator(en)
				u.Name = u.Locator.Unit
			}
			if u.Route == "" {
				u.Route = e.opts.Route
			}
			index[en] = u
			inv.Units = append(inv.Units, u)
		}
	}
	for _, f := range e.p.Files {
		for _, d := range f.Decls {
			if fn, ok := d.(*syntax.Func); ok && e.unitMethod(fn) {
				if u := index[e.t.Of(fn).Owner]; u != nil {
					u.Methods = append(u.Methods, fn)
				}
			}
		}
	}
	for _, u := range inv.Units {
		u.Calls = e.reached(u.Methods)
	}
	if e.opts.Main != nil {
		inv.EntryCalls = e.reached([]*syntax.Func{e.opts.Main})
	}
	return inv
}

// closure returns the modules that the root modules reach, where a root module is one that no dependency publication supplies.
func (e *emitter) closure() map[string]bool {
	reached := map[string]bool{}
	var visit func(string)
	visit = func(m string) {
		if reached[m] {
			return
		}
		reached[m] = true
		for _, d := range e.t.Dependencies(m) {
			visit(d)
		}
	}
	for _, f := range e.p.Files {
		if _, dependency := e.opts.Publications[f.File.Module]; !dependency {
			visit(f.File.Module)
		}
	}
	return reached
}

// reached returns the Locators of the services and entities that the routines call, directly or through the local routines they call, in order of first call, where a creation, a lookup, and a get-or-create call the unit of their entity.
func (e *emitter) reached(roots []*syntax.Func) []rlr.Locator {
	var out []rlr.Locator
	seen := map[*resolve.Entry]bool{}
	visited := map[*syntax.Func]bool{}
	reach := func(dst *resolve.Entry) {
		if dst != nil && !seen[dst] {
			seen[dst] = true
			if dst.Kind == resolve.QueryKind {
				out = append(out, e.queryLocator(dst))
				return
			}
			out = append(out, e.locatorOf(dst))
		}
	}
	var visit func(fn *syntax.Func)
	visit = func(fn *syntax.Func) {
		if visited[fn] || fn.Body == nil {
			return
		}
		visited[fn] = true
		syntax.Inspect(fn.Body, func(n syntax.Node) bool {
			x, ok := n.(syntax.Expr)
			if !ok {
				return true
			}
			switch x := x.(type) {
			case *syntax.Create:
				reach(e.entityOf(e.p.TypeOf(x)))
			case *syntax.Lookup:
				reach(e.entityOf(e.t.Type(x.Type)))
			case *syntax.GetOrCreate:
				reach(e.entityOf(e.p.TypeOf(x.Lookup)))
			case *syntax.QueryCall:
				if d := e.p.QueryOf(x); d != nil {
					reach(e.t.Of(d))
				}
			case *syntax.Publish:
				if pub := e.p.Publication(x); pub != nil && !pub.Entity {
					reach(pub.Stream)
				}
			case *syntax.Call:
				if op := e.p.StreamOperation(x); op != nil {
					reach(op.Stream)
				}
				if c := e.p.Cancellation(x); c != nil && !c.Entity {
					reach(c.Stream)
				}
			}
			k := e.p.CalleeOf(x)
			if k == nil || k.Func() == nil {
				return true
			}
			if !k.Remote() {
				visit(k.Func())
				return true
			}
			reach(e.t.Of(k.Func()).Owner)
			return true
		})
	}
	for _, fn := range roots {
		visit(fn)
	}
	return out
}

// unitMethod reports whether a routine is a method of a service or of an entity, which a unit serves.
func (e *emitter) unitMethod(fn *syntax.Func) bool {
	en := e.t.Of(fn)
	return en != nil && (en.Routine == resolve.ServiceMethod || en.Routine == resolve.EntityMethod)
}

var unitOperation = &syntax.Func{}

// remote reports whether a call of a callee from the routine crosses a unit boundary, which holds for a service method, for a creation, a lookup, or a get-or-create, whose callee is unitOperation because the unit of the entity serves it and no declared method does, and for a method of an entity unless the routine is itself a method of an entity, whose calls of methods of its entity execute in its own transaction.
func (f *fn) remote(callee *syntax.Func) bool {
	switch {
	case callee == nil:
		return false
	case callee == unitOperation:
		return true
	}
	en := f.e.t.Of(callee)
	switch {
	case en == nil:
		return false
	case en.Routine == resolve.EntityMethod:
		return !f.entity
	}
	return en.Routine == resolve.ServiceMethod
}

// locatorOf returns the Locator of a service, which identifies the service by its publication, its module, and its name.
func (e *emitter) locatorOf(en *resolve.Entry) rlr.Locator {
	publication, dependency := e.opts.Publications[en.Module]
	if !dependency {
		publication = e.opts.Publication
	}
	return rlr.Locator{Publication: publication, Module: en.Module, Unit: en.Name}
}

// locator returns the Go literal of a Locator.
func locator(l rlr.Locator) string {
	return fmt.Sprintf("rlr.Locator{Publication: %q, Module: %q, Unit: %q}", l.Publication, l.Module, l.Unit)
}

// serviceCall writes a call of a service method whose response the caller obtains at the call: a dispatch of the copied arguments by the Locator of the service.
func (f *fn) serviceCall(x *syntax.ServiceCall, keep bool) attempt {
	callee := f.e.p.CalleeOf(x).Func()
	results := f.e.p.Results(x)
	a := attempt{err: f.temp(), callee: callee}
	values := "_"
	if keep && len(results) > 0 {
		values = f.temp()
	}
	_, vs := f.argList(x.Args, callee)
	owner := f.e.t.Of(callee).Owner
	method, mutates := callee.Name, f.e.p.Marks.Mutates(callee)
	if x.Message {
		method, mutates = method+acceptSuffix, true
	}
	f.line("%s, %s := %s.Call(%s, %q, %t, []any{%s})", values, a.err, invocation, locator(f.e.locatorOf(owner)), method, mutates, strings.Join(vs, ", "))
	if values != "_" {
		a.results = f.unboxed(values, a.err, results)
	}
	return a
}

// application writes the application of a program with resident units and the main function, which starts the units on the installed target and runs the entry as their client.
func (e *emitter) application(out *strings.Builder, inv Inventory) {
	main := "nil"
	module := ""
	if e.opts.Main != nil {
		main = e.funcName(e.opts.Main)
		module = e.opts.Main.Where().File.Module
	}
	if e.persistent() {
		e.wiring(out)
	} else {
		out.WriteString("func main() {\nrlr.Start(application())\n}\n\n")
	}
	fmt.Fprintf(out, "func application() rlr.Application {\nreturn rlr.Application{Module: %q, Main: %s, Gated: %t, Units: []rlr.UnitSpec{\n", module, main, e.gated())
	for _, u := range inv.Units {
		if u.Entity != nil {
			e.entityUnit(out, u)
			continue
		}
		if u.Query != nil {
			fmt.Fprintf(out, "{Locator: %s, Module: %q, Kind: \"query\", Route: %q, Methods: %s.Operations()},\n", locator(u.Locator), u.Module, u.Route, queryVar(u.Query))
			continue
		}
		if u.Stream != nil {
			e.streamUnit(out, u)
			continue
		}
		calls := make([]string, len(u.Calls))
		for i, c := range u.Calls {
			calls[i] = locator(c)
		}
		fmt.Fprintf(out, "{Locator: %s, Module: %q, Kind: \"service\", Route: %q, Calls: []rlr.Locator{%s}, Methods: []rlr.Method{\n", locator(u.Locator), u.Module, u.Route, strings.Join(calls, ", "))
		for _, m := range u.Methods {
			e.method(out, m, nil)
			e.accepting(out, m)
		}
		out.WriteString("}},\n")
	}
	out.WriteString("}}\n}\n\n")
}

// wiring writes the main function of a program that declares an entity, a stream, or a reactor, which opens the store of the program with the lines that state its declarations, binds each unit of the application to the store, with the event log of the stream unit as the log that the entity units append to, and arranges that a program that does not serve closes the store after its work has ended, where a step that fails before the start ends the process with status 2.
func (e *emitter) wiring(out *strings.Builder) {
	lines := e.entityLines()
	for _, en := range e.streams() {
		if !en.Changes() {
			lines = append(lines, e.streamLine(en))
		}
	}
	out.WriteString("func main() {\napp := application()\n")
	out.WriteString("prepared := func(step string, err error) {\nif err != nil {\nos.Stderr.WriteString(\"ritchie runtime: cannot \" + step + \": \" + err.Error() + \"\\n\")\nos.Exit(2)\n}\n}\n")
	fmt.Fprintf(out, "path := rlr.DataPath(%q)\nst, err := store.Open(path, %#v)\nprepared(\"open the data of the program at \"+path, err)\n", e.opts.Route, lines)
	out.WriteString("app.Replies = entity.Replies(st)\nlog, err := stream.Bind(st, &app)\nprepared(\"prepare the event log\", err)\n")
	e.consumers(out)
	e.opened(out)
	for _, d := range e.queries() {
		fmt.Fprintf(out, "%s.Open(st)\n", queryVar(e.t.Of(d)))
	}
	out.WriteString("app.Close = func() {\nlog.Stop()\nif err := st.Close(); err != nil {\nos.Stderr.WriteString(\"ritchie runtime: cannot close the data of the program at \" + path + \": \" + err.Error() + \"\\n\")\n}\n}\n")
	out.WriteString("rlr.Start(app)\n}\n\n")
}

// method writes the published form of one method of a unit: its parameters, its invocation over boxed arguments, and its codec, which a reactor does not have, because the event log alone invokes it, where the decoder evaluates each default as an expression, so that every invocation receives its own copy of an aggregate default, and where the invocation of a method of an entity executes on the instance that its first argument identifies.
func (e *emitter) method(out *strings.Builder, m *syntax.Func, entity *resolve.Entry) {
	e.at = m
	var names, flags, args, declared, cases, vals []string
	defaulted := false
	for i, p := range m.Params {
		t := e.t.Type(p.Type)
		g := e.goType(t)
		names = append(names, strconv.Quote(p.Name))
		args = append(args, fmt.Sprintf("args[%d].(%s)", i, g))
		v := fmt.Sprintf("v%d", i)
		vals = append(vals, v)
		declaration := fmt.Sprintf("var %s %s", v, g)
		if p.Default != nil {
			f := &fn{e: e, out: &strings.Builder{}, module: m.Where().File.Module}
			f.push()
			value := f.values([]syntax.Expr{p.Default}, []syntax.Type{t})[0]
			declaration = f.out.String() + declaration + " = " + value
			defaulted = true
		}
		declared = append(declared, declaration)
		flags = append(flags, strconv.FormatBool(p.Default != nil))
		if !check.Reactor(m) {
			cases = append(cases, fmt.Sprintf("case %d:\n%s, err = %s(in)", i, v, e.decoder(t)))
		}
	}
	results := resultNames(len(m.Results))
	var encoded, decoded, declaredResults []string
	for i, r := range m.Results {
		t := e.t.Type(r)
		declaredResults = append(declaredResults, fmt.Sprintf("var %s %s", results[i], e.goType(t)))
		encoded = append(encoded, e.display(t, fmt.Sprintf("results[%d].(%s)", i, e.goType(t))))
		decoded = append(decoded, fmt.Sprintf("case %d:\nr%d, err = %s(in)", i, i, e.decoder(t)))
	}
	call := e.funcName(m) + "(" + strings.Join(append([]string{invocation}, args...), ", ") + ")"
	optional := "nil"
	if defaulted {
		optional = "[]bool{" + strings.Join(flags, ", ") + "}"
	}
	fmt.Fprintf(out, "{Name: %q, Mutates: %t, Private: %t,\n", m.Name, e.p.Marks.Mutates(m), check.Reactor(m))
	if entity != nil {
		fmt.Fprintf(out, "Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {\n%s\n},\n", e.entityMethod(entity, m))
	} else {
		fmt.Fprintf(out, "Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {\n%s := %s\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n},\n",
			strings.Join(append(results, "err"), ", "), call, strings.Join(results, ", "))
	}
	if check.Reactor(m) {
		out.WriteString("},\n")
		return
	}
	fmt.Fprintf(out, "Decode: func(in *rlr.Tokens) ([]any, error) {\n%s\nerr := rlr.DecodeObject(in, []string{%s}, %s, func(i int) (err error) {\nswitch i {\n%s\n}\nreturn err\n})\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n},\n",
		strings.Join(declared, "\n"), strings.Join(names, ", "), optional, strings.Join(cases, "\n"), strings.Join(vals, ", "))
	fmt.Fprintf(out, "Encode: func(results []any) []any {\nreturn []any{%s}\n},\n", strings.Join(encoded, ", "))
	if len(results) > 0 {
		fmt.Fprintf(out, "Results: func(in *rlr.Tokens) ([]any, error) {\n%s\nerr := rlr.DecodeResults(in, %d, func(i int) (err error) {\nswitch i {\n%s\n}\nreturn err\n})\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n},\n",
			strings.Join(declaredResults, "\n"), len(results), strings.Join(decoded, "\n"), strings.Join(results, ", "))
	}
	out.WriteString("},\n")
}

// persistent reports whether the program declares an entity, a stream, or a reactor, for which the generated program opens the store.
func (e *emitter) persistent() bool {
	return len(e.entities())+len(e.streams()) > 0
}

// decoder returns the Go function that decodes the JSON form of a boundary value of a type.
func (e *emitter) decoder(t syntax.Type) string {
	g := e.goType(t)
	switch t := t.(type) {
	case *syntax.Named:
		if isError(t) && builtinName(t) == "Error!" {
			return "rlr.DecodeError"
		}
		if isError(t) {
			return fmt.Sprintf("func(in *rlr.Tokens) (rlr.RitchieError, error) {\nreturn rlr.DecodeErrorOf(in, %s)\n}", e.errorID(t))
		}
		switch builtinName(t) {
		case "Int", "Int64", "Int8", "Int16", "Int32":
			return "rlr.DecodeInt[" + g + "]"
		case "Float":
			return "rlr.DecodeFloat"
		case "Bool":
			return "rlr.DecodeBool"
		case "Byte":
			return "rlr.DecodeByte"
		case "String":
			return "rlr.DecodeString"
		case "Decimal", "Date", "Time", "DateTime", "Duration", "BitSet", "UUId":
			return "rlr.Decode" + builtinName(t)
		}
		if e.entityOf(t) != nil {
			return "rlr.DecodeUUId"
		}
		if en := e.structOf(t); en != nil {
			return e.structDecoder(en)
		}
		if en := e.enumOf(t); en != nil {
			return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn rlr.DecodeEnum[%[1]s](in, []string%s)\n}", g, strings.TrimPrefix(e.memberNames(en.Decl.(*syntax.Enum)), "[...]string"))
		}
	case *syntax.Array:
		if isBytes(t) && t.Length == nil {
			return "rlr.DecodeBytes"
		}
		if t.Length == nil {
			return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn rlr.DecodeArray(in, %s)\n}", g, e.decoder(t.Elem))
		}
		return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn rlr.DecodeFixed(in, %s, %s)\n}", g, syntax.Print(t.Length), e.decoder(t.Elem))
	case *syntax.Dict:
		if e.projected(t.Key) {
			return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn rlr.DecodeKeyed(in, %s, %s, %s)\n}", g, e.projectFn(t.Key), e.decoder(t.Key), e.decoder(t.Value))
		}
		return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn rlr.DecodeDict(in, %s, %s)\n}", g, e.decoder(t.Key), e.decoder(t.Value))
	case *syntax.Nullable:
		return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn %s(in, %s)\n}", g, e.nullable(t).decode, e.decoder(t.Elem))
	}
	e.internal(e.at, fmt.Sprintf("a service method takes %s, which the boundary check accepts and which has no decoder", syntax.Print(t)))
	return "nil"
}

// structDecoder returns the name of the Go function that decodes the JSON object of a struct value, every field of which the object holds, reading each field as the text reaches it and writing the function once per struct so that a recursive struct decodes through it.
func (e *emitter) structDecoder(en *resolve.Entry) string {
	g := typeName(en.Module, en.Name)
	name := decoderName(en.Module, en.Name)
	if e.decoding[en] {
		return name
	}
	e.decoding[en] = true
	var names, cases []string
	for i, f := range e.p.Fields(en) {
		names = append(names, strconv.Quote(f.Name))
		cases = append(cases, fmt.Sprintf("case %d:\nv.%s, err = %s(in)", i, fieldName(f.Name), e.decoder(e.t.Type(f.Type))))
	}
	fmt.Fprintf(&e.decls, "func %s(in *rlr.Tokens) (v %s, err error) {\nerr = rlr.DecodeObject(in, []string{%s}, nil, func(i int) (err error) {\nswitch i {\n%s\n}\nreturn err\n})\nreturn v, err\n}\n\n", name, g, strings.Join(names, ", "), strings.Join(cases, "\n"))
	return name
}
