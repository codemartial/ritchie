// This file divides the code of a generated program into Go packages that compile
// separately, where the groups of modules that form the packages follow the order of
// the module graph, so that the package graph has no cycle either.
package gen

import (
	"cmp"
	"hash/fnv"
	"maps"
	"slices"
	"strings"
)

// Output is the Go code of a generated program: the code of each module, and the code of the main package.
type Output struct {
	Modules []Code
	Main    Code
}

// Code is the Go declarations of one module or of the main package.
type Code struct {
	Module  string
	Text    string
	Uses    []string
	Runtime []string
}

// Package is one Go package of a generated program, whose imports are the indexes of packages that precede it.
type Package struct {
	Path    string
	Source  []byte
	Imports []int
}

var runtimePackages = map[string]string{
	"os":     "os",
	"entity": "ritchie.dev/rlr/entity",
	"store":  "ritchie.dev/rlr/store",
	"stream": "ritchie.dev/rlr/stream",
	"view":   "ritchie.dev/rlr/view",
}

// scan finds the modules and the runtime packages that the code of a home uses.
func scan(home, text string, modules map[string]string) Code {
	uses, runtime := map[string]bool{}, map[string]bool{}
	letter := func(c byte) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c >= 0x80
	}
	for i := 0; i < len(text); {
		switch c := text[i]; {
		case c == '"':
			for i++; text[i] != '"'; i++ {
				if text[i] == '\\' {
					i++
				}
			}
			i++
		case c == '`':
			i += strings.IndexByte(text[i+1:], '`') + 2
		case letter(c):
			from := i
			for i < len(text) && letter(text[i]) {
				i++
			}
			word := text[from:i]
			if len(word) > 3 && word[0] <= 'Z' && word[1:3] == "_d" {
				if part, _, ok := strings.Cut(word[3:], "_d"); ok {
					if m, found := modules[part]; found && m != home {
						uses[m] = true
					}
				}
				continue
			}
			if i < len(text) && text[i] == '.' && (from == 0 || text[from-1] != '.') && runtimePackages[word] != "" {
				runtime[word] = true
			}
		default:
			i++
		}
	}
	return Code{Module: home, Text: text, Uses: slices.Sorted(maps.Keys(uses)), Runtime: slices.Sorted(maps.Keys(runtime))}
}

const declarationLines = 64

const largeProgram = 16 << 20

// Packages divides the program into Go packages that each hold about size bytes of code, with the main one last.
func (o *Output) Packages(size int) []Package {
	total := len(o.Main.Text)
	for _, c := range o.Modules {
		total += len(c.Text)
	}
	if total <= size {
		return []Package{join("main", append(slices.Clone(o.Modules), o.Main), nil, nil)}
	}
	if total > largeProgram {
		size *= 2
	}
	order := o.order()
	var packages []Package
	at := map[string]int{}
	var group []Code
	held := 0
	finish := func() {
		if len(group) > 0 {
			packages = append(packages, join("ritchie.dev/program/d"+esc(group[0].Module), group, packages, at))
			for _, c := range group {
				at[c.Module] = len(packages) - 1
			}
			group, held = nil, 0
		}
	}
	for _, c := range order {
		if held > 0 && held+len(c.Text) > 2*size {
			finish()
		}
		group = append(group, c)
		held += len(c.Text)
		if h := fnv.New32a(); held >= size/2 {
			h.Write([]byte(c.Module))
			if int(h.Sum32()%uint32(size)) < 2*len(c.Text) || held >= 2*size {
				finish()
			}
		}
	}
	finish()
	return append(packages, join("main", []Code{o.Main}, packages, at))
}

// order returns the code of the modules by their depth.
func (o *Output) order() []Code {
	index := make(map[string]int, len(o.Modules))
	for i, c := range o.Modules {
		index[c.Module] = i
	}
	depths := make(map[string]int, len(o.Modules))
	var depth func(c Code) int
	depth = func(c Code) int {
		d, known := depths[c.Module]
		if !known {
			for _, m := range c.Uses {
				d = max(d, depth(o.Modules[index[m]])+1)
			}
			depths[c.Module] = d
		}
		return d
	}
	out := slices.Clone(o.Modules)
	slices.SortStableFunc(out, func(a, b Code) int { return cmp.Compare(depth(a), depth(b)) })
	return out
}

// join writes one Go package that holds the code of several homes.
func join(path string, codes []Code, packages []Package, at map[string]int) Package {
	own, uses, runtime := map[string]bool{}, map[string]bool{}, map[string]bool{}
	size := 0
	for _, c := range codes {
		own[c.Module] = true
		size += len(c.Text)
		for _, m := range c.Uses {
			uses[m] = true
		}
		for _, r := range c.Runtime {
			runtime[r] = true
		}
	}
	var b strings.Builder
	b.Grow(size + 1024)
	name := path
	if path != "main" {
		name = "program"
	}
	b.WriteString("package " + name + "\n\nimport \"ritchie.dev/rlr\"\n")
	for _, r := range slices.Sorted(maps.Keys(runtime)) {
		b.WriteString("import \"" + runtimePackages[r] + "\"\n")
	}
	p := Package{Path: path}
	imported := map[int]string{}
	for _, m := range slices.Sorted(maps.Keys(uses)) {
		if i, outside := at[m]; outside && !own[m] && imported[i] == "" {
			imported[i] = m
			p.Imports = append(p.Imports, i)
		}
	}
	slices.Sort(p.Imports)
	for _, i := range p.Imports {
		b.WriteString("import . \"" + packages[i].Path + "\"\n")
	}
	for _, i := range p.Imports {
		b.WriteString("const _ = " + markName(imported[i]) + "\n")
	}
	if name != "main" {
		for _, c := range codes {
			b.WriteString("const " + markName(c.Module) + " = 0\n")
		}
	}
	b.WriteString("const _ = rlr.FirstDeclared\n\n")
	for _, c := range codes {
		b.WriteString(c.Text)
	}
	p.Source = spaced(b.String())
	return p
}

// spaced returns Go code in which each declaration.
func spaced(code string) []byte {
	out := make([]byte, 0, len(code)+len(code)/2)
	line := 0
	for part := range strings.SplitSeq(code, "\n\n") {
		if part == "" {
			continue
		}
		for ; line%declarationLines != 0; line++ {
			out = append(out, '\n')
		}
		out = append(append(out, part...), '\n')
		line += strings.Count(part, "\n") + 1
	}
	return out
}
