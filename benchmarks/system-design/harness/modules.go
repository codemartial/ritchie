package main

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Graph is the module structure of one commit: which file belongs to which
// top-level module, the dependencies between modules, the exported symbols
// of each module, the external libraries each file imports, and cycles.
type Graph struct {
	Modules  []string                  `json:"modules"`
	FileMod  map[string]string         `json:"fileModule"`
	Edges    map[string]map[string]int `json:"edges"`
	Exports  map[string]int            `json:"exports"`
	External map[string][]string       `json:"externalByFile"`
	Cycles   [][]string                `json:"cycles"`
}

func (g *Graph) edge(from, to string) {
	if from == to || from == "" || to == "" {
		return
	}
	if g.Edges[from] == nil {
		g.Edges[from] = map[string]int{}
	}
	g.Edges[from][to]++
}

// sources lists the files of a tree with the language's extensions, as
// slash paths relative to dir, leaving out excluded names.
func sources(dir string, l Language) []string {
	var out []string
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		for _, x := range l.Exclude {
			if ok, _ := path.Match(x, d.Name()); ok {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		for _, e := range l.Extensions {
			if strings.HasSuffix(d.Name(), e) {
				out = append(out, rel)
				break
			}
		}
		return nil
	})
	sort.Strings(out)
	return out
}

func read(dir, rel string) string {
	b, _ := os.ReadFile(filepath.Join(dir, rel))
	return string(b)
}

func moduleGraph(lang, dir string, l Language) Graph {
	g := Graph{FileMod: map[string]string{}, Edges: map[string]map[string]int{},
		Exports: map[string]int{}, External: map[string][]string{}}
	files := sources(dir, l)
	switch lang {
	case "ritchie":
		ritchieGraph(&g, dir, files)
	case "rust":
		rustGraph(&g, dir, files)
	case "typescript":
		tsGraph(&g, dir, files)
	}
	set := map[string]bool{}
	for _, m := range g.FileMod {
		set[m] = true
	}
	for m := range set {
		g.Modules = append(g.Modules, m)
	}
	sort.Strings(g.Modules)
	g.Cycles = cycles(g.Edges)
	return g
}

// --- Ritchie ---

var (
	tomlModule  = regexp.MustCompile(`(?m)^\s*([A-Za-z_]\w*)\s*=\s*"([^"]+)"`)
	riQualified = regexp.MustCompile(`\b([a-z_]\w*)::`)
	riString    = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"`)
	riExport    = regexp.MustCompile(`(?m)^(?:[$%]?[A-Z]\w*\.[a-z]\w*\s*\(|@[A-Z]\w*\s*\{|[A-Z]\w*~>\s*\{|%[A-Z]\w*\s*\{[^}]*\bfrom\b|[A-Z]\w*!\s*\{)`)
)

func ritchieGraph(g *Graph, dir string, files []string) {
	type mod struct{ name, root string }
	var mods []mod
	for _, f := range files {
		if !strings.HasSuffix(f, ".ritchie.toml") {
			continue
		}
		text := read(dir, f)
		i := strings.Index(text, "[modules]")
		if i < 0 {
			continue
		}
		body := text[i+len("[modules]"):]
		if j := strings.Index(body, "\n["); j >= 0 {
			body = body[:j]
		}
		for _, m := range tomlModule.FindAllStringSubmatch(body, -1) {
			mods = append(mods, mod{m[1], path.Clean(path.Join(path.Dir(f), m[2]))})
		}
	}
	names := map[string]bool{}
	for _, m := range mods {
		names[m.name] = true
	}
	for _, f := range files {
		if !strings.HasSuffix(f, ".ri") {
			continue
		}
		owner, best := "(none)", -1
		for _, m := range mods {
			if (f == m.root || strings.HasPrefix(f, m.root+"/")) && len(m.root) > best {
				owner, best = m.name, len(m.root)
			}
		}
		if len(mods) == 0 {
			owner = strings.TrimSuffix(f, ".ri")
		}
		g.FileMod[f] = owner
		text := riString.ReplaceAllString(stripCode("ritchie", read(dir, f)), `""`)
		for _, m := range riQualified.FindAllStringSubmatch(text, -1) {
			if names[m[1]] {
				g.edge(owner, m[1])
			}
		}
		g.Exports[owner] += len(riExport.FindAllString(text, -1))
	}
}

// --- Rust ---

var (
	rustPub     = regexp.MustCompile(`(?m)^\s*pub\s+(?:async\s+|unsafe\s+|const\s+)*(?:fn|struct|enum|trait|type|const|static|mod|union)\b`)
	rustPath    = regexp.MustCompile(`\b([a-z_]\w*)::(\w+)?`)
	tomlName    = regexp.MustCompile(`(?m)^\s*name\s*=\s*"([^"]+)"`)
	tomlDepLine = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9_-]+)\s*=`)
)

type rustCrate struct {
	name, root string
	deps       []string
}

func rustCrates(dir string, files []string) []rustCrate {
	var out []rustCrate
	for _, f := range files {
		if path.Base(f) != "Cargo.toml" {
			continue
		}
		text := read(dir, f)
		if !strings.Contains(text, "[package]") {
			continue
		}
		c := rustCrate{root: path.Dir(f)}
		pkg := text[strings.Index(text, "[package]"):]
		if m := tomlName.FindStringSubmatch(pkg); m != nil {
			c.name = strings.ReplaceAll(m[1], "-", "_")
		}
		c.deps = cargoDeps(text)
		out = append(out, c)
	}
	return out
}

var (
	depSection = regexp.MustCompile(`^\[(?:target\..*\.)?(?:workspace\.)?(?:dev-|build-)?dependencies(?:\.([A-Za-z0-9_-]+))?\]$`)
	depKey     = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*(?:=|\.)`)
)

// cargoDeps lists the dependency names of a Cargo.toml in every form:
// [dependencies] keys, dotted keys, [dependencies.x] tables, and target-,
// dev-, build-, and workspace dependency sections.
func cargoDeps(text string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			m := depSection.FindStringSubmatch(strings.ReplaceAll(t, " ", ""))
			in = m != nil && m[1] == ""
			if m != nil && m[1] != "" {
				out = append(out, strings.ReplaceAll(m[1], "-", "_"))
			}
			continue
		}
		if in {
			if m := depKey.FindStringSubmatch(t); m != nil {
				out = append(out, strings.ReplaceAll(m[1], "-", "_"))
			}
		}
	}
	return out
}

// useHeads returns the first path segment of each path that follows
// prefix ("crate::" or "super::"), reading use trees such as
// crate::{a::A, b::{self, B}}.
func useHeads(text, prefix string) []string {
	var out []string
	for i := 0; ; {
		j := strings.Index(text[i:], prefix)
		if j < 0 {
			return out
		}
		k := i + j + len(prefix)
		if i+j > 0 && isIdent(text[i+j-1]) {
			i = k
			continue
		}
		for k < len(text) && text[k] == ' ' {
			k++
		}
		if k < len(text) && text[k] == '{' {
			depth, start := 0, k+1
			for e := k; e < len(text); e++ {
				switch text[e] {
				case '{':
					depth++
				case '}':
					depth--
				}
				if depth == 0 {
					for _, item := range splitTop(text[start:e]) {
						if id := leadIdent(item); id != "" && id != "self" {
							out = append(out, id)
						}
					}
					k = e
					break
				}
			}
		} else if id := leadIdent(text[k:]); id != "" {
			out = append(out, id)
		}
		i = k
	}
}

func isIdent(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

func leadIdent(s string) string {
	s = strings.TrimSpace(s)
	n := 0
	for n < len(s) && isIdent(s[n]) {
		n++
	}
	return s[:n]
}

// splitTop splits s at commas outside braces.
func splitTop(s string) []string {
	var out []string
	depth, start := 0, 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	return append(out, s[start:])
}

var rustStdIO = regexp.MustCompile(`\b(std|tokio)::(fs|net)\b`)

func rustGraph(g *Graph, dir string, files []string) {
	crates := rustCrates(dir, files)
	byName := map[string]rustCrate{}
	for _, c := range crates {
		byName[c.name] = c
	}
	for _, f := range files {
		if !strings.HasSuffix(f, ".rs") {
			continue
		}
		var cr rustCrate
		best := -1
		for _, c := range crates {
			if (c.root == "." || strings.HasPrefix(f, c.root+"/")) && len(c.root) > best {
				cr, best = c, len(c.root)
			}
		}
		rel := f
		if cr.root != "." {
			rel = strings.TrimPrefix(f, cr.root+"/")
		}
		mod := rustModuleOf(cr.name, rel)
		g.FileMod[f] = mod
		text := stripCode("rust", read(dir, f))
		for _, h := range useHeads(text, "crate::") {
			g.edge(mod, cr.name+"/"+h)
		}
		// In a top-level module file (src/x.rs, src/x/mod.rs), super:: is
		// the crate root, so super::y is the sibling module y.
		parts := strings.Split(rel, "/")
		if len(parts) == 2 || len(parts) == 3 && parts[2] == "mod.rs" {
			for _, h := range useHeads(text, "super::") {
				g.edge(mod, cr.name+"/"+h)
			}
		}
		ext := map[string]bool{}
		for _, m := range rustPath.FindAllStringSubmatch(text, -1) {
			if other, ok := byName[m[1]]; ok && other.name != cr.name {
				g.edge(mod, other.name+"/"+m[2])
			} else if contains(cr.deps, m[1]) {
				ext[m[1]] = true
			}
		}
		for _, m := range rustStdIO.FindAllStringSubmatch(text, -1) {
			ext[m[1]+"::"+m[2]] = true
		}
		g.External[f] = keys(ext)
		g.Exports[mod] += len(rustPub.FindAllString(text, -1))
	}
	// Edges to "crate/x" where x is an item of the root module, not a
	// module, point at the crate's root module.
	known := map[string]bool{}
	for _, m := range g.FileMod {
		known[m] = true
	}
	fixed := map[string]map[string]int{}
	for from, tos := range g.Edges {
		for to, n := range tos {
			// crate::Item names an item of the root module, usually a
			// re-export; it is not a dependency on another module.
			if !known[to] {
				continue
			}
			if to == from {
				continue
			}
			if fixed[from] == nil {
				fixed[from] = map[string]int{}
			}
			fixed[from][to] += n
		}
	}
	g.Edges = fixed
}

// rustModuleOf names the top-level module of a file inside its crate:
// src/x.rs and src/x/... are crate/x; lib.rs and main.rs are the crate.
func rustModuleOf(crate, rel string) string {
	parts := strings.Split(rel, "/")
	if len(parts) >= 2 && parts[0] == "src" {
		seg := strings.TrimSuffix(parts[1], ".rs")
		if seg == "lib" || seg == "main" {
			return crate
		}
		return crate + "/" + seg
	}
	return crate + "/" + parts[0]
}

// --- TypeScript ---

var (
	tsImport  = regexp.MustCompile(`(?:\bfrom\s*|\bimport\s*\(?\s*|\brequire\s*\(\s*)['"]([^'"]+)['"]`)
	tsExport  = regexp.MustCompile(`(?m)^\s*export\s+(?:default\s+)?(?:declare\s+)?(?:async\s+)?(?:abstract\s+)?(?:function|class|const|let|var|interface|type|enum)\b`)
	tsExpList = regexp.MustCompile(`(?m)^\s*export\s*\{([^}]*)\}`)
)

func tsModuleOf(f string) string {
	parts := strings.Split(f, "/")
	switch {
	case len(parts) >= 4 && (parts[0] == "packages" || parts[0] == "apps") && parts[2] == "src":
		if len(parts) == 4 {
			return strings.Join(parts[:3], "/")
		}
		return strings.Join(parts[:4], "/")
	case len(parts) >= 2 && (parts[0] == "packages" || parts[0] == "apps"):
		return strings.Join(parts[:2], "/")
	case len(parts) >= 3 && parts[0] == "src":
		return "src/" + parts[1]
	case len(parts) == 2 && parts[0] == "src":
		return "src"
	case len(parts) == 1:
		return "."
	}
	return parts[0]
}

// tsResolve finds the file a relative import names: the path itself, with
// .ts or .tsx, its index file, or a .js spelling of a .ts file.
func tsResolve(from, spec string, have map[string]bool) string {
	p := path.Clean(path.Join(path.Dir(from), spec))
	base := strings.TrimSuffix(strings.TrimSuffix(p, ".js"), ".mjs")
	for _, cand := range []string{p, base + ".ts", base + ".tsx", base + ".d.ts", p + "/index.ts", p + "/index.tsx"} {
		if have[cand] {
			return cand
		}
	}
	return ""
}

var tsFetch = regexp.MustCompile(`(?:^|[^.\w])fetch\s*\(`)

func tsGraph(g *Graph, dir string, files []string) {
	have := map[string]bool{}
	for _, f := range files {
		have[f] = true
	}
	for _, f := range files {
		if !strings.HasSuffix(f, ".ts") && !strings.HasSuffix(f, ".tsx") {
			continue
		}
		mod := tsModuleOf(f)
		g.FileMod[f] = mod
		text := stripCode("typescript", read(dir, f))
		ext := map[string]bool{}
		for _, m := range tsImport.FindAllStringSubmatch(text, -1) {
			spec := m[1]
			if strings.HasPrefix(spec, ".") {
				if target := tsResolve(f, spec, have); target != "" {
					g.edge(mod, tsModuleOf(target))
				}
				continue
			}
			ext[spec] = true
		}
		if tsFetch.MatchString(text) {
			ext["fetch"] = true
		}
		g.External[f] = keys(ext)
		n := len(tsExport.FindAllString(text, -1))
		for _, m := range tsExpList.FindAllStringSubmatch(text, -1) {
			n += len(strings.Split(m[1], ","))
		}
		g.Exports[mod] += n
	}
}

// --- shared ---

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// cycles returns the strongly connected components with more than one
// module (Tarjan).
func cycles(edges map[string]map[string]int) [][]string {
	index, low := map[string]int{}, map[string]int{}
	on := map[string]bool{}
	var stack []string
	var out [][]string
	n := 0
	var nodes []string
	seen := map[string]bool{}
	for f, tos := range edges {
		if !seen[f] {
			seen[f] = true
			nodes = append(nodes, f)
		}
		for t := range tos {
			if !seen[t] {
				seen[t] = true
				nodes = append(nodes, t)
			}
		}
	}
	sort.Strings(nodes)
	var visit func(v string)
	visit = func(v string) {
		index[v], low[v] = n, n
		n++
		stack = append(stack, v)
		on[v] = true
		for w := range edges[v] {
			if _, ok := index[w]; !ok {
				visit(w)
				low[v] = min(low[v], low[w])
			} else if on[w] {
				low[v] = min(low[v], index[w])
			}
		}
		if low[v] == index[v] {
			var comp []string
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				on[w] = false
				comp = append(comp, w)
				if w == v {
					break
				}
			}
			if len(comp) > 1 {
				sort.Strings(comp)
				out = append(out, comp)
			}
		}
	}
	for _, v := range nodes {
		if _, ok := index[v]; !ok {
			visit(v)
		}
	}
	return out
}

var (
	lineComment  = regexp.MustCompile(`(?m)//.*$`)
	blockComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
)

// stripCode removes comments from source text.
func stripCode(lang, text string) string {
	text = blockComment.ReplaceAllString(text, "")
	return lineComment.ReplaceAllString(text, "")
}
