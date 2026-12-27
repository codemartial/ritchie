// Package gen maps the kernel forms of a checked kernel program to Go source that
// realizes them, with rlr as the fixed part of every generated program.
package gen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/builtin"
	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/parallel"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
)

// emitter holds the state of one generation of the code of a home module, or of the main package.
type emitter struct {
	*program
	p       *check.Program
	t       *resolve.Table
	home    string
	decls   strings.Builder
	helpers strings.Builder
	helped  map[string]bool
	locs    []string
	serial  int
	at      syntax.Node
	diags   []diagnostics.Record
	opts    Options
	modes   *check.Modes

	decoding map[*resolve.Entry]bool
	fault    error
}

// program holds the declared error types and the indexes of the methods that the runtime looks up.
type program struct {
	errors     []*resolve.Entry
	errorAt    map[*resolve.Entry]int
	messages   map[*syntax.Func]bool
	invariants map[*resolve.Entry]*syntax.Func
	readers    map[*resolve.Entry]bool
	later      map[variable][]use
	persisted  map[*resolve.Entry]bool
	served     bool
}

const mainHome = "0"

// emitter returns an emitter for the code of a home under the options.
func (g *program) emitter(p *check.Program, opts Options, home string) *emitter {
	e := &emitter{program: g, p: p, t: p.Table, home: home, opts: opts, decoding: map[*resolve.Entry]bool{}, helped: map[string]bool{}}
	if !opts.EveryCopy {
		e.modes = p.Modes
	}
	return e
}

// Program returns the Go source of a checked kernel program built under the options, or the internal error of a defect.
func Program(p *check.Program, opts Options) (*Output, error) {
	p.Settle()
	g := &program{errorAt: map[*resolve.Entry]int{}}
	var modules []string
	files := map[string][]*syntax.File{}
	for _, f := range p.Files {
		name := f.File.Module
		if files[name] == nil {
			modules = append(modules, name)
		}
		files[name] = append(files[name], f)
		for _, d := range f.Decls {
			if d, ok := d.(*syntax.Error); ok {
				en := p.Table.Of(d)
				g.errorAt[en] = len(g.errors)
				g.errors = append(g.errors, en)
			}
		}
	}
	root := g.emitter(p, opts, mainHome)
	root.index()
	g.persisted = root.storedStructs()
	inv := root.inventory()
	g.served = len(inv.Units) > 0
	units := map[string][]*Unit{}
	for _, u := range inv.Units {
		units[u.Module] = append(units[u.Module], u)
	}
	homes := make([]*emitter, len(modules))
	parallel.Do(len(modules), func(i int) {
		homes[i] = g.emitter(p, opts, modules[i])
		homes[i].module(files[modules[i]], units[modules[i]])
	})
	root.main(inv)
	for _, e := range append(homes, root) {
		if e.fault != nil {
			return nil, e.fault
		}
		if len(e.diags) > 0 {
			diagnostics.Sort(e.diags)
			d := e.diags[0]
			return nil, fmt.Errorf("internal error: %s:%d:%d: %s, which the limits pass did not reject", d.Path, d.Span.Start.Line, d.Span.Start.Column, d.Message)
		}
	}
	names := make(map[string]string, len(modules))
	for _, m := range modules {
		names[esc(m)] = m
	}
	out := &Output{Modules: make([]Code, len(modules))}
	parallel.Do(len(modules), func(i int) { out.Modules[i] = scan(modules[i], homes[i].decls.String(), names) })
	out.Main = scan(mainHome, root.decls.String(), names)
	return out, nil
}

// module writes the declarations of a module, the specifications of its units, and the registration of its locations.
func (e *emitter) module(files []*syntax.File, units []*Unit) {
	for _, f := range files {
		for _, d := range f.Decls {
			e.declaration(d)
		}
	}
	for _, u := range units {
		e.unit(u)
	}
	e.decls.WriteString(e.helpers.String())
	if len(e.locs) > 0 {
		fmt.Fprintf(&e.decls, "var %s = rlr.RegisterLocations([]rlr.LocationMeta{\n%s,\n})\n\n", locationsName(e.home), strings.Join(e.locs, ",\n"))
	}
}

// main writes the main function of the program, its application, and the registration of its error types.
func (e *emitter) main(inv Inventory) {
	var out strings.Builder
	if len(inv.Units) > 0 {
		e.application(&out, inv)
	} else {
		fmt.Fprintf(&out, "func main() {\nrlr.Run(%s, func() error {\nreturn %s(nil)\n})\n}\n\n", strconv.Quote(e.opts.Main.Where().File.Module), e.funcName(e.opts.Main))
	}
	e.registrations(&out)
	e.decls.WriteString(out.String())
	e.decls.WriteString(e.helpers.String())
}

// registrations writes the init function that registers the error types of the program.
func (e *emitter) registrations(out *strings.Builder) {
	out.WriteString("func init() {\nrlr.RegisterErrorTypes([]rlr.ErrorTypeMeta{\n")
	for _, en := range e.errors {
		d := en.Decl.(*syntax.Error)
		payload := typeName(en.Module, en.Name)
		fmt.Fprintf(out, "{Module: %q, Name: %q", en.Module, en.Name)
		if len(d.Fields) > 0 {
			out.WriteString(", Fields: []rlr.ErrorFieldMeta{")
			for _, f := range d.Fields {
				fmt.Fprintf(out, "{Name: %q, TypeName: %q}, ", f.Name, syntax.Print(f.Type))
			}
			fmt.Fprintf(out, "},\nRender: func(p any) []string {\nv := p.(%s)\nreturn []string{", payload)
			for _, f := range d.Fields {
				fmt.Fprintf(out, "rlr.CanonicalField(%s, %q), ", e.display(e.t.Type(f.Type), "v."+fieldName(f.Name)), en.Module)
			}
			fmt.Fprintf(out, "}\n},\nForm: func(p any) rlr.StructValue { return p.(%s).DisplayForm() }", payload)
			if e.served {
				fmt.Fprintf(out, ",\nDecode: func(in *rlr.Tokens) (any, error) { return %s(in) }", e.structDecoder(en))
			}
		}
		out.WriteString("},\n")
	}
	out.WriteString("})\n}\n\n")
}

// declaration writes the Go declarations of one top-level kernel declaration.
func (e *emitter) declaration(d syntax.Decl) {
	e.at = d
	switch d := d.(type) {
	case *syntax.Func:
		e.routine(d)
	case *syntax.Struct:
		e.record(e.t.Of(d), d.Fields)
	case *syntax.Error:
		en := e.t.Of(d)
		fmt.Fprintf(&e.decls, "const %s = rlr.FirstDeclared + %d\n\n", errorName(en.Module, en.Name), e.errorAt[en])
		if len(d.Fields) > 0 {
			e.record(e.t.Of(d), d.Fields)
		}
	case *syntax.Enum:
		e.enum(e.t.Of(d), d)
	case *syntax.Service, *syntax.Distinct:
	case *syntax.Const:
		e.constant(d)
	case *syntax.Entity:
		e.entity(e.t.Of(d))
		if en := e.t.Of(d); en != nil {
			e.rows(e.t.Lookup(en.Module, resolve.ViewName(en)))
			e.changeStream(en)
		}
	case *syntax.Stream:
		e.stream(e.t.Of(d))
	case *syntax.View:
		e.rows(e.t.Of(d))
	case *syntax.Query:
		e.query(d)
	default:
		panic(fmt.Sprintf("gen: unexpected declaration %T", d))
	}
}

// constant writes the Go variable of a module constant.
func (e *emitter) constant(d *syntax.Const) {
	en := e.t.Of(d)
	t := e.t.Type(d.Type)
	f := &fn{e: e, module: d.Where().File.Module}
	f.push()
	var value string
	body := f.capture(func() { value = e.share(t, f.values([]syntax.Expr{d.Value}, []syntax.Type{t})[0]) })
	g := e.goType(t)
	if body == "" {
		fmt.Fprintf(&e.decls, "var %s %s = %s\n\n", constName(en.Module, en.Name), g, value)
		return
	}
	fmt.Fprintf(&e.decls, "var %s %s = func() %s {\n%sreturn %s\n}()\n\n", constName(en.Module, en.Name), g, g, body, value)
}

// unsupported records a kernel form that the backend does not map, at its origin.
func (e *emitter) unsupported(n syntax.Node) {
	e.limit(n, fmt.Sprintf("%s is not supported by the backend", n.Where().Construct))
}

// internal records the first internal error of the backend.
func (e *emitter) internal(n syntax.Node, message string) {
	if e.fault == nil {
		o := n.Where()
		pos := o.File.Pos(o.Start)
		e.fault = fmt.Errorf("internal error: %s:%d:%d: %s", o.File.Path, pos.Line, pos.Column, message)
	}
}

// limit records a limit of the backend at the origin of a node.
func (e *emitter) limit(n syntax.Node, message string) {
	o := n.Where()
	d := o.File.Record(diagnostics.UnsupportedSyntax, o.Start, o.End, message)
	if !slices.ContainsFunc(e.diags, func(r diagnostics.Record) bool { return r.Span == d.Span && r.Message == d.Message }) {
		e.diags = append(e.diags, d)
	}
}

// record writes the Go struct of a struct or error payload with its display form.
func (e *emitter) record(en *resolve.Entry, fields []*syntax.Field) {
	name := typeName(en.Module, en.Name)
	fmt.Fprintf(&e.decls, "type %s struct {\n", name)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "%s %s\n", fieldName(f.Name), e.goType(e.t.Type(f.Type)))
	}
	e.decls.WriteString("}\n\n")
	fmt.Fprintf(&e.decls, "//go:noinline\nfunc (v %s) DisplayForm() rlr.StructValue {\nreturn rlr.StructValue{Module: %q, Name: %q, Fields: []rlr.Field{", name, en.Module, en.Name)
	for _, f := range fields {
		fmt.Fprintf(&e.decls, "{Name: %q, Value: %s}, ", f.Name, e.display(e.t.Type(f.Type), "v."+fieldName(f.Name)))
	}
	e.decls.WriteString("}}\n}\n\n")
	if e.persisted[en] {
		e.storedMethods(en, fields)
	}
}

// enum writes the Go type of an enum with its constants and its display.
func (e *emitter) enum(en *resolve.Entry, d *syntax.Enum) {
	name := typeName(en.Module, en.Name)
	fmt.Fprintf(&e.decls, "type %s uint32\n\nconst (\n", name)
	for i, m := range d.Members {
		fmt.Fprintf(&e.decls, "%s %s = %d\n", memberName(en.Module, en.Name, m.Name), name, i)
	}
	e.decls.WriteString(")\n\n")
	value := "nil"
	if backed(en) {
		value = "v.Value()"
	}
	fmt.Fprintf(&e.decls, "func (v %s) Form() rlr.EnumValue {\nreturn rlr.EnumValue{Name: %s[v], Value: %s}\n}\n\n", name, e.memberNames(d), value)
	if !backed(en) {
		fmt.Fprintf(&e.decls, "func (v %s) Display(string) string {\nreturn [...]string{", name)
		for _, m := range d.Members {
			fmt.Fprintf(&e.decls, "%q, ", m.Name)
		}
		e.decls.WriteString("}[v]\n}\n\n")
		return
	}
	t := e.p.TypeOf(d.Members[0].Value)
	fmt.Fprintf(&e.decls, "func (v %s) Value() %[2]s {\nreturn [...]%[2]s{", name, e.goType(t))
	for _, m := range d.Members {
		fmt.Fprintf(&e.decls, "%s, ", e.literal(m.Value, t))
	}
	e.decls.WriteString("}[v]\n}\n\n")
}

// memberNames returns the Go array literal of the member names of an enum in declaration order.
func (e *emitter) memberNames(d *syntax.Enum) string {
	var b strings.Builder
	b.WriteString("[...]string{")
	for _, m := range d.Members {
		fmt.Fprintf(&b, "%q, ", m.Name)
	}
	b.WriteString("}")
	return b.String()
}

// location registers the location of a routine of the home module and returns the Go expression of its identifier.
func (e *emitter) location(module, owner, function string) string {
	e.locs = append(e.locs, fmt.Sprintf("{Module: %q, TypeName: %q, Function: %q}", module, owner, function))
	return locationsName(e.home) + "+" + strconv.Itoa(len(e.locs)-1)
}

// funcName is the Go name of a free function or a method.
func (e *emitter) funcName(f *syntax.Func) string {
	en := e.t.Of(f)
	if en.Owner != nil {
		return methodName(en.Owner.Module, en.Owner.Name, en.Name)
	}
	return freeName(en.Module, en.Name)
}

// errorID is the Go expression of the registered type identifier of an error type.
func (e *emitter) errorID(t syntax.Type) string {
	n := t.(*syntax.Named)
	if n.Module == "" && len(builtin.Lookup(builtin.ErrorRow, n.Name)) > 0 {
		return "rlr." + strings.TrimSuffix(n.Name, "!") + ".TypeID()"
	}
	en := e.t.Lookup(n.Module, n.Name)
	if _, declared := e.errorAt[en]; declared {
		return errorName(en.Module, en.Name)
	}
	panic(fmt.Sprintf("gen: unknown error type %s", syntax.Print(t)))
}
