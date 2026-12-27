// This file builds the executable of a generated program with the tools and archives
// of the runtime pack, installs it, and runs it with the streams of the command.
package driver

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"syscall"

	"ritchie.dev/internal/gen"
	"ritchie.dev/internal/pack"
	"ritchie.dev/rlr"
)

const packageSize = 120 << 10

// build places the executable of a compiled source set in the cache and returns its path and a release function.
func build(set *sourceSet) (exe string, release func(), err error) {
	cache := openCache()
	dir, err := os.MkdirTemp(cache.dir, "build-")
	if err != nil {
		return "", nil, err
	}
	release = func() { os.RemoveAll(dir) }
	out := filepath.Join(dir, "program")
	if len(set.providers) > 0 || len(set.target) > 0 {
		err = compose(set, dir, out)
	} else {
		err = link(set, cache, dir, out)
	}
	if err == nil {
		exe, err = cache.keep(out)
	}
	if err != nil {
		release()
		return "", nil, err
	}
	cache.record(set, exe)
	cache.trim()
	return exe, release, nil
}

// compose builds a source set with a provider composition or a target of the test facility.
func compose(set *sourceSet, dir, exe string) error {
	src, err := runtimeSource(set.source)
	if err != nil {
		return err
	}
	if err := src.Write(dir); err != nil {
		return err
	}
	files := map[string][]byte{"main.go": set.code.Packages(1 << 62)[0].Source, "target.go": []byte(monolithTarget)}
	if len(set.target) > 0 {
		files["target.go"] = set.target
	}
	if !set.units {
		delete(files, "target.go")
	}
	if len(set.providers) > 0 {
		files["rlr/providers.go"] = set.providers
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), data, 0o644); err != nil {
			return err
		}
	}
	if out, err := pack.Command(dir, "build", "-trimpath", "-o", exe, ".").CombinedOutput(); err != nil {
		return rejected(err, out)
	}
	return nil
}

// rejected is the error of generated Go that a tool rejects.
func rejected(err error, out []byte) error {
	return fmt.Errorf("internal error: the generated Go does not build: %v\n%s", err, bytes.TrimSpace(out))
}

// object is one Go package of a generated program in a build.
type object struct {
	gen.Package
	export  string
	code    string
	digest  string
	imports map[string]string
}

// link compiles the packages of a source set with the tools of the runtime pack and links the executable.
func link(set *sourceSet, cache *cache, dir, exe string) error {
	p, err := runtimePack(set.source, cache)
	if err != nil {
		return err
	}
	config, err := p.Imports()
	if err != nil {
		return err
	}
	packages := set.code.Packages(packageSize)
	objects := make([]*object, len(packages))
	for i, g := range packages {
		objects[i] = &object{Package: g, imports: map[string]string{}}
	}
	main := objects[len(objects)-1]
	if set.units {
		main.Source = append(main.Source, "\n"+hosting...)
		main.Source = bytes.Replace(main.Source, []byte("\nimport "), []byte("\nimport \"ritchie.dev/monolith\"\nimport \"ritchie.dev/rlr/exposure\"\nimport "), 1)
	}
	needed := make([]bool, len(objects))
	needed[len(objects)-1] = true
	for i := len(objects) - 1; i >= 0; i-- {
		for _, j := range objects[i].Imports {
			needed[j] = needed[j] || needed[i]
		}
	}
	if err := schedule(objects, needed, func(i, width int) error {
		o := objects[i]
		for _, j := range o.Imports {
			maps.Copy(o.imports, objects[j].imports)
		}
		return o.compile(p, config, cache, objects, filepath.Join(dir, strconv.Itoa(i)), width)
	}); err != nil {
		return err
	}
	var all bytes.Buffer
	all.Write(config)
	for i, o := range objects[:len(objects)-1] {
		if needed[i] {
			fmt.Fprintf(&all, "packagefile %s=%s\n", o.Path, o.code)
		}
	}
	importcfg := filepath.Join(dir, "importcfg")
	if err := os.WriteFile(importcfg, all.Bytes(), 0o644); err != nil {
		return err
	}
	cmd := exec.Command(p.Tool("link"), append(append([]string{"-o", exe, "-importcfg", importcfg}, p.LinkFlags...), main.code)...)
	cmd.Dir = p.Dir
	cmd.Env = append(os.Environ(), "GOROOT=", pack.Experiment)
	if out, err := cmd.CombinedOutput(); err != nil {
		return rejected(err, out)
	}
	return nil
}

// schedule compiles the needed objects, each after the objects that it imports and at most one per processor at a time.
func schedule(objects []*object, needed []bool, compile func(i, width int) error) error {
	type result struct {
		i   int
		err error
	}
	rank, waits := make([]int, len(objects)), make([]int, len(objects))
	importers := make([][]int, len(objects))
	var ready []int
	left := 0
	for i := len(objects) - 1; i >= 0; i-- {
		if !needed[i] {
			continue
		}
		left++
		rank[i] += len(objects[i].Source)
		for _, j := range objects[i].Imports {
			rank[j] = max(rank[j], rank[i])
			importers[j] = append(importers[j], i)
		}
		if waits[i] = len(objects[i].Imports); waits[i] == 0 {
			ready = append(ready, i)
		}
	}
	processors, running := runtime.GOMAXPROCS(0), 0
	done := make(chan result)
	var failed error
	for left > 0 && (failed == nil || running > 0) {
		slices.SortFunc(ready, func(a, b int) int { return cmp.Or(cmp.Compare(rank[b], rank[a]), cmp.Compare(a, b)) })
		for failed == nil && len(ready) > 0 && running < processors {
			width := max(2, processors/(running+len(ready)))
			i := ready[0]
			ready = ready[1:]
			running++
			go func() { done <- result{i, compile(i, width)} }()
		}
		r := <-done
		running--
		left--
		failed = cmp.Or(failed, r.err)
		for _, i := range importers[r.i] {
			if waits[i]--; waits[i] == 0 {
				ready = append(ready, i)
			}
		}
	}
	return failed
}

// compile compiles one package or takes it from the cache.
func (o *object) compile(p *pack.Pack, config []byte, cache *cache, objects []*object, base string, width int) error {
	key := sha256.New()
	fmt.Fprintf(key, "%s\n%s\n%q\n%s\n", p.Runtime, p.Compiler, p.CompileFlags, o.Path)
	for _, j := range o.Imports {
		fmt.Fprintln(key, objects[j].digest)
	}
	key.Write(o.Source)
	name := hex.EncodeToString(key.Sum(nil))
	o.export, o.code = cache.object(name+".x"), cache.object(name+".o")
	if o.export == "" || !exists(o.code) || !exists(o.export) {
		source, importcfg := base+".go", base+".cfg"
		var imports bytes.Buffer
		imports.Write(config)
		for path, export := range o.imports {
			fmt.Fprintf(&imports, "packagefile %s=%s\n", path, export)
		}
		if err := errors.Join(os.WriteFile(source, o.Source, 0o644), os.WriteFile(importcfg, imports.Bytes(), 0o644)); err != nil {
			return err
		}
		export, code := base+".x", base+".o"
		args := []string{"-o", export, "-linkobj", code, "-trimpath", filepath.Dir(base) + "=>ritchie.dev", "-p", o.Path, "-importcfg", importcfg, "-c=" + strconv.Itoa(width)}
		cmd := exec.Command(p.Tool("compile"), append(append(args, p.CompileFlags...), source)...)
		cmd.Dir = p.Dir
		cmd.Env = append(os.Environ(), "GOGC=800", pack.Experiment)
		if out, err := cmd.CombinedOutput(); err != nil {
			return rejected(err, out)
		}
		if o.export == "" || os.Rename(code, o.code) != nil || os.Rename(export, o.export) != nil {
			o.export, o.code = export, code
		}
	}
	if len(objects) == 1 {
		return nil
	}
	data, err := os.ReadFile(o.export)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	o.digest = hex.EncodeToString(sum[:])
	o.imports[o.Path] = o.export
	return nil
}

// install builds a compiled source set and replaces its artifact in a directory only once the build is complete.
func install(set *sourceSet, dir string) error {
	exe, release, err := executable(set)
	if err != nil {
		return err
	}
	defer release()
	if set.units {
		return installBundle(exe, filepath.Join(dir, set.name+BundleSuffix))
	}
	return copyFile(exe, filepath.Join(dir, set.name), 0o755)
}

// run builds a compiled source set and runs it with the program arguments, returning its exit status.
func run(set *sourceSet, h Host, args []string) (int, error) {
	exe, release, err := executable(set)
	if err != nil {
		return 0, err
	}
	defer release()
	return start(exe, args, h)
}

// executable returns the executable that the cache recorded for the source set, or builds it.
func executable(set *sourceSet) (string, func(), error) {
	if set.exe != "" {
		return set.exe, func() {}, nil
	}
	return build(set)
}

// copyFile copies the file at src to dst with the mode.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	syscall.ForkLock.RLock()
	staged, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+"-")
	if err != nil {
		syscall.ForkLock.RUnlock()
		return err
	}
	_, err = io.Copy(staged, in)
	if cerr := staged.Close(); err == nil {
		err = cerr
	}
	syscall.ForkLock.RUnlock()
	if err == nil {
		err = os.Chmod(staged.Name(), mode)
	}
	if err == nil {
		err = os.Rename(staged.Name(), dst)
	}
	if err != nil {
		os.Remove(staged.Name())
	}
	return err
}

// start runs an executable with the streams of the host.
func start(exe string, args []string, h Host) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = h.Dir
	cmd.Stdin, cmd.Stdout, cmd.Stderr = h.Stdin, h.Stdout, h.Stderr
	cmd.Env = append(os.Environ(), rlr.ParentEnv+"="+strconv.Itoa(os.Getpid()))
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case s := <-signals:
				cmd.Process.Signal(s)
			case <-done:
				return
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	var exit *exec.ExitError
	switch {
	case err == nil:
		return ExitOK, nil
	case errors.As(err, &exit):
		if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return 128 + int(ws.Signal()), nil
		}
		return exit.ExitCode(), nil
	}
	return 0, err
}
