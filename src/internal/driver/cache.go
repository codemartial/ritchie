// This file keeps executables, compiled packages, and runtime packs of earlier builds
// in the cache directory of the host, under one limit on their size.
package driver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const cacheLimit = 512 << 20

const inUse = 2 * time.Minute

const (
	executables = "bin"
	objectsDir  = "obj"
	recordsDir  = "set"
)

// cache is the cache directory, or an empty directory name when the host has none.
type cache struct{ dir string }

// openCache returns the ritchie cache directory of the host, or a cache that keeps nothing when the host has none.
func openCache() *cache {
	dir := os.Getenv("XDG_CACHE_HOME")
	if !filepath.IsAbs(dir) {
		var err error
		if dir, err = os.UserCacheDir(); err != nil {
			return &cache{}
		}
	}
	dir = filepath.Join(dir, "ritchie")
	for _, kind := range []string{executables, objectsDir, recordsDir} {
		if os.MkdirAll(filepath.Join(dir, kind), 0o755) != nil {
			return &cache{}
		}
	}
	return &cache{dir: dir}
}

func exists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

// use marks a file of the cache as used, so that older files leave the cache first.
func use(path string) {
	now := time.Now()
	os.Chtimes(path, now, now)
}

// object returns the path of a file of a compiled package, or an empty path when the cache keeps nothing.
func (c *cache) object(name string) string {
	if c.dir == "" {
		return ""
	}
	path := filepath.Join(c.dir, objectsDir, name)
	use(path)
	return path
}

// keep moves an executable into the cache under the digest of its contents and returns its path there.
func (c *cache) keep(exe string) (string, error) {
	if c.dir == "" {
		return exe, nil
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	_, err = io.Copy(sum, f)
	f.Close()
	if err != nil {
		return "", err
	}
	path := filepath.Join(c.dir, executables, hex.EncodeToString(sum.Sum(nil)))
	if exists(path) {
		use(path)
		return path, nil
	}
	return path, os.Rename(exe, path)
}

// entry is the record of an accepted source set.
type entry struct {
	Executable string `json:"executable"`
	Units      bool   `json:"units"`
}

// key returns the digest of everything that determines the executable of a source set.
func (inv *invocation) key(set *sourceSet) string {
	compiler, err := os.Executable()
	if err != nil {
		return ""
	}
	info, err := os.Stat(compiler)
	if err != nil {
		return ""
	}
	h := inv.h
	sum := sha256.New()
	fmt.Fprintf(sum, "%s %d %d %q %q %q\n", compiler, info.Size(), info.ModTime().UnixNano(), runtimeDigest, inv.source, os.Getenv(PackEnv))
	fmt.Fprintf(sum, "%q %q %q %v %t %t %t %q\n", h.Providers, h.Target, h.Publication, h.Publications, h.Sequential, h.EveryCopy, inv.debug, set.name)
	for _, f := range set.files {
		fmt.Fprintf(sum, "%q %q %d %t %d\n", f.Path, f.Module, f.Index, f.BOM, len(f.Text))
		io.WriteString(sum, f.Text)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// recall completes a source set from the record of an earlier build of the same source set.
func (c *cache) recall(set *sourceSet) bool {
	if c.dir == "" || set.key == "" {
		return false
	}
	record := filepath.Join(c.dir, recordsDir, set.key)
	data, err := os.ReadFile(record)
	var e entry
	if err != nil || json.Unmarshal(data, &e) != nil {
		return false
	}
	exe := filepath.Join(c.dir, executables, filepath.Base(e.Executable))
	if !exists(exe) {
		return false
	}
	use(record)
	use(exe)
	set.exe, set.units = exe, e.Units
	return true
}

// record writes the record of a source set that was built, where a failure to write costs only the next build.
func (c *cache) record(set *sourceSet, exe string) {
	if c.dir == "" || set.key == "" {
		return
	}
	data, err := json.Marshal(entry{Executable: filepath.Base(exe), Units: set.units})
	if err != nil {
		return
	}
	path := filepath.Join(c.dir, recordsDir, set.key)
	staged := path + "-" + fmt.Sprint(os.Getpid(), "-", time.Now().UnixNano())
	if os.WriteFile(staged, data, 0o644) == nil && os.Rename(staged, path) != nil {
		os.Remove(staged)
	}
}

// trim removes the least recently used files beyond cacheLimit and the directories of interrupted builds.
func (c *cache) trim() {
	if c.dir == "" {
		return
	}
	type file struct {
		path string
		size int64
		used time.Time
	}
	var files []file
	var total int64
	for _, kind := range []string{executables, objectsDir, recordsDir} {
		entries, _ := os.ReadDir(filepath.Join(c.dir, kind))
		for _, e := range entries {
			if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
				files = append(files, file{filepath.Join(c.dir, kind, e.Name()), info.Size(), info.ModTime()})
				total += info.Size()
			}
		}
	}
	entries, _ := os.ReadDir(c.dir)
	for _, e := range entries {
		info, err := e.Info()
		if err == nil && strings.HasPrefix(e.Name(), "build-") && time.Since(info.ModTime()) > 24*time.Hour {
			os.RemoveAll(filepath.Join(c.dir, e.Name()))
		}
	}
	if total <= cacheLimit {
		return
	}
	slices.SortFunc(files, func(a, b file) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total <= cacheLimit || time.Since(f.used) < inUse {
			return
		}
		if err := os.Remove(f.path); err == nil || os.IsNotExist(err) {
			total -= f.size
		}
	}
}
