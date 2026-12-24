package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Sizes are the bytes of a stage's own source and of the source of the
// dependencies that it brings in beyond the standard library.
type Sizes struct {
	Source  int64  `json:"source"`  // the commit's own files, tests included
	Test    int64  `json:"test"`    // the part of Source in test files
	Deps    int64  `json:"deps"`    // runtime dependencies
	AllDeps int64  `json:"allDeps"` // with build and development dependencies
	Note    string `json:"note,omitempty"`
}

// depExtensions are the source files of a language's packages.
var depExtensions = map[string][]string{
	"rust":       {".rs"},
	"typescript": {".js", ".mjs", ".cjs", ".ts", ".mts", ".cts"},
}

// sourceSizes measures the commit exported in tree, whose dependencies
// are installed for the languages that have a package system.
func sourceSizes(ctx context.Context, c *Config, t Track, l Language, tree string) Sizes {
	s := depSizes(ctx, c, t, l, tree)
	s.Source, s.Test = ownSizes(l, tree)
	return s
}

// ownSizes sums the files of the commit itself, and the test files apart.
func ownSizes(l Language, tree string) (source, test int64) {
	filepath.WalkDir(tree, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(tree, p)
		rel = filepath.ToSlash(rel)
		if !counted(rel, l) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		source += info.Size()
		if isTestPath(rel) {
			test += info.Size()
		}
		return nil
	})
	return source, test
}

// depSizes sums the source of the dependencies installed beside tree.
func depSizes(ctx context.Context, c *Config, t Track, l Language, tree string) Sizes {
	var s Sizes
	var runtime, all []string
	var err error
	switch t.Lang {
	case "rust":
		runtime, all, err = cargoDepDirs(ctx, c, t, l, tree)
	case "typescript":
		var ok bool
		if runtime, all, ok = lockDepDirs(tree); !ok {
			runtime, all, err = npmDepDirs(ctx, c, t, l, tree)
		}
	}
	if err != nil {
		s.Note = err.Error()
	}
	s.Deps = dirBytes(runtime, depExtensions[t.Lang])
	s.AllDeps = dirBytes(all, depExtensions[t.Lang])
	return s
}

// dirBytes sums the files with the given extensions under each directory,
// leaving out the packages, build output, and history nested inside one,
// which the list names on their own when the program depends on them.
func dirBytes(dirs []string, exts []string) int64 {
	var n int64
	for _, dir := range dirs {
		filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				switch d.Name() {
				case "node_modules", "target", ".git":
					if p != dir {
						return filepath.SkipDir
					}
				}
				return nil
			}
			for _, e := range exts {
				if strings.HasSuffix(p, e) {
					if info, err := d.Info(); err == nil {
						n += info.Size()
					}
					break
				}
			}
			return nil
		})
	}
	return n
}

// measureSizes adds sizes to the metrics of every measured stage of a
// plan, from a copy of the stage's exported commit with the workspace's
// dependencies installed beside it.
func measureSizes(ctx context.Context, c *Config, pl *Plan) error {
	tmp, err := os.MkdirTemp(c.Work, "sizes-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for _, t := range pl.tracks() {
		l, err := c.lang(t.Lang)
		if err != nil {
			return err
		}
		for k := 0; ; k++ {
			sd := t.stageDir(c, k)
			path := filepath.Join(sd, "metrics.json")
			var m Metrics
			if readJSON(path, &m) != nil {
				break
			}
			tree := filepath.Join(tmp, "tree")
			os.RemoveAll(tree)
			if err := exec.Command("cp", "-cR", filepath.Join(sd, "tree"), tree).Run(); err != nil {
				return fmt.Errorf("%s S%d: copy tree: %w", t, k, err)
			}
			withDeps(t.ws(c), tree)
			s := sourceSizes(ctx, c, t, l, tree)
			m.Sizes = &s
			if err := writeJSON(path, &m); err != nil {
				return err
			}
			fmt.Printf("%s S%d: source %.1f kB, tests %.1f kB, dependencies %.1f kB, with dev %.1f kB %s\n",
				t, k, kB(s.Source), kB(s.Test), kB(s.Deps), kB(s.AllDeps), s.Note)
		}
	}
	return nil
}

func kB(n int64) float64 { return float64(n) / 1000 }

// sizeCell is one size in kB for the report, empty when not measured.
func sizeCell(s *Sizes, f func(*Sizes) int64) string {
	if s == nil {
		return ""
	}
	return fmt.Sprintf("%.1f", kB(f(s)))
}

// lockDepDirs lists the packages that the commit's package-lock.json
// installs, all of them and those outside development, as directories of
// the node_modules beside tree. The lockfile names what this commit
// depends on even when the installed node_modules is a later one.
func lockDepDirs(tree string) (runtime, all []string, ok bool) {
	var lock struct {
		Packages map[string]struct {
			Dev bool `json:"dev"`
		} `json:"packages"`
	}
	if readJSON(filepath.Join(tree, "package-lock.json"), &lock) != nil || lock.Packages == nil {
		return nil, nil, false
	}
	for key, p := range lock.Packages {
		if !strings.HasPrefix(key, "node_modules/") {
			continue
		}
		dir := filepath.Join(tree, filepath.FromSlash(key))
		all = append(all, dir)
		if !p.Dev {
			runtime = append(runtime, dir)
		}
	}
	sort.Strings(runtime)
	sort.Strings(all)
	return runtime, all, true
}
