package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"
)

// Classification is judge call 1's map of the commit: which files serve
// which bounded context, which storage each context owns, and which files
// support the system without belonging to a context.
type Classification struct {
	Contexts []struct {
		Name    string   `json:"name"`
		Files   []string `json:"files"`
		Storage []struct {
			Kind string `json:"kind"` // table, entity, state, or handle
			Name string `json:"name"`
		} `json:"storage"`
	} `json:"contexts"`
	Support []struct {
		File string `json:"file"`
		Role string `json:"role"`
	} `json:"support"`
}

// Check is the result of one fitness function.
type Check struct {
	ID         string   `json:"id"`
	Pass       bool     `json:"pass"`
	Detail     string   `json:"detail"`
	Violations []string `json:"violations,omitempty"`
}

// Fitness is records/S<k>/fitness-<run>.json.
type Fitness struct {
	Checks []Check  `json:"checks"`
	Points float64  `json:"points"`
	Access *Summary `json:"access,omitempty"`
}

// Summary is the access map as the judge reads it, by context.
type Summary struct {
	Contexts []ContextAccess     `json:"contexts"`
	Support  []SupportAccess     `json:"support,omitempty"`
	Edges    map[string][]string `json:"contextDependencies,omitempty"`
	Writers  map[string][]string `json:"storageWriters,omitempty"`
}

// ContextAccess is one context's files and the storage it owns.
type ContextAccess struct {
	Name  string   `json:"name"`
	Files []string `json:"files"`
	Owns  []string `json:"owns,omitempty"`
}

// SupportAccess is the storage a supporting file touches.
type SupportAccess struct {
	File    string   `json:"file"`
	Role    string   `json:"role"`
	Storage []string `json:"storage,omitempty"`
}

// codeExt are the extensions of code, as against configuration.
var codeExt = []string{".ri", ".rs", ".ts", ".tsx", ".mts", ".cts"}

// classifiable lists the source files the judge assigns: every code file
// of the language that is not a test or a type declaration file.
func classifiable(tree string, l Language) []string {
	var out []string
	for _, f := range sources(tree, l) {
		code := false
		for _, e := range codeExt {
			code = code || strings.HasSuffix(f, e)
		}
		if code && !isTestPath(f) && !strings.HasSuffix(f, ".d.ts") {
			out = append(out, f)
		}
	}
	return out
}

// fitness evaluates H1–H3 on the exported tree of the judged commit, from
// the access map the classification gives the files of.
func fitness(lang, tree string, m *Metrics, cl *Classification, files []string, bd *Boundaries) Fitness {
	var f Fitness
	add := func(c Check) { f.Checks = append(f.Checks, c) }

	add(Check{ID: "H1", Pass: m.Test.Status == "pass",
		Detail: fmt.Sprintf("test.sh %s, %d passed, %d failed", m.Test.Status, m.Test.Passed, m.Test.Failed)})

	ctxOf := map[string][]string{}
	owner := map[string][]string{} // storage name → contexts that own it
	var storage []string
	nested := nestedStates(lang, tree, files, cl)
	for _, c := range cl.Contexts {
		for _, file := range c.Files {
			if !contains(ctxOf[file], c.Name) {
				ctxOf[file] = append(ctxOf[file], c.Name)
			}
		}
		for _, s := range c.Storage {
			key := storageKey(s.Kind, s.Name)
			if nested[key] {
				continue // part of the state that holds it
			}
			if !contains(owner[key], c.Name) {
				owner[key] = append(owner[key], c.Name)
			}
			if !contains(storage, key) {
				storage = append(storage, key)
			}
		}
	}
	acc := accessMap(lang, tree, files, storage)
	qualify(acc, cl, owner, ctxOf)

	// H2: parts that must be separate depend on each other without a
	// cycle.
	edges, evidence := contextGraph(acc, ctxOf)
	for a, tos := range edges {
		for b := range tos {
			if !bd.separate(a, b) {
				delete(tos, b)
			}
		}
	}
	h2 := Check{ID: "H2"}
	for _, cyc := range cycles(edges) {
		v := strings.Join(cyc, " <-> ")
		for i := range cyc {
			for _, e := range evidence[cyc[i]+" -> "+cyc[(i+1)%len(cyc)]] {
				v += "; " + e
			}
		}
		h2.Violations = append(h2.Violations, v)
	}
	h2.Pass = len(h2.Violations) == 0
	h2.Detail = "dependency cycles between parts that must be separate, by the names their files use"
	add(h2)

	// H3: no unit of code (function or method) touches storage of two parts
	// that must be separate, and none in a file of one part touches the
	// storage of a part that must be separate from it; no storage is owned
	// by two such parts. Creating a table (schema code) is not a touch.
	h3 := Check{ID: "H3"}
	var owned []string
	for key := range owner {
		owned = append(owned, key)
	}
	sort.Strings(owned)
	for _, key := range owned {
		if _, _, ok := bd.anySeparate(owner[key], owner[key]); ok {
			h3.Violations = append(h3.Violations, fmt.Sprintf("%s is owned by %s", key, strings.Join(owner[key], " and ")))
		}
	}
	for _, file := range files {
		mine := ctxOf[file]
		if len(mine) == 0 {
			continue // entry and wiring code constructs every context
		}
		for _, u := range acc.Files[file].Units {
			by := map[string][]string{}
			var ctxs []string
			for _, st := range u.Storage {
				if _, _, shared := bd.anySeparate(owner[st.Name], owner[st.Name]); st.Mode == "define" || shared {
					continue // schema code, or shared storage reported above
				}
				for _, o := range owner[st.Name] {
					if len(by[o]) == 0 {
						ctxs = append(ctxs, o)
					}
					by[o] = append(by[o], st.Name)
				}
			}
			sort.Strings(ctxs)
			where := fmt.Sprintf("%s:%d %s", file, u.Line, u.Name)
			_, _, mixed := bd.anySeparate(ctxs, ctxs)
			_, _, foreign := bd.anySeparate(mine, ctxs)
			switch {
			case mixed:
				var parts []string
				for _, c := range ctxs {
					parts = append(parts, fmt.Sprintf("%s (%s)", c, strings.Join(by[c], ", ")))
				}
				h3.Violations = append(h3.Violations, where+" touches storage of "+strings.Join(parts, " and "))
			case len(ctxs) == 1 && len(mine) == 1 && foreign:
				h3.Violations = append(h3.Violations, fmt.Sprintf("%s (%s) touches %s of %s", where, mine[0], strings.Join(by[ctxs[0]], ", "), ctxs[0]))
			}
		}
	}
	h3.Pass = len(h3.Violations) == 0
	h3.Detail = "functions or methods touching storage of parts that must be separate"
	add(h3)

	pass := 0
	for _, c := range f.Checks {
		if c.Pass {
			pass++
		}
	}
	f.Points = 10 * float64(pass) / float64(len(f.Checks))
	f.Access = summarize(cl, acc, owner, edges, evidence, ctxOf)
	return f
}

// qualify resolves storage names that several files declare (two structs
// called Inner, say) to the declaring file: a context owns the one its own
// files declare, and a file touches the one it declares itself.
func qualify(acc Access, cl *Classification, owner map[string][]string, ctxOf map[string][]string) {
	declarers := map[string][]string{}
	for f, fa := range acc.Files {
		for _, n := range fa.Declares {
			declarers[n] = append(declarers[n], f)
		}
	}
	ambiguous := map[string]bool{}
	for name := range owner {
		if len(declarers[name]) > 1 {
			ambiguous[name] = true
		}
	}
	if len(ambiguous) == 0 {
		return
	}
	for name := range ambiguous {
		delete(owner, name)
	}
	for _, c := range cl.Contexts {
		for _, s := range c.Storage {
			name := storageKey(s.Kind, s.Name)
			if !ambiguous[name] {
				continue
			}
			for _, f := range c.Files {
				if contains(declarers[name], f) {
					key := name + "@" + f
					if !contains(owner[key], c.Name) {
						owner[key] = append(owner[key], c.Name)
					}
				}
			}
		}
	}
	// A part that lists the name and has several files declaring it claims
	// each of them; where another part claims the same file, the first
	// part's listing is explained by its other file.
	declaring := func(part, name string) int {
		n := 0
		for _, c := range cl.Contexts {
			if c.Name == part {
				for _, f := range c.Files {
					if contains(declarers[name], f) {
						n++
					}
				}
			}
		}
		return n
	}
	for key, parts := range owner {
		name, _, ok := strings.Cut(key, "@")
		if !ok || !ambiguous[name] || len(parts) < 2 {
			continue
		}
		var kept []string
		for _, part := range parts {
			if declaring(part, name) == 1 {
				kept = append(kept, part)
			}
		}
		if len(kept) > 0 {
			owner[key] = kept
		}
	}
	rename := func(f string, list []StorageUse) []StorageUse {
		var out []StorageUse
		for _, u := range list {
			if ambiguous[u.Name] {
				if !contains(declarers[u.Name], f) {
					continue // another file's type of the same name; unresolved
				}
				u.Name += "@" + f
			}
			out = append(out, u)
		}
		return out
	}
	for f, fa := range acc.Files {
		fa.Storage = rename(f, fa.Storage)
		for i := range fa.Units {
			fa.Units[i].Storage = rename(f, fa.Units[i].Storage)
		}
	}
}

func verb(mode string) string {
	return map[string]string{"read": "reads", "write": "writes", "define": "creates", "use": "uses"}[mode]
}

// storageKey is the name the access map knows a storage item by: SQL
// table names in lower case, other names as written.
func storageKey(kind, name string) string {
	if kind == "table" {
		return strings.ToLower(name)
	}
	return strings.TrimSuffix(strings.TrimSuffix(strings.TrimSpace(name), "~>"), "!")
}

// summarize arranges the access map by context for the judge.
func summarize(cl *Classification, acc Access, owner map[string][]string,
	edges map[string]map[string]int, evidence map[string][]string, ctxOf map[string][]string) *Summary {
	s := &Summary{Edges: map[string][]string{}, Writers: map[string][]string{}}
	for _, c := range cl.Contexts {
		ca := ContextAccess{Name: c.Name, Files: c.Files}
		for key, os := range owner {
			if contains(os, c.Name) {
				ca.Owns = append(ca.Owns, key)
			}
		}
		sort.Strings(ca.Owns)
		s.Contexts = append(s.Contexts, ca)
	}
	for _, sp := range cl.Support {
		sa := SupportAccess{File: sp.File, Role: sp.Role}
		if fa := acc.Files[sp.File]; fa != nil {
			for _, u := range fa.Storage {
				sa.Storage = append(sa.Storage, verb(u.Mode)+" "+u.Name)
			}
		}
		s.Support = append(s.Support, sa)
	}
	for a, tos := range edges {
		for b := range tos {
			s.Edges[a+" -> "+b] = evidence[a+" -> "+b]
		}
	}
	// Which units change each storage item: writes for tables, uses for
	// entities, state types, and handles (whose reads and writes the
	// scanner cannot tell apart).
	for file, fa := range acc.Files {
		for _, u := range fa.Units {
			for _, st := range u.Storage {
				if st.Mode == "write" || st.Mode == "use" {
					s.Writers[st.Name] = append(s.Writers[st.Name], fmt.Sprintf("%s:%d %s", file, u.Line, u.Name))
				}
			}
		}
	}
	for k := range s.Writers {
		sort.Strings(s.Writers[k])
		if len(s.Writers[k]) > 25 {
			s.Writers[k] = append(s.Writers[k][:25], fmt.Sprintf("and %d more", len(s.Writers[k])-25))
		}
	}
	return s
}

var genericName = map[string]bool{"store": true, "pool": true, "repo": true, "client": true,
	"conn": true, "connection": true, "database": true, "storage": true, "data": true, "table": true, "db": true}

// checkClassification rejects a classification that leaves a source file
// unassigned, names a file that is not a source file of the tree, owns
// storage the code does not have, or leaves a table or entity the code
// declares without an owner.
func checkClassification(lang, tree string, files []string, cl *Classification, bd *Boundaries) error {
	seen := map[string]bool{}
	for _, c := range cl.Contexts {
		if !contains(bd.Parts, c.Name) {
			return fmt.Errorf("%q is not one of the parts given; use the part names exactly: %s", c.Name, strings.Join(bd.Parts, "; "))
		}
		for _, f := range c.Files {
			if !contains(files, f) {
				return fmt.Errorf("context %s: %q is not a source file of the commit; use paths exactly as listed", c.Name, f)
			}
			seen[f] = true
		}
	}
	for _, s := range cl.Support {
		if !contains(files, s.File) {
			return fmt.Errorf("support: %q is not a source file of the commit; use paths exactly as listed", s.File)
		}
		seen[s.File] = true
	}
	for _, f := range files {
		if !seen[f] {
			return fmt.Errorf("file %s is in no context and not in support", f)
		}
	}
	acc := accessMap(lang, tree, files, nil)
	all := ""
	for _, f := range files {
		c, _ := splitSource(lang, read(tree, f))
		all += c + "\n"
	}
	owned := map[string]bool{}
	for _, c := range cl.Contexts {
		for _, s := range c.Storage {
			key := storageKey(s.Kind, s.Name)
			owned[key] = true
			switch {
			// Storage other than tables is found by searching the code for
			// its name, so a plain word that is a variable name, such as db,
			// would match unrelated code. A table, an entity, and a declared
			// type keep their own names however plain: a table is found by
			// its SQL, an entity by its sigil, and a type name is
			// capitalised, so it does not match lower-case variables.
			case s.Kind != "table" && s.Kind != "entity" && !declaredType(acc, s.Name) &&
				genericName[strings.ToLower(strings.TrimLeft(s.Name, "$@%"))]:
				return fmt.Errorf("context %s: storage %q is a generic word; give the specific name", c.Name, s.Name)
			case strings.HasSuffix(strings.TrimSpace(s.Name), "~>"):
				return fmt.Errorf("context %s: %q is an event stream, which is not storage", c.Name, s.Name)
			case s.Kind == "table":
				if _, ok := acc.Tables[key]; !ok {
					return fmt.Errorf("context %s: table %q is created by no CREATE TABLE in the code", c.Name, s.Name)
				}
			default:
				if !nameRef(s.Name).MatchString(all) {
					return fmt.Errorf("context %s: storage %q does not occur in the code (outside comments and strings)", c.Name, s.Name)
				}
			}
		}
	}
	// Every unowned item is named at once, with the entry to add, so a
	// retry can correct all of them.
	var unowned []string
	for t, f := range acc.Tables {
		if !owned[t] {
			unowned = append(unowned, fmt.Sprintf("table %s (created in %s) is owned by no context; add {\"kind\":\"table\",\"name\":%q} to the storage of the part whose records it holds", t, f, t))
		}
	}
	if lang == "ritchie" {
		for _, f := range files {
			for _, n := range acc.Files[f].Declares {
				if strings.HasPrefix(n, "$") && ritchieEntityDecl(n).MatchString(read(tree, f)) && !owned[n] {
					unowned = append(unowned, fmt.Sprintf("entity %s (declared in %s) is owned by no context; add {\"kind\":\"entity\",\"name\":%q} to the storage of the part whose records it holds", n, f, n))
				}
			}
		}
	}
	if len(unowned) > 0 {
		sort.Strings(unowned)
		return errors.New(strings.Join(unowned, "; "))
	}
	return nil
}

func ritchieEntityDecl(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `\s*\{`)
}

var stateDecl = regexp.MustCompile(`\b(?:struct|class)\s+([A-Za-z_]\w*)`)

// nestedStates finds the state types the classification lists that are
// fields of another listed state type: they are part of the outer state,
// not storage of their own.
func nestedStates(lang, tree string, files []string, cl *Classification) map[string]bool {
	listed := map[string]bool{}
	for _, c := range cl.Contexts {
		for _, s := range c.Storage {
			if s.Kind == "state" {
				listed[storageKey(s.Kind, s.Name)] = true
			}
		}
	}
	nested := map[string]bool{}
	if len(listed) < 2 {
		return nested
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(tree, f))
		if err != nil {
			continue
		}
		code, _ := splitSource(lang, string(b))
		for _, m := range stateDecl.FindAllStringSubmatchIndex(code, -1) {
			outer := code[m[2]:m[3]]
			if !listed[outer] {
				continue
			}
			end := bodyEnd(code, m[1])
			if end < 0 {
				continue
			}
			body := code[m[1]:end]
			for inner := range listed {
				if inner != outer && regexp.MustCompile(`\b`+regexp.QuoteMeta(inner)+`\b`).MatchString(body) {
					nested[inner] = true
				}
			}
		}
	}
	return nested
}

// declaredType reports whether some file declares name as a type, which
// the name's capital initial tells apart from a variable or function.
func declaredType(acc Access, name string) bool {
	name = strings.TrimSpace(name)
	if name == "" || !unicode.IsUpper(rune(name[0])) {
		return false
	}
	for _, fa := range acc.Files {
		if slices.Contains(fa.Declares, name) {
			return true
		}
	}
	return false
}
