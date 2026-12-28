// This file checks an installed compiler: its builds without the go command, its error
// for an unusable runtime, its builds after an edit, and the build without a database.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"ritchie.dev/internal/pack"
)

const (
	plainProgram   = "main() {\n\tprint(1 + 1)\n}\n"
	serviceProgram = "@Greeter {}\n\n@Greeter.hi(String s) -> String {\n\treturn f\"hello {s}\"\n}\n\nmain() {\n\tprint(@Greeter.hi(\"x\"))\n}\n"
	failingProgram = "half(Int n) -> Int {\n\treturn 10 / n\n}\n\nmain() {\n\tprint(half(0))\n}\n"
	entityProgram  = "$Note { unique String title }\n\n$Note.text() -> String {\n\treturn self.title\n}\n\nmain() {\n\tcreate $Note { title: \"milk\" }\n\tprint($Note[title: \"milk\"].text())\n}\n"
	mainModule     = "main() {\n\tprint(z::Tag.label(1))\n}\n"
)

var tree, prefix string

func TestMain(m *testing.M) {
	flag.Parse()
	os.Exit(func() int {
		if testing.Short() {
			return m.Run()
		}
		var err error
		if tree, err = filepath.Abs("../.."); err == nil {
			prefix, err = os.MkdirTemp("", "ritchie-build-")
		}
		if err == nil {
			defer os.RemoveAll(prefix)
			err = install(prefix, "")
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return m.Run()
	}())
}

// installed returns the path of the installed compiler.
func installed(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("builds the compiler and its runtime")
	}
	return filepath.Join(prefix, "bin", "ritchie")
}

// invoke runs the compiler on a program on standard input and returns its output and exit status.
func invoke(t *testing.T, exe, program, cache, path string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(exe, append(append([]string{"run"}, args...), "-")...)
	cmd.Dir = t.TempDir()
	cmd.Stdin = strings.NewReader(program)
	cmd.Env = append(os.Environ(), "XDG_CACHE_HOME="+cache, "PATH="+path)
	out, err := cmd.CombinedOutput()
	if err != nil && cmd.ProcessState == nil {
		t.Fatal(err)
	}
	return string(out), cmd.ProcessState.ExitCode()
}

func TestInstalledCompilerNeedsNoGoCommand(t *testing.T) {
	exe := installed(t)
	cases := []struct {
		name, program, want string
		status              int
	}{
		{"a program without services", plainProgram, "2\n", 0},
		{"a program with a service", serviceProgram, "hello x\n", 0},
		{"a program that ends with an error", failingProgram, "DivisionByZero!\n  at main\n  raised by half(n: 0)\n", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cache := t.TempDir()
			for range 2 {
				if got, status := invoke(t, exe, c.program, cache, t.TempDir()); got != c.want || status != c.status {
					t.Errorf("got %q with status %d, want %q with status %d", got, status, c.want, c.status)
				}
			}
		})
	}
}

func TestCompilerHoldsNoRuntimeSource(t *testing.T) {
	data, err := os.ReadFile(installed(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"\npackage rlr\n", "\npackage monolith\n"} {
		if strings.Contains(string(data), text) {
			t.Errorf("the compiler holds %q", text)
		}
	}
}

func TestUnusableRuntimeStatesFallback(t *testing.T) {
	installed(t)
	own := filepath.Join(t.TempDir(), "own")
	if err := os.CopyFS(own, os.DirFS(prefix)); err != nil {
		t.Fatal(err)
	}
	exe, pack := filepath.Join(own, "bin", "ritchie"), filepath.Join(own, "lib", "ritchie")
	manifest := filepath.Join(pack, "manifest.json")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		spoil func() error
	}{
		{"another platform", func() error {
			return os.WriteFile(manifest, []byte(strings.Replace(string(data), runtime.GOARCH, "wasm", 1)), 0o644)
		}},
		{"a missing manifest", func() error { return os.Remove(manifest) }},
		{"a missing pack", func() error { return os.RemoveAll(pack) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.spoil(); err != nil {
				t.Fatal(err)
			}
			got, status := invoke(t, exe, plainProgram, t.TempDir(), t.TempDir())
			if status != 2 || !strings.Contains(got, "cannot be used") || !strings.Contains(got, "--runtime-source=<tree>/src") {
				t.Errorf("got %q with status %d, want the error that states --runtime-source with status 2", got, status)
			}
		})
	}
	got, status := invoke(t, exe, plainProgram, t.TempDir(), os.Getenv("PATH"), "--runtime-source="+tree)
	if got != "2\n" || status != 0 {
		t.Errorf("with --runtime-source got %q with status %d, want %q with status 0", got, status, "2\n")
	}
}

func TestEditedModuleChangesProgram(t *testing.T) {
	exe := installed(t)
	dir, cache := t.TempDir(), t.TempDir()
	write := func(name, text string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("app.ritchie.toml", "[modules]\nmain = \"main\"\nz = \"z\"\n")
	write("main/main.ri", mainModule)
	for _, word := range []string{"first", "second", "first"} {
		write("z/z.ri", "Tag {}\n\nTag.label(Int n) -> String {\n\treturn f\""+word+" {n}\"\n}\n")
		cmd := exec.Command(exe, "run", "app.ritchie.toml")
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "XDG_CACHE_HOME="+cache)
		out, err := cmd.CombinedOutput()
		if want := word + " 1\n"; err != nil || string(out) != want {
			t.Errorf("got %q (%v), want %q", out, err, want)
		}
	}
}

func TestCollectionsReturnNullableRecursiveStructs(t *testing.T) {
	exe := installed(t)
	const declarations = "Node {\n\tInt v\n\tInt[] tags = []\n\tNode? next = none\n}\n\nKey { Int x }\n\n"
	cases := []struct{ name, body, want string }{
		{"first", "\tNode[] xs = [Node { v: 1 }]\n\tNode? x = first(xs)\n", "1"},
		{"last", "\tNode[] xs = [Node { v: 1 }, Node { v: 2 }]\n\tNode? x = last(xs)\n", "2"},
		{"first of no elements", "\tNode[] xs = []\n\tNode? x = first(xs)\n", "none"},
		{"first of nullable elements", "\tNode?[] xs = [none, Node { v: 1 }]\n\tNode? x = first(xs)\n", "none"},
		{"last of nullable elements", "\tNode?[] xs = [none, Node { v: 1 }]\n\tNode? x = last(xs)\n", "1"},
		{"get", "\t[String: Node] xs = [\"a\": Node { v: 1 }]\n\tNode? x = xs.get(\"a\")\n", "1"},
		{"get of a missing key", "\t[String: Node] xs = [\"a\": Node { v: 1 }]\n\tNode? x = xs.get(\"b\")\n", "none"},
		{"get of a nullable value", "\t[String: Node?] xs = [\"a\": Node { v: 1 }]\n\tNode? x = xs.get(\"a\")\n", "1"},
		{"get by a struct key", "\t[Key: Node] xs = [Key { x: 1 }: Node { v: 1 }]\n\tNode? x = xs.get(Key { x: 1 })\n", "1"},
		{"get of a nullable value by a struct key", "\t[Key: Node?] xs = [Key { x: 1 }: Node { v: 1 }]\n\tNode? x = xs.get(Key { x: 1 })\n", "1"},
	}
	cache := t.TempDir()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			program := declarations + "main() {\n" + c.body + "\tString before = f\"{xs}\"\n\tif x == none {\n\t\tprint(\"none\")\n\t\treturn\n\t}\n\tprint(x.v)\n\tx.v = 9\n\tx.tags = append(x.tags, 9)\n\tprint(before == f\"{xs}\")\n}\n"
			want := c.want + "\n"
			if c.want != "none" {
				want += "true\n"
			}
			if got, status := invoke(t, exe, program, cache, t.TempDir()); got != want || status != 0 {
				t.Errorf("got %q with status %d, want %q with status 0", got, status, want)
			}
		})
	}
}

func TestEphemeralInstallHoldsNoDatabase(t *testing.T) {
	installed(t)
	own := t.TempDir()
	if err := install(own, pack.Tags(true)); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(own, "bin", "ritchie")
	for _, path := range []string{exe, filepath.Join(own, "lib", "ritchie", "importcfg")} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), "modernc.org") {
			t.Errorf("%s mentions the packages of the database", path)
		}
	}
	cache := t.TempDir()
	if got, status := invoke(t, exe, entityProgram, cache, t.TempDir()); got != "milk\n" || status != 0 {
		t.Errorf("got %q with status %d, want %q with status 0", got, status, "milk\n")
	}
	got, status := invoke(t, exe, entityProgram, cache, t.TempDir(), "--data=notes.db")
	if status == 0 || !strings.Contains(got, "keeps data in memory only") {
		t.Errorf("with a database file got %q with status %d, want the error of a runtime without one", got, status)
	}
}
