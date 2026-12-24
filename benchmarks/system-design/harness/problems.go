package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Problem is one problem of problems.md: a start and its changes.
type Problem struct {
	ID     string // P1
	Title  string
	Stages []string // request text of the start and each change, without headings
	Heads  []string // "Start", "Change 1", ...
}

var problemHead = regexp.MustCompile(`^## Problem (\d+): (.+)$`)

func loadProblems(root string) (map[string]*Problem, error) {
	b, err := os.ReadFile(filepath.Join(root, "problems.md"))
	if err != nil {
		return nil, err
	}
	out := map[string]*Problem{}
	var cur *Problem
	var text []string
	flush := func() {
		if cur != nil && len(cur.Heads) > len(cur.Stages) {
			cur.Stages = append(cur.Stages, strings.TrimSpace(strings.Join(text, "\n")))
		}
		text = nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if m := problemHead.FindStringSubmatch(line); m != nil {
			flush()
			cur = &Problem{ID: "P" + m[1], Title: m[2]}
			out[cur.ID] = cur
			continue
		}
		if cur == nil {
			continue
		}
		if h, ok := strings.CutPrefix(line, "### "); ok {
			flush()
			cur.Heads = append(cur.Heads, strings.TrimSpace(h))
			continue
		}
		if len(cur.Heads) > 0 {
			text = append(text, line)
		}
	}
	flush()
	for id, p := range out {
		if len(p.Stages) == 0 || p.Heads[0] != "Start" {
			return nil, fmt.Errorf("%s: no Start section", id)
		}
	}
	return out, nil
}

// statement returns the problem text up to and including stage k, with
// headings, as the judge reads it.
func (p *Problem) statement(k int) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# %s: %s\n", p.ID, p.Title)
	for i := 0; i <= k && i < len(p.Stages); i++ {
		fmt.Fprintf(&sb, "\n## %s\n\n%s\n", p.Heads[i], p.Stages[i])
	}
	return sb.String()
}

// checklist returns the section "## P<n> S<k>: ..." of checklists/P<n>.md.
func checklist(root, problem string, k int) (string, error) {
	b, err := os.ReadFile(filepath.Join(root, "checklists", problem+".md"))
	if err != nil {
		return "", err
	}
	head := fmt.Sprintf("## %s S%d:", problem, k)
	s := string(b)
	i := strings.Index(s, head)
	if i < 0 {
		return "", fmt.Errorf("%s: no section %q", problem, head)
	}
	rest := s[i+len(head):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return head + rest, nil
}
