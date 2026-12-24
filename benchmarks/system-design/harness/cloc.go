package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Loc is a cloc count: code lines (neither blank nor comment), with the
// split by language.
type Loc struct {
	Files      int            `json:"files"`
	Code       int            `json:"code"`
	Comment    int            `json:"comment"`
	Blank      int            `json:"blank"`
	Docs       int            `json:"docs"`
	ByLanguage map[string]int `json:"byLanguage,omitempty"`
}

// docLanguages are prose, counted under Docs and not as code: every coder
// writes REQUIREMENTS.md, and packages ship READMEs.
var docLanguages = map[string]bool{"Markdown": true, "Text": true, "reStructuredText": true, "AsciiDoc": true, "HTML": false}

// DepLoc is the code of a commit's dependencies outside the language's
// standard library.
type DepLoc struct {
	Packages    int      `json:"packages"`
	Loc         Loc      `json:"loc"`
	AllPackages int      `json:"allPackages"`
	AllLoc      Loc      `json:"allLoc"`
	Note        string   `json:"note,omitempty"`
	Names       []string `json:"names,omitempty"`
}

const ritchieLangDef = `Ritchie
    filter call_regexp_common C++
    extension ri
    3rd_gen_scale 1.00
`

const lockfiles = `(package-lock\.json|Cargo\.lock|bun\.lockb|yarn\.lock|pnpm-lock\.yaml|\.db|\.run)$`

// cloc counts the files under the given directories. byFile also returns
// the code lines of each file, keyed by its path relative to rel.
func cloc(ctx context.Context, c *Config, rel string, dirs []string, extra ...string) (Loc, map[string]int, error) {
	loc := Loc{ByLanguage: map[string]int{}}
	if len(dirs) == 0 {
		return loc, nil, nil
	}
	def := filepath.Join(c.Root, "cache", "cloc-ritchie.txt")
	if err := writeOnce(def, []byte(ritchieLangDef)); err != nil {
		return loc, nil, err
	}
	list, err := os.CreateTemp("", "cloc-list-*")
	if err != nil {
		return loc, nil, err
	}
	defer os.Remove(list.Name())
	list.WriteString(strings.Join(dirs, "\n") + "\n")
	list.Close()
	args := append([]string{"--json", "--by-file", "--quiet", "--skip-uniqueness",
		"--read-lang-def=" + def, "--list-file=" + list.Name()}, extra...)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "cloc", args...).Output()
	if err != nil {
		return loc, nil, fmt.Errorf("cloc: %w", err)
	}
	var raw map[string]json.RawMessage
	if len(strings.TrimSpace(string(out))) == 0 {
		return loc, nil, nil
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return loc, nil, fmt.Errorf("cloc output: %w", err)
	}
	files := map[string]int{}
	for name, r := range raw {
		if name == "header" || name == "SUM" {
			continue
		}
		var f struct {
			Blank    int    `json:"blank"`
			Comment  int    `json:"comment"`
			Code     int    `json:"code"`
			Language string `json:"language"`
		}
		if json.Unmarshal(r, &f) != nil || f.Language == "" {
			continue
		}
		loc.ByLanguage[f.Language] += f.Code
		if docLanguages[f.Language] {
			loc.Docs += f.Code
			continue
		}
		loc.Files++
		loc.Code += f.Code
		loc.Comment += f.Comment
		loc.Blank += f.Blank
		if rel != "" {
			if r, err := filepath.Rel(rel, name); err == nil {
				files[filepath.ToSlash(r)] = f.Code
			}
		}
	}
	return loc, files, nil
}

// ownLoc counts the commit's own code, leaving out the language's
// excluded directories and lockfiles, and the part of it in test files.
func ownLoc(ctx context.Context, c *Config, l Language, tree string) (Loc, int, error) {
	extra := []string{"--exclude-dir=.git,node_modules,target,dist", "--not-match-f=" + lockfiles}
	loc, files, err := cloc(ctx, c, tree, []string{tree}, extra...)
	if err != nil {
		return loc, 0, err
	}
	test := 0
	for f, n := range files {
		if isTestPath(f) {
			test += n
		}
	}
	return loc, test, nil
}

// depLoc counts the dependencies of the commit outside the standard
// library: runtime dependencies, and all dependencies including those
// for development and tests.
func depLoc(ctx context.Context, c *Config, t Track, l Language, tree string) (DepLoc, error) {
	var d DepLoc
	var runtime, all []string
	var err error
	switch t.Lang {
	case "ritchie":
		d.Note = "no package system; the runtime is the standard library"
		return d, nil
	case "rust":
		runtime, all, err = cargoDepDirs(ctx, c, t, l, tree)
	case "typescript":
		runtime, all, err = npmDepDirs(ctx, c, t, l, tree)
	}
	if err != nil {
		d.Note = err.Error()
		return d, nil
	}
	d.Packages, d.AllPackages = len(runtime), len(all)
	for _, p := range runtime {
		d.Names = append(d.Names, filepath.Base(p))
	}
	sort.Strings(d.Names)
	nested := []string{"--exclude-dir=node_modules,target,.git"}
	if d.Loc, _, err = cloc(ctx, c, "", runtime, nested...); err != nil {
		return d, err
	}
	d.AllLoc, _, err = cloc(ctx, c, "", all, nested...)
	return d, err
}

// cargoDepDirs lists the source directories of the crates the workspace
// depends on for this platform: normal and build dependencies, and
// separately those plus the workspace members' dev-dependencies.
func cargoDepDirs(ctx context.Context, c *Config, t Track, l Language, tree string) ([]string, []string, error) {
	if _, err := os.Stat(filepath.Join(tree, "Cargo.toml")); err != nil {
		return nil, nil, nil
	}
	out, code, err := shell(ctx, c, t, l, tree,
		"cargo metadata --offline --format-version 1 --filter-platform aarch64-apple-darwin 2>/dev/null", 5*time.Minute)
	if err != nil || code != 0 {
		return nil, nil, fmt.Errorf("cargo metadata failed (exit %d)", code)
	}
	var meta struct {
		Packages []struct {
			ID           string  `json:"id"`
			Source       *string `json:"source"`
			ManifestPath string  `json:"manifest_path"`
		} `json:"packages"`
		Members []string `json:"workspace_members"`
		Resolve struct {
			Nodes []struct {
				ID   string `json:"id"`
				Deps []struct {
					Pkg      string `json:"pkg"`
					DepKinds []struct {
						Kind *string `json:"kind"`
					} `json:"dep_kinds"`
				} `json:"deps"`
			} `json:"nodes"`
		} `json:"resolve"`
	}
	if err := json.Unmarshal([]byte(out), &meta); err != nil {
		return nil, nil, fmt.Errorf("cargo metadata output: %w", err)
	}
	dir := map[string]string{}
	external := map[string]bool{}
	for _, p := range meta.Packages {
		dir[p.ID] = filepath.Dir(p.ManifestPath)
		external[p.ID] = p.Source != nil
	}
	type edge struct {
		to  string
		dev bool
	}
	deps := map[string][]edge{}
	for _, n := range meta.Resolve.Nodes {
		for _, dp := range n.Deps {
			dev := len(dp.DepKinds) > 0
			for _, k := range dp.DepKinds {
				if k.Kind == nil || *k.Kind != "dev" {
					dev = false
				}
			}
			deps[n.ID] = append(deps[n.ID], edge{dp.Pkg, dev})
		}
	}
	walk := func(withDev bool) []string {
		seen := map[string]bool{}
		var out []string
		var visit func(id string, member bool)
		visit = func(id string, member bool) {
			for _, e := range deps[id] {
				if e.dev && !(withDev && member) || seen[e.to] {
					continue
				}
				seen[e.to] = true
				if external[e.to] {
					out = append(out, dir[e.to])
				}
				visit(e.to, contains(meta.Members, e.to))
			}
		}
		for _, m := range meta.Members {
			visit(m, true)
		}
		sort.Strings(out)
		return out
	}
	return walk(false), walk(true), nil
}

// npmDepDirs lists the installed package directories: production
// dependencies, and all of them.
func npmDepDirs(ctx context.Context, c *Config, t Track, l Language, tree string) ([]string, []string, error) {
	if _, err := os.Stat(filepath.Join(tree, "package.json")); err != nil {
		return nil, nil, nil
	}
	if _, err := os.Stat(filepath.Join(tree, "node_modules")); err != nil {
		return nil, nil, fmt.Errorf("node_modules not installed")
	}
	list := func(flags string) []string {
		out, _, _ := shell(ctx, c, t, l, tree, "npm ls --all --parseable "+flags+" 2>/dev/null", 5*time.Minute)
		var dirs []string
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || line == tree || !strings.Contains(line, "node_modules") {
				continue
			}
			dirs = append(dirs, line)
		}
		sort.Strings(dirs)
		return dirs
	}
	return list("--omit=dev"), list(""), nil
}
