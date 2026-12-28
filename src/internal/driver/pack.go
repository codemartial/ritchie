// This file finds the runtime pack of the compiler: the one that was installed with it,
// or, for a compiler that was built without one, a pack that is built once from a
// runtime source tree and kept in the cache.
package driver

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"ritchie.dev/internal/pack"
	"ritchie.dev/rlr"
)

const PackEnv = "RITCHIE_RUNTIME_PACK"

const SourceOption = "--runtime-source"

const packsDir = "runtime"

var runtimeDigest string

// runtimePack returns the pack that the invocation builds with.
func runtimePack(source string, c *cache) (*pack.Pack, error) {
	if source == "" && runtimeDigest == "" && os.Getenv(PackEnv) == "" {
		source = ownSource()
	}
	if source != "" {
		return sourcePack(source, c)
	}
	dir := os.Getenv(PackEnv)
	if dir == "" {
		exe, err := os.Executable()
		if err == nil {
			exe, err = filepath.EvalSymlinks(exe)
		}
		if err != nil {
			return nil, err
		}
		dir = filepath.Join(filepath.Dir(filepath.Dir(exe)), "lib", "ritchie")
	}
	p, err := pack.Open(dir)
	if err == nil && runtimeDigest != "" && p.Runtime != runtimeDigest {
		err = fmt.Errorf("the pack in %s belongs to another version of the compiler", dir)
	}
	if err != nil {
		return nil, missing(err)
	}
	return p, nil
}

// missing is the error of a compiler without a usable runtime pack, which states both remedies.
func missing(err error) error {
	option := ""
	if rlr.Ephemeral {
		option = " --ephemeral"
	}
	return fmt.Errorf(`the compiled runtime of this compiler cannot be used: %w
Install the compiler with its runtime from a compiler source tree:
    go -C <tree>/src run ./cmd/ritchie-build%s --prefix <dir>
or build the runtime from that tree for this command, which needs the go command:
    %s=<tree>/src`, err, option, SourceOption)
}

// ownSource returns the src directory of the tree that this compiler was built from.
func ownSource() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok || !filepath.IsAbs(file) {
		return ""
	}
	root := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	if !exists(filepath.Join(root, "go.mod")) {
		return ""
	}
	return root
}

// runtimeSource reads the runtime source that the option gives, or the one that this compiler was built from.
func runtimeSource(source string) (*pack.Source, error) {
	if source == "" {
		source = ownSource()
	}
	if source == "" {
		return nil, missing(errors.New("the build needs the runtime source"))
	}
	src, err := pack.ReadSource(source, pack.Tags(rlr.Ephemeral))
	if err != nil {
		return nil, fmt.Errorf("the runtime source cannot be read: %w", err)
	}
	return src, nil
}

// sourcePack returns the pack of a runtime source tree.
func sourcePack(source string, c *cache) (*pack.Pack, error) {
	src, err := runtimeSource(source)
	if err != nil {
		return nil, err
	}
	if c.dir == "" {
		return nil, errors.New("the runtime cannot be built from source, because this host has no cache directory")
	}
	packs := filepath.Join(c.dir, packsDir)
	dir := filepath.Join(packs, src.Digest())
	if p, err := pack.Open(dir); err == nil {
		use(dir)
		return p, nil
	}
	if err := os.MkdirAll(packs, 0o755); err != nil {
		return nil, err
	}
	unlock, err := lock(dir + ".lock")
	if err != nil {
		return nil, err
	}
	defer unlock()
	if p, err := pack.Open(dir); err == nil {
		return p, nil
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := pack.Build(src, dir); err != nil {
		return nil, fmt.Errorf("the runtime cannot be built from %s: %w", source, err)
	}
	retire(packs)
	return pack.Open(dir)
}

// lock creates a lock file that marks a pack as being built and returns the function that releases it.
func lock(path string) (func(), error) {
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			f.Close()
			return func() { os.Remove(path) }, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > 5*time.Minute {
			os.Remove(path)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// retire removes every pack but the two used last, unless one was used within the last hour.
func retire(packs string) {
	entries, err := os.ReadDir(packs)
	if err != nil {
		return
	}
	var dirs []os.FileInfo
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.IsDir() {
			dirs = append(dirs, info)
		}
	}
	slices.SortFunc(dirs, func(a, b os.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	for _, d := range dirs[min(2, len(dirs)):] {
		if time.Since(d.ModTime()) > time.Hour {
			os.RemoveAll(filepath.Join(packs, d.Name()))
		}
	}
}
