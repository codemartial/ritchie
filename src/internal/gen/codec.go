// This file writes the Go code that appends and reads the stored form of a value,
// and the methods of the struct types and the entity states that hold that code.
package gen

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/resolve"
	"ritchie.dev/internal/syntax"
	"ritchie.dev/rlr"
)

// namesName is the Go name of the variable that holds the member names of the stored form of a struct or an entity.
func namesName(module, name string) string { return "J_d" + esc(module) + "_d" + esc(name) }

// member returns the quoted name with a colon that starts a member of a stored object.
func member(name string) string { return strconv.Quote(name) + ":" }

// storedStructs returns the struct types that a field of an entity of the program reaches.
func (e *emitter) storedStructs() map[*resolve.Entry]bool {
	out := map[*resolve.Entry]bool{}
	var visit func(t syntax.Type)
	visit = func(t syntax.Type) {
		switch t := t.(type) {
		case *syntax.Array:
			visit(t.Elem)
		case *syntax.Dict:
			visit(t.Key)
			visit(t.Value)
		case *syntax.Nullable:
			visit(t.Elem)
		case *syntax.Named:
			en := e.entry(t)
			switch {
			case en == nil || out[en]:
			case en.Kind == resolve.DistinctKind:
				visit(e.t.Type(en.Decl.(*syntax.Distinct).Repr))
			case en.Kind == resolve.StructKind && len(e.p.Fields(en)) <= fieldLimit:
				out[en] = true
				for _, f := range e.p.Fields(en) {
					visit(e.t.Type(f.Type))
				}
			}
		}
	}
	for _, en := range e.entities() {
		for _, f := range resolve.FieldsOf(en.Decl) {
			visit(e.t.Type(f.Type))
		}
	}
	return out
}

const fieldLimit = 256

var scalarKeys = map[string]byte{
	"Int": rlr.KeyInt, "Int64": rlr.KeyInt, "Int8": rlr.KeyInt, "Int16": rlr.KeyInt, "Int32": rlr.KeyInt, "Byte": rlr.KeyInt,
	"Bool": rlr.KeyBool, "Float": rlr.KeyFloat, "Decimal": rlr.KeyDecimal, "String": rlr.KeyText, "BitSet": rlr.KeyText, "UUId": rlr.KeyText,
	"Date": rlr.KeyDate, "Time": rlr.KeyTime, "DateTime": rlr.KeyDateTime, "Duration": rlr.KeyDuration,
}

// keyDescriptor returns the key descriptor of a type, in which a type without a key form has the raw letter.
func (e *emitter) keyDescriptor(t syntax.Type) string {
	open := map[*resolve.Entry]bool{}
	var visit func(t syntax.Type) (string, bool)
	visit = func(t syntax.Type) (string, bool) {
		switch t := t.(type) {
		case *syntax.Nullable:
			d, ok := visit(t.Elem)
			return string(rune(rlr.KeyNullable)) + d, ok
		case *syntax.Array:
			if isBytes(t) {
				return string(rune(rlr.KeyBytes)), true
			}
			d, ok := visit(t.Elem)
			return string(rune(rlr.KeyArray)) + d, ok && futureOf(t.Elem) == nil
		case *syntax.Dict:
			k, kok := visit(t.Key)
			v, vok := visit(t.Value)
			return string(rune(rlr.KeyDict)) + k + v, kok && vok && futureOf(t.Value) == nil
		case *syntax.Named:
			if c, ok := scalarKeys[builtinName(t)]; ok {
				return string(rune(c)), true
			}
			en := e.entry(t)
			switch {
			case en == nil || open[en]:
			case en.Kind == resolve.EnumKind || en.Kind == resolve.EntityKind:
				return string(rune(rlr.KeyText)), true
			case en.Kind == resolve.DistinctKind:
				return visit(e.t.Type(en.Decl.(*syntax.Distinct).Repr))
			case en.Kind == resolve.StructKind:
				open[en] = true
				d, all := string(rune(rlr.KeyStruct)), true
				for _, f := range e.p.Fields(en) {
					part, ok := visit(e.t.Type(f.Type))
					d, all = d+part, all && ok
				}
				delete(open, en)
				return d + string(rune(rlr.KeyEnd)), all
			}
		}
		return "", false
	}
	if d, ok := visit(t); ok {
		return d
	}
	return string(rune(rlr.KeyRaw))
}

// codec holds the counter of the temporaries of one generated method.
type codec struct {
	e *emitter
	n int
}

// temp returns a new Go identifier with a prefix.
func (c *codec) temp(prefix string) string {
	c.n++
	return prefix + strconv.Itoa(c.n)
}

// scalarText returns the Go expression of the escape-free text of a value of a built-in type, or the empty text.
func scalarText(name, x string) string {
	switch name {
	case "Decimal", "Date", "Time", "DateTime", "Duration":
		return "rlr." + name + "Text(" + x + ")"
	case "BitSet", "UUId":
		return x + ".String()"
	}
	return ""
}

// mayFail returns the Go statement that appends through a function that can fail.
func mayFail(buf, call string) string {
	return fmt.Sprintf("if %s, err = %s; err != nil {\nreturn b, err\n}\n", buf, call)
}

// append returns the Go statements that append the stored form of the value x of a type to the buffer buf.
func (c *codec) append(t syntax.Type, x, buf string) string {
	e := c.e
	switch t := t.(type) {
	case *syntax.Named:
		name := builtinName(t)
		switch name {
		case "Int", "Int64", "Int8", "Int16", "Int32", "Byte":
			return fmt.Sprintf("%s = rlr.AppendInt(%[1]s, int64(%s))\n", buf, x)
		case "Bool":
			return fmt.Sprintf("%s = rlr.AppendBool(%[1]s, %s)\n", buf, x)
		case "Float":
			return mayFail(buf, "rlr.AppendFloat("+buf+", "+x+")")
		case "String":
			return mayFail(buf, "rlr.AppendString("+buf+", "+x+")")
		}
		if text := scalarText(name, x); text != "" {
			return fmt.Sprintf("%s = rlr.AppendText(%[1]s, %s)\n", buf, text)
		}
		en := e.entry(t)
		switch {
		case en == nil:
		case en.Kind == resolve.EnumKind:
			return fmt.Sprintf("%s = rlr.AppendText(%[1]s, %s.Form().Name)\n", buf, x)
		case en.Kind == resolve.DistinctKind:
			return c.append(e.t.Type(en.Decl.(*syntax.Distinct).Repr), x, buf)
		case e.persisted[en]:
			return mayFail(buf, x+".AppendJSON("+buf+")")
		}
	case *syntax.Array:
		if futureOf(t.Elem) != nil {
			break
		}
		if isBytes(t) && t.Length == nil {
			return fmt.Sprintf("%s = rlr.AppendBytes(%[1]s, %s)\n", buf, items(x))
		}
		i := c.temp("i")
		return fmt.Sprintf("%[1]s = append(%[1]s, '[')\nfor %[2]s := range %[3]s {\nif %[2]s > 0 {\n%[1]s = append(%[1]s, ',')\n}\n%[4]s}\n%[1]s = append(%[1]s, ']')\n",
			buf, i, items(x), c.append(t.Elem, items(x)+"["+i+"]", buf))
	case *syntax.Dict:
		if futureOf(t.Value) != nil {
			break
		}
		if _, ok := e.projection(t.Key); !ok {
			break
		}
		set, k, v := c.temp("e"), c.temp("k"), c.temp("v")
		head := fmt.Sprintf("for %s, %s := range %s {\n", k, v, items(x))
		if e.projected(t.Key) {
			entry := c.temp("p")
			head = fmt.Sprintf("for _, %s := range %s {\n%s, %s := %[1]s.Key, %[1]s.Val\n", entry, items(x), k, v)
		}
		into := set + ".B"
		return fmt.Sprintf("%[1]s := rlr.NewEntryTexts()\n%[2]s%[3]s = append(%[3]s, `{\"key\":`...)\n%[4]s%[3]s = append(%[3]s, `,\"value\":`...)\n%[5]s%[3]s = append(%[3]s, '}')\n%[1]s.End()\n}\n%[6]s = %[1]s.AppendSorted(%[6]s)\n",
			set, head, into, c.append(t.Key, k, into), c.append(t.Value, v, into), buf)
	case *syntax.Nullable:
		n := e.nullable(t)
		v := c.temp("v")
		if n.boxed {
			return fmt.Sprintf("if %[1]s.IsSome() {\n%[2]s := %[1]s.Value()\n%[3]s} else {\n%[4]s = append(%[4]s, \"null\"...)\n}\n", x, v, c.append(t.Elem, v, buf), buf)
		}
		return fmt.Sprintf("if %[1]s, ok := %[2]s.Get(); ok {\n%[3]s} else {\n%[4]s = append(%[4]s, \"null\"...)\n}\n", v, x, c.append(t.Elem, v, buf), buf)
	}
	return mayFail(buf, "rlr.AppendValue("+buf+", "+e.display(t, x)+")")
}

// read returns the Go statements that read the stored form of a type from r into the place x.
func (c *codec) read(t syntax.Type, x string) string {
	e := c.e
	g := e.goType(t)
	switch t := t.(type) {
	case *syntax.Named:
		name := builtinName(t)
		switch name {
		case "Int", "Int64":
			return x + " = r.Int()\n"
		case "Int8", "Int16", "Int32":
			return x + " = rlr.ReadInt[" + g + "](r)\n"
		case "Byte", "Bool", "Float", "String", "Decimal", "Date", "Time", "DateTime", "Duration", "BitSet", "UUId":
			return x + " = r." + name + "()\n"
		}
		en := e.entry(t)
		switch {
		case en == nil:
		case en.Kind == resolve.EnumKind:
			return fmt.Sprintf("%s = rlr.ReadEnum[%s](r, []string%s)\n", x, g, strings.TrimPrefix(e.memberNames(en.Decl.(*syntax.Enum)), "[...]string"))
		case en.Kind == resolve.DistinctKind:
			return c.read(e.t.Type(en.Decl.(*syntax.Distinct).Repr), x)
		case e.persisted[en]:
			return x + ".ReadJSON(r)\n"
		}
	case *syntax.Array:
		if futureOf(t.Elem) != nil {
			break
		}
		if isBytes(t) && t.Length == nil {
			return x + " = rlr.NewArray(r.Bytes())\n"
		}
		n, v, xs := c.temp("n"), c.temp("v"), c.temp("x")
		fixed := ""
		if t.Length != nil {
			fixed = fmt.Sprintf("r.Fixed(len(%s), %s)\n", xs, syntax.Print(t.Length))
		}
		return fmt.Sprintf("%[1]s := []%[5]s{}\nr.Begin('[')\nfor %[3]s := 0; r.Next(%[3]s, ']'); %[3]s++ {\nvar %[4]s %[5]s\n%[6]s%[1]s = append(%[1]s, %[4]s)\n}\n%[7]s%[2]s = rlr.NewArray(%[1]s)\n",
			xs, x, n, v, e.goType(t.Elem), c.read(t.Elem, v), fixed)
	case *syntax.Dict:
		if futureOf(t.Value) != nil {
			break
		}
		if _, ok := e.projection(t.Key); !ok {
			break
		}
		n, m, k, v, seen := c.temp("n"), c.temp("m"), c.temp("k"), c.temp("v"), c.temp("s")
		xs := c.temp("x")
		put := fmt.Sprintf("%s[%s] = %s", xs, k, v)
		if e.projected(t.Key) {
			put = fmt.Sprintf("rlr.StoreKeyed(%s, %s, %s, %s)", xs, e.project(t.Key, k), k, v)
		}
		return fmt.Sprintf("%[1]s := %[2]s{}\nr.Begin('[')\nfor %[3]s := 0; r.Next(%[3]s, ']'); %[3]s++ {\nvar %[4]s %[5]s\nvar %[6]s %[7]s\nvar %[8]s rlr.Fields\nr.Begin('{')\nfor %[9]s := 0; r.Next(%[9]s, '}'); %[9]s++ {\nswitch r.Member(rlr.EntryNames, %[9]s, &%[8]s) {\ncase 0:\n%[10]scase 1:\n%[11]s}\n}\nr.Complete(&%[8]s, rlr.EntryNames, -1)\n%[12]s\n}\n%[13]s = rlr.NewDict(%[1]s)\n",
			xs, e.mapType(t), n, k, e.goType(t.Key), v, e.goType(t.Value), seen, m, c.read(t.Key, k), c.read(t.Value, v), put, x)
	case *syntax.Nullable:
		n := e.nullable(t)
		v := c.temp("v")
		return fmt.Sprintf("if r.Null() {\n%[1]s = %[2]s\n} else {\nvar %[3]s %[4]s\n%[5]s%[1]s = %[6]s(%[3]s)\n}\n", x, n.none, v, e.goType(t.Elem), c.read(t.Elem, v), n.some)
	}
	return x + " = rlr.ReadWith(r, " + e.decoder(t) + ")\n"
}

// storedMethods writes the methods that append and read the stored form of a struct type.
func (e *emitter) storedMethods(en *resolve.Entry, fields []*syntax.Field) {
	name, names := typeName(en.Module, en.Name), namesName(en.Module, en.Name)
	lits := make([]string, len(fields))
	c := &codec{e: e}
	var app, read strings.Builder
	for i, f := range fields {
		lits[i] = "`" + member(f.Name) + "`"
		t := e.t.Type(f.Type)
		sep := ","
		if i == 0 {
			sep = "{"
		}
		fmt.Fprintf(&app, "b = append(b, `%s%s`...)\n%s", sep, member(f.Name), c.append(t, "v."+fieldName(f.Name), "b"))
		fmt.Fprintf(&read, "case %d:\n%s", i, c.read(t, "v."+fieldName(f.Name)))
	}
	if len(fields) == 0 {
		app.WriteString("b = append(b, '{')\n")
	}
	fmt.Fprintf(&e.decls, "var %s = []string{%s}\n\n", names, strings.Join(lits, ", "))
	fmt.Fprintf(&e.decls, "func (v *%s) AppendJSON(b []byte) ([]byte, error) {\nvar err error\n%sreturn append(b, '}'), err\n}\n\n", name, app.String())
	fmt.Fprintf(&e.decls, "func (v *%[1]s) ReadJSON(r *rlr.Reader) {\nvar seen rlr.Fields\nr.Begin('{')\nfor n := 0; r.Next(n, '}'); n++ {\nswitch r.Member(%[2]s, n, &seen) {\n%[3]s}\n}\nr.Complete(&seen, %[2]s, -1)\n}\n\n",
		name, names, read.String())
}

// stateOrder returns the member names of the stored state of an entity in byte order, with the lifecycle member.
func stateOrder(en *resolve.Entry) []string {
	names := []string{lifeMember}
	for _, f := range resolve.FieldsOf(en.Decl) {
		names = append(names, f.Name)
	}
	slices.Sort(names)
	return names
}

// fieldIndex returns the index of a field of an entity in the member order of its stored state.
func fieldIndex(en *resolve.Entry, field string) int {
	i, _ := slices.BinarySearch(stateOrder(en), field)
	return i
}

// fieldSet returns the Go expression of the set of the indexes of the given fields of an entity.
func fieldSet(en *resolve.Entry, fields []string) string {
	order := stateOrder(en)
	var ks []string
	for _, f := range fields {
		if i, found := slices.BinarySearch(order, f); found {
			ks = append(ks, strconv.Itoa(i))
		}
	}
	return "rlr.FieldsOf(" + strings.Join(ks, ", ") + ")"
}

// widths returns the width in bits of each state member that admits a delta store, and zero for the others.
func (e *emitter) widths(en *resolve.Entry) []uint8 {
	out := make([]uint8, len(stateOrder(en)))
	for _, f := range resolve.FieldsOf(en.Decl) {
		out[fieldIndex(en, f.Name)] = check.DeltaWidth(e.t.Type(f.Type))
	}
	return out
}

// fieldSets returns the Go expressions of the fields that a commit of a method compares and of those it adds to.
func (e *emitter) fieldSets(en *resolve.Entry, m *syntax.Func) (string, string) {
	deltas := e.p.Deltas(m)
	if inv := e.invariant(en); inv != nil {
		checked := e.p.Reads(inv)
		deltas = slices.DeleteFunc(deltas, func(f string) bool { return slices.Contains(checked, f) })
	}
	reads := slices.DeleteFunc(slices.Clone(e.p.Reads(m)), func(f string) bool { return slices.Contains(deltas, f) })
	return fieldSet(en, reads), fieldSet(en, deltas)
}

// stateMethods writes the methods that append and read the stored state of an entity.
func (e *emitter) stateMethods(en *resolve.Entry) {
	name, names := typeName(en.Module, en.Name), namesName(en.Module, en.Name)
	types := map[string]syntax.Type{}
	for _, f := range resolve.FieldsOf(en.Decl) {
		types[f.Name] = e.t.Type(f.Type)
	}
	order := stateOrder(en)
	life := slices.Index(order, lifeMember)
	lits := make([]string, len(order))
	c := &codec{e: e}
	var app, read strings.Builder
	app.WriteString("b = append(b, '{')\n")
	for i, m := range order {
		lits[i] = "`" + member(m) + "`"
		sep := ","
		switch {
		case i == 0:
			sep = ""
		case life == 0 && i == 1:
			sep = ""
			app.WriteString("if v.Life != 0 {\nb = append(b, ',')\n}\n")
		}
		if i == life {
			fmt.Fprintf(&app, "spans[%d] = rlr.Span{}\nif v.Life != 0 {\nb = append(b, `%s%s`...)\nat = len(b)\nb = rlr.AppendInt(b, v.Life)\nspans[%[1]d] = rlr.Span{Start: at, End: len(b)}\n}\n", i, sep, member(m))
			fmt.Fprintf(&read, "case %d:\nv.Life = r.Int()\n", i)
			continue
		}
		fmt.Fprintf(&app, "b = append(b, `%s%s`...)\nat = len(b)\n%sspans[%d] = rlr.Span{Start: at, End: len(b)}\n", sep, member(m), c.append(types[m], "v."+fieldName(m), "b"), i)
		fmt.Fprintf(&read, "case %d:\n%s", i, c.read(types[m], "v."+fieldName(m)))
	}
	fmt.Fprintf(&e.decls, "var %s = []string{%s}\n\n", names, strings.Join(lits, ", "))
	fmt.Fprintf(&e.decls, "func (v *%s) AppendState(b []byte, spans []rlr.Span) ([]byte, error) {\nvar err error\nvar at int\n%sreturn append(b, '}'), err\n}\n\n", name, app.String())
	fmt.Fprintf(&e.decls, "func (v *%[1]s) ReadState(r *rlr.Reader) {\nvar seen rlr.Fields\nr.Begin('{')\nhint := 0\nfor n := 0; r.NextField(n); n++ {\nk := r.Field(%[2]s, hint, &seen)\nhint = k + 1\nswitch k {\n%[3]s}\n}\nr.Complete(&seen, %[2]s, %[4]d)\n}\n\n",
		name, names, read.String(), life)
}
