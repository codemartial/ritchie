// This file selects the source set of an invocation and runs it through the stages:
// parse, collect, type check, the limits pass, lower with raise-set inference between
// the phases, kernel check, and generate.
package driver

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/gen"
	"ritchie.dev/internal/limits"
	"ritchie.dev/internal/lower"
	"ritchie.dev/internal/parallel"
	"ritchie.dev/internal/project"
	"ritchie.dev/internal/source"
	"ritchie.dev/internal/syntax"
)

// sourceSet is a selected source set with what compilation fills in for it.
type sourceSet struct {
	files     []*source.File
	name      string
	main      *syntax.Func
	units     bool
	code      *gen.Output
	providers []byte
	target    []byte
	source    string
	key       string
	exe       string
}

// compile selects and compiles the source set of an invocation.
func (inv *invocation) compile() (*sourceSet, int) {
	set, status := inv.selected()
	if set == nil {
		return nil, status
	}
	set.source, set.key = inv.source, inv.key(set)
	if openCache().recall(set) {
		return set, ExitOK
	}
	kernel, status := inv.lower(set)
	if kernel == nil {
		return nil, status
	}
	set.main = mainOf(kernel)
	opts := inv.options(set)
	set.units = len(gen.Units(kernel, opts).Units) > 0
	if set.main == nil && !set.units {
		return set, ExitOK
	}
	code, err := gen.Program(kernel, opts)
	if err != nil {
		return nil, inv.failure(err.Error())
	}
	set.code, set.providers = code, inv.h.Providers
	if set.units {
		set.target = inv.h.Target
	}
	return set, ExitOK
}

const hosting = "func init() {\n\trlr.InstallTarget(monolith.New)\n\trlr.InstallTransport(exposure.Serve)\n}\n"

const monolithTarget = "package main\n\nimport (\n\t\"ritchie.dev/monolith\"\n\t\"ritchie.dev/rlr\"\n\t\"ritchie.dev/rlr/exposure\"\n)\n\n" + hosting

// options are the generation inputs of a compiled source set under the host.
func (inv *invocation) options(set *sourceSet) gen.Options {
	return gen.Options{Main: set.main, Publication: inv.h.Publication, Publications: inv.h.Publications, Route: set.name, EveryCopy: inv.h.EveryCopy}
}

// errNotCompile is the error of arguments that are no compile command.
func errNotCompile(args []string) error {
	return fmt.Errorf("the arguments %v are not a compile command", args)
}

// Checked is a source set that passed every check, as the source program and as the kernel program that it lowers to.
type Checked struct {
	Name   string
	Source *check.Program
	Kernel *check.Program
}

// Load selects and checks the source set of a compile command and returns both of its programs.
func Load(args []string, h Host) (*Checked, []diagnostics.Record, error) {
	inv, _ := parse(args, h, false)
	if inv == nil {
		return nil, nil, errNotCompile(args)
	}
	set, diags, err := inv.load()
	if err != nil || len(diags) > 0 {
		return nil, diags, err
	}
	checked, kernel, diags, err := pipeline(set.files, inv.checks(), inv.h.Sequential)
	if err != nil || len(diags) > 0 {
		return nil, diags, err
	}
	return &Checked{Name: set.name, Source: checked, Kernel: kernel}, nil, nil
}

// Inspect selects and checks the source set of a compile command and returns the inventory of its build.
func Inspect(args []string, h Host) (gen.Inventory, []diagnostics.Record, error) {
	inv, _ := parse(args, h, false)
	if inv == nil {
		return gen.Inventory{}, nil, errNotCompile(args)
	}
	set, diags, err := inv.load()
	if err != nil || len(diags) > 0 {
		return gen.Inventory{}, diags, err
	}
	_, kernel, diags, err := pipeline(set.files, inv.checks(), inv.h.Sequential)
	if err != nil || len(diags) > 0 {
		return gen.Inventory{}, diags, err
	}
	set.main = mainOf(kernel)
	inventory := gen.Units(kernel, inv.options(set))
	return inventory, nil, nil
}

// selected returns the source set of an invocation, or nil with the exit status when it is rejected or cannot be read.
func (inv *invocation) selected() (*sourceSet, int) {
	set, diags, err := inv.load()
	if err != nil {
		return nil, inv.failure(err.Error())
	}
	if len(diags) > 0 {
		return nil, inv.reject(diags)
	}
	return set, ExitOK
}

// lower runs a source set through every stage before generation.
func (inv *invocation) lower(set *sourceSet) (*check.Program, int) {
	_, kernel, diags, err := pipeline(set.files, inv.checks(), inv.h.Sequential)
	if err != nil {
		return nil, inv.failure(err.Error())
	}
	if len(diags) > 0 {
		return nil, inv.reject(diags)
	}
	return kernel, ExitOK
}

// checks are the checker options of an invocation.
func (inv *invocation) checks() check.Options { return check.Options{Debug: inv.debug} }

// pipeline runs a source set through every stage before generation and returns its checked source and kernel programs.
func pipeline(files []*source.File, opts check.Options, sequential bool) (checked, kernel *check.Program, diags []diagnostics.Record, err error) {
	trees := make([]*syntax.File, len(files))
	faults := make([][]diagnostics.Record, len(files))
	parallel.Do(len(files), func(i int) { trees[i], faults[i] = syntax.Parse(files[i]) })
	if diags := slices.Concat(faults...); len(diags) > 0 {
		diagnostics.Sort(diags)
		return nil, nil, diags, nil
	}
	checked, diags, err = check.Check(trees, opts)
	if err != nil || len(diags) > 0 {
		return nil, nil, diags, err
	}
	lowered := lower.Run(checked, sequential)
	if len(lowered.Diags) > 0 {
		return nil, nil, lowered.Diags, nil
	}
	if diags := limits.Check(checked, lowered); len(diags) > 0 {
		return nil, nil, diags, nil
	}
	kernel, diags, err = lowered.Check()
	return checked, kernel, diags, err
}

// mainOf returns the main routine of a program, or nil.
func mainOf(p *check.Program) *syntax.Func {
	for _, f := range p.Files {
		for _, d := range f.Decls {
			if fn, ok := d.(*syntax.Func); ok && fn.Receiver == nil && fn.Name == "main" {
				return fn
			}
		}
	}
	return nil
}

// load selects the source set of an invocation from a project or from ad-hoc source files.
func (inv *invocation) load() (*sourceSet, []diagnostics.Record, error) {
	switch {
	case len(inv.inputs) == 0:
		manifest, err := discover(inv.h.Dir)
		if err != nil {
			return nil, nil, err
		}
		return inv.project(manifest)
	case len(inv.inputs) == 1 && strings.HasSuffix(inv.inputs[0], project.Suffix):
		return inv.project(inv.inputs[0])
	}
	set := &sourceSet{}
	var diags []diagnostics.Record
	seen := map[string]bool{}
	for i, in := range inv.inputs {
		if strings.HasSuffix(in, project.Suffix) {
			return nil, nil, fmt.Errorf("ad-hoc files and a project file cannot be combined")
		}
		path := inv.path(in)
		if seen[path] {
			return nil, nil, fmt.Errorf("the file %s is given more than once", in)
		}
		seen[path] = true
		if in != "-" && filepath.Ext(in) != ".ri" {
			return nil, nil, fmt.Errorf("the input %s is not a .ri file or a project file", in)
		}
		data, err := inv.read(in)
		if err != nil {
			return nil, nil, err
		}
		f, rec := source.New(in, i, data)
		if rec != nil {
			diags = append(diags, *rec)
			continue
		}
		if rec := project.Embedded(f); rec != nil {
			diags = append(diags, *rec)
		}
		set.files = append(set.files, f)
		if i == 0 {
			set.name = strings.TrimSuffix(filepath.Base(in), ".ri")
		}
	}
	return set, diags, nil
}

// read returns the contents of an input, where "-" is standard input.
func (inv *invocation) read(in string) ([]byte, error) {
	if in == "-" {
		if inv.h.Stdin == nil {
			return nil, fmt.Errorf("no standard input")
		}
		return io.ReadAll(inv.h.Stdin)
	}
	return os.ReadFile(inv.path(in))
}

// path resolves a path of the command line against the working directory.
func (inv *invocation) path(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(inv.h.Dir, p)
}

// discover finds the project of the working directory.
func discover(dir string) (string, error) {
	for d := dir; ; d = filepath.Dir(d) {
		found, _ := filepath.Glob(filepath.Join(d, "*"+project.Suffix))
		if len(found) == 1 {
			return found[0], nil
		}
		if filepath.Dir(d) == d {
			return "", fmt.Errorf("no input given and no project file found from %s", dir)
		}
	}
}

// project loads the source set of a project file, with each file assigned to its module.
func (inv *invocation) project(manifest string) (*sourceSet, []diagnostics.Record, error) {
	data, err := os.ReadFile(inv.path(manifest))
	if err != nil {
		return nil, nil, err
	}
	rel := manifest
	if r, err := filepath.Rel(inv.h.Dir, inv.path(manifest)); err == nil {
		rel = r
	}
	p, diags := project.Read(rel, data)
	if len(diags) > 0 {
		return nil, diags, nil
	}
	dir := filepath.Dir(inv.path(manifest))
	members, diags := project.Members(os.DirFS(dir), p)
	if len(diags) > 0 {
		return nil, diags, nil
	}
	type member struct{ module, file string }
	var all []member
	for _, m := range members.Modules {
		for _, file := range m.Files {
			all = append(all, member{m.Name, filepath.ToSlash(file)})
		}
	}
	slices.SortFunc(all, func(a, b member) int { return strings.Compare(a.file, b.file) })
	set := &sourceSet{name: p.Name}
	for i, m := range all {
		data, err := os.ReadFile(filepath.Join(dir, m.file))
		if err != nil {
			return nil, nil, err
		}
		f, rec := source.New(filepath.ToSlash(filepath.Join(filepath.Dir(rel), m.file)), project.FileOrdinal+1+i, data)
		if rec != nil {
			diags = append(diags, *rec)
			continue
		}
		f.Module = m.module
		set.files = append(set.files, f)
	}
	return set, diags, nil
}
