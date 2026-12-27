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

// Options are the build inputs of one generation.
type Options struct {
	Main         *syntax.Func
	Publication  string
	Publications map[string]string
	Route        string
	EveryCopy    bool
}

// Unit is one resident unit of the application with its methods in declaration order and the units its methods call.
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

// Units derives the inventory of a checked kernel program.
func Units(p *check.Program, opts Options) Inventory {
	return (&program{}).emitter(p, opts, mainHome).inventory()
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

// closure returns the modules that the root modules reach.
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

// reached returns the Locators of the services and entities that the routines call.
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

// remote reports whether a call of a callee from the routine crosses a unit boundary.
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

// locatorOf returns the Locator of a service.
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

// serviceCall writes a call of a service method whose response the caller obtains at the call.
func (f *fn) serviceCall(x *syntax.ServiceCall, keep bool) attempt {
	callee := f.e.p.CalleeOf(x).Func()
	results := f.e.p.Results(x)
	a := attempt{err: f.temp(), callee: callee}
	values := "_"
	if keep && len(results) > 0 {
		values = f.temp()
	}
	_, vs := f.sentArgs(x.Args, callee)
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

// application writes the application of a program with resident units and the main function.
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
	fmt.Fprintf(out, "func application() rlr.Application {\nreturn rlr.Application{Module: %q, Main: %s, Gated: %t, Units: rlr.Units([]func() rlr.UnitSpec{\n", module, main, e.gated())
	for _, u := range inv.Units {
		fmt.Fprintf(out, "%s,\n", unitName(u.Module, u.Name))
	}
	out.WriteString("})}\n}\n\n")
}

// unit writes the function that returns the specification of one unit of the application.
func (e *emitter) unit(u *Unit) {
	var out strings.Builder
	switch {
	case u.Entity != nil:
		e.entityUnit(&out, u)
	case u.Query != nil:
		fmt.Fprintf(&out, "{Locator: %s, Module: %q, Kind: \"query\", Route: %q, Methods: %s.Operations()}", locator(u.Locator), u.Module, u.Route, queryVar(u.Query))
	case u.Stream != nil:
		e.streamUnit(&out, u)
	default:
		calls := make([]string, len(u.Calls))
		for i, c := range u.Calls {
			calls[i] = locator(c)
		}
		fmt.Fprintf(&out, "{Locator: %s, Module: %q, Kind: \"service\", Route: %q, Calls: []rlr.Locator{%s}, Methods: []rlr.Method{\n", locator(u.Locator), u.Module, u.Route, strings.Join(calls, ", "))
		for _, m := range u.Methods {
			e.method(&out, m, nil)
			e.accepting(&out, m)
		}
		out.WriteString("}}")
	}
	fmt.Fprintf(&e.decls, "//go:noinline\nfunc %s() rlr.UnitSpec {\nreturn rlr.UnitSpec%s\n}\n\n", unitName(u.Module, u.Name), out.String())
}

// wiring writes the main function of a program that declares an entity, a stream, or a consumer.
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
	out.WriteString("log, err := stream.Bind(st, &app)\nprepared(\"prepare the event log\", err)\n")
	e.connect(out)
	e.opened(out)
	if queries := e.queries(); len(queries) > 0 {
		out.WriteString("for _, query := range []*view.Unit{\n")
		for _, d := range queries {
			fmt.Fprintf(out, "%s,\n", queryVar(e.t.Of(d)))
		}
		out.WriteString("} {\nquery.Open(st)\n}\n")
	}
	out.WriteString("log.Dispatch(&app)\n")
	out.WriteString("app.Close = func() {\nlog.Stop()\nif err := st.Close(); err != nil {\nos.Stderr.WriteString(\"ritchie runtime: cannot close the data of the program at \" + path + \": \" + err.Error() + \"\\n\")\n}\n}\n")
	out.WriteString("rlr.Start(app)\n}\n\n")
}

// method writes the published form of one method of a unit.
func (e *emitter) method(out *strings.Builder, m *syntax.Func, entity *resolve.Entry) {
	e.at = m
	var args, params []string
	for i, p := range m.Params {
		t := e.t.Type(p.Type)
		args = append(args, fmt.Sprintf("args[%d].(%s)", i, e.goType(t)))
		if check.Consumer(m) {
			continue
		}
		param := fmt.Sprintf("{Name: %q, Decode: %s", p.Name, e.anyDecoder(t))
		if p.Default != nil {
			f := &fn{e: e, out: &strings.Builder{}, module: m.Where().File.Module}
			f.push()
			value := f.values([]syntax.Expr{p.Default}, []syntax.Type{t})[0]
			param += fmt.Sprintf(", Default: func() any {\n%svar v %s = %s\nreturn v\n}", f.out.String(), e.goType(t), value)
		}
		params = append(params, "rlr.Param"+param+"}")
	}
	fmt.Fprintf(out, "{Name: %q, Mutates: %t, Private: %t,\n", m.Name, e.p.Marks.Mutates(m), check.Consumer(m))
	if entity != nil {
		body := fmt.Sprintf("func(inv rlr.Invocation, args []any) ([]any, error) {\n%s\n}", e.entityMethod(entity, m))
		if e.reader(m) {
			name := readerName(entity.Module, entity.Name, m.Name)
			fmt.Fprintf(&e.decls, "//go:noinline\nfunc %s%s\n\n", name, strings.TrimPrefix(body, "func"))
			body = name
		}
		fmt.Fprintf(out, "Invoke: %s,\n", body)
	} else {
		results := resultNames(len(m.Results))
		fmt.Fprintf(out, "Invoke: func(inv rlr.Invocation, args []any) ([]any, error) {\n%s := %s(%s)\nif err != nil {\nreturn nil, err\n}\nreturn []any{%s}, nil\n},\n",
			strings.Join(append(results, "err"), ", "), e.funcName(m), strings.Join(append([]string{invocation}, args...), ", "), strings.Join(results, ", "))
	}
	if check.Consumer(m) {
		out.WriteString("},\n")
		return
	}
	form, decode := e.resultCodec(m)
	fmt.Fprintf(out, "Decode: rlr.Params(%s),\nEncode: %s,\n", strings.Join(params, ", "), form)
	if decode != "nil" {
		fmt.Fprintf(out, "Results: %s,\n", decode)
	}
	out.WriteString("},\n")
}

// anyDecoder returns the Go decoder of the JSON form of a boundary value of a type, whose result is an any.
func (e *emitter) anyDecoder(t syntax.Type) string {
	return "rlr.Boxed[" + e.goType(t) + "](" + e.decoder(t) + ")"
}

// resultCodec returns the Go functions that encode and decode the results of a method.
func (e *emitter) resultCodec(m *syntax.Func) (form, decode string) {
	var forms, decoders []string
	for _, r := range m.Results {
		t := e.t.Type(r)
		shown := "nil"
		if !e.plainDisplay(t) {
			shown = "rlr.Shown(" + e.embedFn(t) + ")"
		}
		forms = append(forms, shown)
		decoders = append(decoders, e.anyDecoder(t))
	}
	if len(decoders) == 0 {
		return "rlr.Forms()", "nil"
	}
	return "rlr.Forms(" + strings.Join(forms, ", ") + ")", "rlr.Returned(" + strings.Join(decoders, ", ") + ")"
}

// persistent reports whether the program declares an entity, a stream, or a consumer.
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
			return e.decodeInto(t, "rlr.DecodeBytes(in)")
		}
		if t.Length == nil {
			return e.decodeInto(t, "rlr.DecodeArray(in, "+e.decoder(t.Elem)+")")
		}
		return e.decodeInto(t, "rlr.DecodeFixed(in, "+syntax.Print(t.Length)+", "+e.decoder(t.Elem)+")")
	case *syntax.Dict:
		if e.projected(t.Key) {
			return e.decodeInto(t, "rlr.DecodeKeyed(in, "+e.projectFn(t.Key)+", "+e.decoder(t.Key)+", "+e.decoder(t.Value)+")")
		}
		return e.decodeInto(t, "rlr.DecodeDict(in, "+e.decoder(t.Key)+", "+e.decoder(t.Value)+")")
	case *syntax.Nullable:
		return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nreturn %s(in, %s)\n}", g, e.nullable(t).decode, e.decoder(t.Elem))
	}
	e.internal(e.at, fmt.Sprintf("a service method takes %s, which the boundary check accepts and which has no decoder", syntax.Print(t)))
	return "nil"
}

// decodeInto returns the Go decoder of a collection type from the call that decodes its Go slice or Go map.
func (e *emitter) decodeInto(t syntax.Type, call string) string {
	return fmt.Sprintf("func(in *rlr.Tokens) (%s, error) {\nv, err := %s\nreturn %s(v), err\n}", e.goType(t), call, constructor(t))
}

// structDecoder returns the name of the Go function that decodes the JSON object of a struct value.
func (e *emitter) structDecoder(en *resolve.Entry) string {
	g := typeName(en.Module, en.Name)
	name := decoderName(e.home, en.Module, en.Name)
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
