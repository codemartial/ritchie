// Package pack builds and reads a runtime pack, which is a directory that holds what
// the build of a generated program needs besides its code: the compiled archives of
// the runtime packages and of every package they import, and the compile and link
// tools that read them.
package pack

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	manifestName = "manifest.json"
	importsName  = "importcfg"
	archivesName = "pkg"
	toolsName    = "tool"
)

// Pack is the manifest of a runtime pack with its directory.
type Pack struct {
	Dir          string   `json:"-"`
	GOOS         string   `json:"goos"`
	GOARCH       string   `json:"goarch"`
	Compiler     string   `json:"compiler"`
	Runtime      string   `json:"runtime"`
	CompileFlags []string `json:"compileFlags"`
	LinkFlags    []string `json:"linkFlags"`
}

// Open reads the manifest of the pack in a directory and reports an error for a pack of another platform.
func Open(dir string) (*Pack, error) {
	data, err := os.ReadFile(filepath.Join(dir, manifestName))
	if err != nil {
		return nil, err
	}
	p := &Pack{Dir: dir}
	if err := json.Unmarshal(data, p); err != nil {
		return nil, fmt.Errorf("the manifest in %s cannot be read: %w", dir, err)
	}
	if p.GOOS != runtime.GOOS || p.GOARCH != runtime.GOARCH {
		return nil, fmt.Errorf("the pack in %s is for %s/%s and not for %s/%s", dir, p.GOOS, p.GOARCH, runtime.GOOS, runtime.GOARCH)
	}
	return p, nil
}

// Tool returns the path of a tool of the pack.
func (p *Pack) Tool(name string) string { return filepath.Join(p.Dir, toolsName, executable(name)) }

// Imports returns the import configuration of the pack, whose paths are relative to the directory of the pack.
func (p *Pack) Imports() ([]byte, error) { return os.ReadFile(filepath.Join(p.Dir, importsName)) }

func executable(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// Source is the source of the runtime, which is the files that a generated program compiles with.
type Source struct {
	paths []string
	data  [][]byte
	tags  string
}

const ephemeralTag = "ephemeral"

// Tags returns the build tags of a runtime that keeps the data of a program in memory, or of one with a database.
func Tags(ephemeral bool) string {
	if ephemeral {
		return ephemeralTag
	}
	return ""
}

// ReadSource reads the runtime source in the src directory of a compiler source tree, which compiles with the build tags.
func ReadSource(root, tags string) (*Source, error) {
	s := &Source{tags: tags}
	add := func(path string) error {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
		s.paths, s.data = append(s.paths, path), append(s.data, data)
		return err
	}
	for _, dir := range []string{"rlr", "monolith"} {
		err := fs.WalkDir(os.DirFS(root), dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			return add(path)
		})
		if err != nil {
			return nil, err
		}
	}
	return s, errors.Join(add("go.mod"), add("go.sum"))
}

// Digest returns the SHA-256 digest of the paths and contents of the source and of the experiment and the tags that build it.
func (s *Source) Digest() string {
	sum := sha256.New()
	fmt.Fprintln(sum, Experiment, s.tags)
	for i, path := range s.paths {
		fmt.Fprintf(sum, "%s %d\n", path, len(s.data[i]))
		sum.Write(s.data[i])
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// Write writes the source into a directory.
func (s *Source) Write(dir string) error {
	for i, path := range s.paths {
		path = filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, s.data[i], 0o644); err != nil {
			return err
		}
	}
	return nil
}

// imports returns a main package that imports every runtime package of the source.
func (s *Source) imports() []byte {
	var b bytes.Buffer
	b.WriteString("package main\n\n")
	last := ""
	for _, path := range s.paths {
		if dir := filepath.ToSlash(filepath.Dir(filepath.FromSlash(path))); dir != "." && dir != last {
			fmt.Fprintf(&b, "import _ \"ritchie.dev/%s\"\n", dir)
			last = dir
		}
	}
	b.WriteString("\nfunc main() {}\n")
	return b.Bytes()
}

const Experiment = "GOEXPERIMENT=simd"

// Command returns a go command that runs in the tree of a generated program with the tags of the source and without the settings of the user.
func (s *Source) Command(tree string, args ...string) *exec.Cmd {
	cmd := exec.Command("go", args...)
	cmd.Dir = tree
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-tags="+s.tags, "GOPROXY=off", "CGO_ENABLED=0", Experiment)
	return cmd
}

// Build compiles the runtime source with the go command and writes the pack into a directory, with the manifest last.
func Build(s *Source, out string) error {
	out, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	tree, err := os.MkdirTemp("", "ritchie-pack-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tree)
	if err := s.Write(tree); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(tree, "main.go"), s.imports(), 0o644); err != nil {
		return err
	}
	env, err := s.goTool(tree, "env", "GOOS", "GOARCH", "GOTOOLDIR")
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSpace(env), "\n")
	if len(fields) != 3 {
		return fmt.Errorf("go env printed %q", env)
	}
	p := Pack{Dir: out, GOOS: fields[0], GOARCH: fields[1], Runtime: s.Digest()}
	if err := os.MkdirAll(filepath.Join(out, toolsName), 0o755); err != nil {
		return err
	}
	for _, name := range []string{"compile", "link"} {
		if err := copyFile(filepath.Join(fields[2], executable(name)), p.Tool(name), 0o755); err != nil {
			return err
		}
	}
	version, err := exec.Command(p.Tool("compile"), "-V=full").Output()
	if err != nil {
		return fmt.Errorf("compile -V=full: %w", err)
	}
	p.Compiler = strings.TrimSpace(string(version))
	if err := s.archives(tree, out); err != nil {
		return err
	}
	plan, err := s.goTool(tree, "build", "-n", "-a", "-trimpath", "-gcflags=all=-dwarf=false", "-ldflags=-s -w", "-o", "program", ".")
	if err != nil {
		return err
	}
	if p.CompileFlags, p.LinkFlags, err = flags(plan); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "\t")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, manifestName), append(data, '\n'), 0o644)
}

// goTool runs the go command in a tree and returns everything it prints.
func (s *Source) goTool(tree string, args ...string) (string, error) {
	out, err := s.Command(tree, args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("go %s: %w\n%s", args[0], err, bytes.TrimSpace(out))
	}
	return string(out), nil
}

// archives compiles every package that the main package of the tree imports and copies each archive into the pack.
func (s *Source) archives(tree, out string) error {
	list, err := s.goTool(tree, "list", "-trimpath", "-gcflags=all=-dwarf=false", "-export", "-deps", "-f", `{{if and .Export (ne .Name "main")}}{{.ImportPath}} {{.Export}}{{end}}`, ".")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(out, archivesName), 0o755); err != nil {
		return err
	}
	var imports bytes.Buffer
	for i, line := range strings.Split(strings.TrimSpace(list), "\n") {
		path, export, ok := strings.Cut(line, " ")
		if !ok {
			return fmt.Errorf("go list printed %q", line)
		}
		archive := fmt.Sprintf("%s/%03d.a", archivesName, i)
		if err := copyFile(export, filepath.Join(out, filepath.FromSlash(archive)), 0o644); err != nil {
			return err
		}
		fmt.Fprintf(&imports, "packagefile %s=%s\n", path, archive)
	}
	return os.WriteFile(filepath.Join(out, importsName), imports.Bytes(), 0o644)
}

// copyFile copies the file at src to dst with a mode.
func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	to, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(to, in)
	return errors.Join(err, to.Close())
}

// flags returns the flags of a printed build plan that do not belong to one build alone.
func flags(plan string) (compile, link []string, err error) {
	for _, line := range strings.Split(plan, "\n") {
		words := split(line)
		for len(words) > 0 && strings.Contains(words[0], "=") {
			words = words[1:]
		}
		if len(words) == 0 {
			continue
		}
		switch name := strings.TrimSuffix(filepath.Base(words[0]), ".exe"); {
		case name == "compile" && forMain(words):
			compile = kept(words[1:])
		case name == "link":
			link = kept(words[1:])
		}
	}
	if compile == nil || link == nil {
		return nil, nil, errors.New("the build plan of the go command has no compile or link step for the main package")
	}
	return compile, link, nil
}

// forMain reports whether the words of a compile step carry the package path main.
func forMain(words []string) bool {
	for i, w := range words[:len(words)-1] {
		if w == "-p" && words[i+1] == "main" {
			return true
		}
	}
	return false
}

// kept returns the flags of a tool step that every build of a main package shares.
func kept(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-o" || a == "-importcfg" || a == "-trimpath" || a == "-buildid" || a == "-p":
			i++
		case strings.HasPrefix(a, "-buildid=") || strings.HasPrefix(a, "-c="):
		case a == "-goversion":
			out = append(out, a, args[i+1])
			i++
		case strings.HasPrefix(a, "-"):
			out = append(out, a)
		}
	}
	return out
}

// split divides a line of a build plan into words at spaces outside double and single quotes and removes the quotes.
func split(line string) []string {
	var words []string
	var word strings.Builder
	quote, open := rune(0), false
	for _, r := range line {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '"' || r == '\''):
			quote, open = r, true
		case quote == 0 && r == ' ':
			if open || word.Len() > 0 {
				words = append(words, word.String())
			}
			word.Reset()
			open = false
		default:
			word.WriteRune(r)
		}
	}
	if open || word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}
