package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// gitEnv keeps the user's git configuration, hooks, and signing out of the
// workspaces, for the harness and for coders alike.
func gitEnv() []string {
	return []string{
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=coder",
		"GIT_AUTHOR_EMAIL=coder@bench.invalid",
		"GIT_COMMITTER_NAME=coder",
		"GIT_COMMITTER_EMAIL=coder@bench.invalid",
		"GIT_TERMINAL_PROMPT=0",
	}
}

func git(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitEnv()...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return out.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func gitTrim(dir string, args ...string) (string, error) {
	s, err := git(dir, args...)
	return strings.TrimSpace(s), err
}

// initWorkspace creates the track repository with an empty commit tagged
// stage-init, the base of the first stage's diff.
func initWorkspace(ws string) error {
	if _, err := os.Stat(ws + "/.git"); err == nil {
		return nil
	}
	if err := os.MkdirAll(ws, 0o755); err != nil {
		return err
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"commit", "-q", "--allow-empty", "-m", "empty repository"},
		{"tag", "stage-init"},
	} {
		if _, err := git(ws, args...); err != nil {
			return err
		}
	}
	return nil
}

func stageTag(k int) string {
	if k < 0 {
		return "stage-init"
	}
	return fmt.Sprintf("stage-%d", k)
}

func tagExists(ws, tag string) bool {
	_, err := git(ws, "rev-parse", "-q", "--verify", "refs/tags/"+tag)
	return err == nil
}

// export writes the tree of rev into dir, which must not exist.
func export(ws, rev, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	cmd := exec.Command("sh", "-c", `git archive --format=tar "$1" | tar -x -C "$2"`, "sh", rev, dir)
	cmd.Dir = ws
	cmd.Env = append(os.Environ(), gitEnv()...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("export %s: %v: %s", rev, err, out)
	}
	return nil
}

// commitsSince lists the commits after base up to HEAD, newest first.
func commitsSince(ws, base string) ([]string, error) {
	s, err := gitTrim(ws, "rev-list", base+"..HEAD")
	if err != nil || s == "" {
		return nil, err
	}
	return strings.Fields(s), nil
}
