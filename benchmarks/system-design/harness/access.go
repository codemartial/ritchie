package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Access is the actual access between the files of a commit: the names
// each file uses that another file declares, and the storage each file
// touches. Module systems, visibility rules, and file layout play no part;
// only what the code does counts.
type Access struct {
	Files  map[string]*FileAccess `json:"files"`
	Tables map[string]string      `json:"tables,omitempty"` // table → file that creates it
}

// FileAccess is one file's part of the access map.
type FileAccess struct {
	Declares []string            `json:"declares,omitempty"`
	Uses     map[string][]string `json:"uses,omitempty"` // declaring file → names used from it
	Storage  []StorageUse        `json:"storage,omitempty"`
	Units    []UnitAccess        `json:"units,omitempty"`
}

// UnitAccess is the storage one function or method touches.
type UnitAccess struct {
	Name    string       `json:"name"`
	Line    int          `json:"line"`
	Storage []StorageUse `json:"storage"`
}

// StorageUse is one storage name a file touches: a SQL table it reads or
// writes, or an entity, stream, state type, or handle it uses.
type StorageUse struct {
	Name string `json:"name"`
	Mode string `json:"mode"` // read, write, define, or use
}

// skipName lists names too common to count as access to their declarer.
var skipName = map[string]bool{"main": true, "new": true, "init": true, "default": true, "from": true,
	"into": true, "test": true, "tests": true, "run": true, "Error": true, "Result": true, "Self": true,
	"self": true, "setup": true, "now": true, "app": true, "server": true, "handler": true}

var (
	rustDecl = regexp.MustCompile(`(?m)^(?:pub(?:\([^)]*\))?\s+)?(?:async\s+)?(?:unsafe\s+)?(?:struct|enum|trait|type|union|const|static|fn)\s+([A-Za-z_]\w*)`)
	tsDecl   = regexp.MustCompile(`(?m)^(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(?:async\s+)?(?:class|interface|type|enum|function\*?|const|let|var)\s+([A-Za-z_$][\w$]*)`)
	// Ritchie declares at the start of a line: entities ($Seat {), services
	// (@Sales {), queries and rows (%allBands(, %Row {), streams (Funds~> {),
	// errors (Taken! {), structures (Payout {), and functions (weekOf().
	// Method lines ($Seat.claim() add to a declaration and are not one.
	ritchieDecl  = regexp.MustCompile(`(?m)^([$@%]?[A-Za-z_]\w*)(?:!|~>)?\s*[({]`)
	ritchieConst = regexp.MustCompile(`(?m)^[A-Z]\w*(?:\[\])?\s+([A-Za-z_]\w*)\s*=`)

	sqlWrite  = regexp.MustCompile(`(?i)\b(?:insert\s+(?:or\s+\w+\s+)?into|replace\s+into|update(?:\s+or\s+\w+)?|delete\s+from)\s+["` + "`" + `\[]?(\w+)`)
	sqlRead   = regexp.MustCompile(`(?i)\b(?:from|join)\s+["` + "`" + `\[]?(\w+)`)
	sqlCreate = regexp.MustCompile(`(?i)\bcreate\s+(?:virtual\s+)?table\s+(?:if\s+not\s+exists\s+)?(\S+)`)
	// A table name ends at a character that cannot continue it; one that
	// runs into a placeholder ({, $, %) is built at run time.
	sqlName = regexp.MustCompile(`^["` + "`" + `\[]?(\w+)(?:$|[^\w{$%])`)
)

// schemaDirs are directories of installed dependencies and build output,
// whose SQL files are not the program's schema.
var schemaDirs = map[string]bool{".git": true, "target": true, "node_modules": true, "dist": true}

// schemaFiles lists the SQL files of tree outside schemaDirs.
func schemaFiles(tree string) []string {
	var out []string
	filepath.WalkDir(tree, func(p string, d os.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil
		case d.IsDir() && schemaDirs[d.Name()]:
			return filepath.SkipDir
		case !d.IsDir() && strings.HasSuffix(d.Name(), ".sql"):
			rel, _ := filepath.Rel(tree, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

// createdTables lists, in lower case, the tables that CREATE TABLE
// statements in s create. A statement whose table is not a literal word,
// such as a template placeholder, creates none.
func createdTables(s string) []string {
	var out []string
	for _, m := range sqlCreate.FindAllStringSubmatch(s, -1) {
		if n := sqlName.FindStringSubmatch(m[1]); n != nil {
			out = append(out, strings.ToLower(n[1]))
		}
	}
	return out
}

// declarations lists the names a file declares at its top level.
func declarations(lang, code string) []string {
	var out []string
	switch lang {
	case "rust":
		for _, m := range rustDecl.FindAllStringSubmatch(code, -1) {
			out = append(out, m[1])
		}
	case "typescript":
		for _, m := range tsDecl.FindAllStringSubmatch(code, -1) {
			out = append(out, m[1])
		}
	case "ritchie":
		for _, m := range ritchieDecl.FindAllStringSubmatch(code, -1) {
			out = append(out, m[1])
		}
		for _, m := range ritchieConst.FindAllStringSubmatch(code, -1) {
			out = append(out, m[1])
		}
	}
	var keep []string
	seen := map[string]bool{}
	for _, n := range out {
		bare := strings.TrimLeft(n, "$@%")
		if len(bare) < 3 || skipName[bare] || seen[n] {
			continue
		}
		seen[n] = true
		keep = append(keep, n)
	}
	sort.Strings(keep)
	return keep
}

// nameRef matches a use of a declared name, sigil included.
func nameRef(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^\w$@%])` + regexp.QuoteMeta(name) + `\b`)
}

// accessMap builds the access map of the given files of tree. storage
// lists the storage names to look for beyond SQL tables (entities, state
// types, handles), as the classification gives them.
func accessMap(lang, tree string, files []string, storage []string) Access {
	acc := Access{Files: map[string]*FileAccess{}, Tables: map[string]string{}}
	code := map[string]string{}
	lits := map[string]string{}
	declarers := map[string][]string{}
	for _, f := range files {
		c, l := splitSource(lang, read(tree, f))
		code[f], lits[f] = c, strings.Join(l, " \n ")
		fa := &FileAccess{Declares: declarations(lang, c), Uses: map[string][]string{}}
		acc.Files[f] = fa
		for _, n := range fa.Declares {
			declarers[n] = append(declarers[n], f)
		}
		for _, t := range createdTables(lits[f]) {
			if _, ok := acc.Tables[t]; !ok {
				acc.Tables[t] = f
			}
		}
	}
	// Schema files hold CREATE TABLE statements that the code loads.
	for _, f := range schemaFiles(tree) {
		for _, t := range createdTables(read(tree, f)) {
			if _, ok := acc.Tables[t]; !ok {
				acc.Tables[t] = f
			}
		}
	}
	// A name two files declare is not attributed to either.
	for f, fa := range acc.Files {
		for n, ds := range declarers {
			if len(ds) != 1 || ds[0] == f {
				continue
			}
			if nameRef(n).MatchString(code[f]) {
				fa.Uses[ds[0]] = append(fa.Uses[ds[0]], n)
			}
		}
		for d := range fa.Uses {
			sort.Strings(fa.Uses[d])
		}
	}
	// Storage: SQL tables by statement, other storage by name; per file
	// and per unit of code (function or method).
	tables := map[string]bool{}
	for t := range acc.Tables {
		tables[t] = true
	}
	for f, fa := range acc.Files {
		raw := read(tree, f)
		_, l := splitSource(lang, raw)
		fa.Storage = touches(lang, code[f], strings.Join(l, " \n "), tables, storage)
		rawLines := strings.Split(raw, "\n")
		for _, u := range units(lang, code[f]) {
			uc, ul := splitSource(lang, strings.Join(rawLines[u.line-1:min(u.end, len(rawLines))], "\n"))
			if st := touches(lang, uc, strings.Join(ul, " \n "), tables, storage); len(st) > 0 {
				fa.Units = append(fa.Units, UnitAccess{Name: u.name, Line: u.line, Storage: st})
			}
		}
	}
	return acc
}

// touches lists the storage a piece of code touches, with the strongest
// mode: write over read over define over use.
func touches(lang, code, lits string, tables map[string]bool, storage []string) []StorageUse {
	mode := map[string]string{}
	rank := map[string]int{"use": 0, "define": 1, "read": 2, "write": 3}
	set := func(name, m string) {
		if old, ok := mode[name]; !ok || rank[m] > rank[old] {
			mode[name] = m
		}
	}
	for _, m := range sqlRead.FindAllStringSubmatch(lits, -1) {
		if t := strings.ToLower(m[1]); tables[t] {
			set(t, "read")
		}
	}
	for _, t := range createdTables(lits) {
		set(t, "define")
	}
	for _, m := range sqlWrite.FindAllStringSubmatch(lits, -1) {
		if t := strings.ToLower(m[1]); tables[t] {
			set(t, "write")
		}
	}
	for _, s := range storage {
		if tables[strings.ToLower(s)] {
			continue
		}
		if nameRef(s).MatchString(code) {
			set(s, "use")
		}
	}
	var out []StorageUse
	for n, m := range mode {
		out = append(out, StorageUse{n, m})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// span is a unit of code: a function or method, by its first and last
// line (1-based, inclusive).
type span struct {
	name      string
	line, end int
}

var (
	rustFn      = regexp.MustCompile(`^\s*(?:pub(?:\([^)]*\))?\s+)?(?:(?:async|const|unsafe|default)\s+)*fn\s+(\w+)`)
	ritchieFn   = regexp.MustCompile(`^([$@%]?[A-Za-z_]\w*(?:\.[A-Za-z_]\w*)?)\s*\(`)
	tsFunction  = regexp.MustCompile(`^(?:export\s+)?(?:default\s+)?(?:async\s+)?function\*?\s+([A-Za-z_$][\w$]*)`)
	tsArrow     = regexp.MustCompile(`^(?:export\s+)?(?:const|let)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*(?::[^=]+)?=>`)
	tsClass     = regexp.MustCompile(`\bclass\s+[A-Za-z_$][\w$]*[^{]*\{`)
	tsMethod    = regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|async|override|readonly|abstract)\s+)*(?:get\s+|set\s+)?\*?\s*(#?[A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\(`)
	tsProperty  = regexp.MustCompile(`^\s*(?:(?:public|private|protected|static|readonly)\s+)*(#?[A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s+)?\(`)
	notAFuncion = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true,
		"return": true, "new": true, "function": true, "constructor": false, "super": true, "await": true}
)

// units finds the functions and methods of code (comments and strings
// removed, lines kept) with the lines their bodies span.
func units(lang, code string) []span {
	lines := strings.Split(code, "\n")
	start := make([]int, len(lines)+1)
	depth := make([]int, len(lines)+1)
	for i, l := range lines {
		start[i+1] = start[i] + len(l) + 1
		depth[i+1] = depth[i] + strings.Count(l, "{") - strings.Count(l, "}")
	}
	var out []span
	var classes []int // body depths of the TypeScript classes open at a line
	for i, l := range lines {
		for len(classes) > 0 && depth[i] < classes[len(classes)-1] {
			classes = classes[:len(classes)-1]
		}
		name := ""
		switch lang {
		case "rust":
			if m := rustFn.FindStringSubmatch(l); m != nil {
				name = m[1]
			}
		case "ritchie":
			if m := ritchieFn.FindStringSubmatch(l); m != nil && depth[i] == 0 {
				name = m[1]
			}
		case "typescript":
			if depth[i] == 0 {
				if m := tsFunction.FindStringSubmatch(l); m != nil {
					name = m[1]
				} else if m := tsArrow.FindStringSubmatch(l); m != nil {
					name = m[1]
				}
			} else if len(classes) > 0 && depth[i] == classes[len(classes)-1] {
				if m := tsMethod.FindStringSubmatch(l); m != nil && !notAFuncion[m[1]] {
					name = m[1]
				} else if m := tsProperty.FindStringSubmatch(l); m != nil {
					name = m[1]
				}
			}
			if tsClass.MatchString(l) {
				classes = append(classes, depth[i]+1)
			}
		}
		if name == "" {
			continue
		}
		if end := bodyEnd(code, start[i]); end >= 0 {
			out = append(out, span{name: name, line: i + 1, end: 1 + strings.Count(code[:end], "\n")})
		}
	}
	return out
}

// bodyEnd returns the offset of the brace that closes the body opened by
// the first brace after from, outside parentheses, or -1 when a semicolon
// ends the declaration first.
func bodyEnd(code string, from int) int {
	parens := 0
	for i := from; i < len(code); i++ {
		switch code[i] {
		case '(':
			parens++
		case ')':
			parens--
		case ';':
			if parens == 0 {
				return -1
			}
		case '{':
			if parens > 0 {
				continue
			}
			d := 0
			for j := i; j < len(code); j++ {
				switch code[j] {
				case '{':
					d++
				case '}':
					d--
					if d == 0 {
						return j
					}
				}
			}
			return len(code) - 1
		}
	}
	return -1
}

// splitSource separates source text into code, with comments and string
// literals removed (line breaks kept), and the contents of its string
// literals.
func splitSource(lang, text string) (string, []string) {
	var code strings.Builder
	var lits []string
	n := len(text)
	for i := 0; i < n; {
		c := text[i]
		switch {
		case c == '/' && i+1 < n && text[i+1] == '/':
			j := strings.IndexByte(text[i:], '\n')
			if j < 0 {
				return code.String(), lits
			}
			i += j
		case c == '/' && i+1 < n && text[i+1] == '*':
			j := strings.Index(text[i+2:], "*/")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			code.WriteString(strings.Repeat("\n", strings.Count(text[i:end], "\n")))
			i = end
		case lang == "rust" && c == 'r' && (i == 0 || !isIdent(text[i-1])) && rawStart(text[i+1:]) >= 0:
			hashes := rawStart(text[i+1:])
			start := i + 2 + hashes
			closing := "\"" + strings.Repeat("#", hashes)
			j := strings.Index(text[start:], closing)
			end := n
			if j >= 0 {
				end = start + j + len(closing)
			}
			lits = append(lits, text[start:min(start+max(j, 0), n)])
			code.WriteString(`""` + strings.Repeat("\n", strings.Count(text[i:end], "\n")))
			i = end
		case lang == "rust" && c == '\'':
			// A char literal ('x', '\n', '\u{1F}'); otherwise a lifetime.
			if i+2 < n && text[i+2] == '\'' {
				code.WriteString("' '")
				i += 3
			} else if i+1 < n && text[i+1] == '\\' {
				j := strings.IndexByte(text[i+2:min(i+14, n)], '\'')
				if j >= 0 {
					code.WriteString("' '")
					i += 2 + j + 1
				} else {
					code.WriteByte(c)
					i++
				}
			} else {
				code.WriteByte(c)
				i++
			}
		case c == '"' || (c == '\'' && lang == "typescript") || (c == '`' && lang == "typescript"):
			j := i + 1
			for j < n && text[j] != c {
				if text[j] == '\\' {
					j++
				} else if text[j] == '\n' && c != '`' && lang != "rust" {
					break
				}
				j++
			}
			end := min(j+1, n)
			lits = append(lits, text[i+1:min(j, n)])
			code.WriteString(`""` + strings.Repeat("\n", strings.Count(text[i:end], "\n")))
			i = end
		default:
			code.WriteByte(c)
			i++
		}
	}
	return code.String(), lits
}

// rawStart reports, for the text after an 'r', the number of '#' that
// open a Rust raw string, or -1 if none opens there.
func rawStart(s string) int {
	h := 0
	for h < len(s) && s[h] == '#' {
		h++
	}
	if h < len(s) && s[h] == '"' {
		return h
	}
	return -1
}

// contextGraph lists the dependencies between contexts that the access
// map shows: a file of one context using a name declared in a file of
// another. Files shared by two contexts make no edge between them.
func contextGraph(acc Access, ctxOf map[string][]string) (map[string]map[string]int, map[string][]string) {
	edges := map[string]map[string]int{}
	evidence := map[string][]string{}
	for f, fa := range acc.Files {
		for g, names := range fa.Uses {
			from, to := ctxOf[f], ctxOf[g]
			if len(from) == 0 || len(to) == 0 || overlaps(from, to) {
				continue
			}
			for _, a := range from {
				for _, b := range to {
					if edges[a] == nil {
						edges[a] = map[string]int{}
					}
					edges[a][b] += len(names)
					key := a + " -> " + b
					if len(evidence[key]) < 6 {
						evidence[key] = append(evidence[key], f+" uses "+strings.Join(names[:min(len(names), 4)], ", ")+" of "+g)
					}
				}
			}
		}
	}
	return edges, evidence
}

func overlaps(a, b []string) bool {
	for _, x := range a {
		if contains(b, x) {
			return true
		}
	}
	return false
}
