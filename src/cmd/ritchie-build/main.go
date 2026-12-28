// Command ritchie-build builds the ritchie command and its compiled runtime from the
// source tree of the compiler and installs both under one directory.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"ritchie.dev/internal/pack"
)

func main() {
	prefix := flag.String("prefix", "", "the directory that receives bin/ and lib/ritchie/")
	ephemeral := flag.Bool("ephemeral", false, "build a runtime that keeps the data of a program in memory and holds no database")
	flag.Parse()
	if *prefix == "" || flag.NArg() > 0 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/ritchie-build [--ephemeral] --prefix DIR")
		os.Exit(2)
	}
	if err := install(*prefix, pack.Tags(*ephemeral)); err != nil {
		fmt.Fprintf(os.Stderr, "ritchie-build: %v\n", err)
		os.Exit(1)
	}
}

// install builds the runtime pack and the command with the build tags.
func install(prefix, tags string) error {
	prefix, err := filepath.Abs(prefix)
	if err != nil {
		return err
	}
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "ritchie.dev").Output()
	if err != nil {
		return fmt.Errorf("the command runs in the src directory of the compiler: %w", err)
	}
	root := strings.TrimSpace(string(out))
	src, err := pack.ReadSource(root, tags)
	if err != nil {
		return err
	}
	bin, lib := filepath.Join(prefix, "bin"), filepath.Join(prefix, "lib")
	for _, dir := range []string{bin, lib} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	staged, err := os.MkdirTemp(lib, "ritchie-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}
	if err := pack.Build(src, staged); err != nil {
		return err
	}
	name := "ritchie"
	if strings.HasSuffix(os.Args[0], ".exe") {
		name += ".exe"
	}
	command := exec.Command("go", "build", "-trimpath", "-tags="+tags, "-ldflags=-s -w -X ritchie.dev/internal/driver.runtimeDigest="+src.Digest(), "-o", filepath.Join(bin, name), "./cmd/ritchie")
	command.Dir = root
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return err
	}
	scripts, err := filepath.Glob(filepath.Join(root, "bin", "rc*"))
	if err != nil {
		return err
	}
	for _, script := range scripts {
		data, err := os.ReadFile(script)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(bin, filepath.Base(script)), data, 0o755); err != nil {
			return err
		}
	}
	target := filepath.Join(lib, "ritchie")
	if err := os.RemoveAll(target); err != nil {
		return err
	}
	return os.Rename(staged, target)
}
