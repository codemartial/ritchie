package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Metrics is records/S<k>/metrics.json: the mechanical measurements of one
// stage, with no model involved.
type Metrics struct {
	Track      string `json:"track"`
	Stage      int    `json:"stage"`
	Head       string `json:"head"`
	Judged     string `json:"judgedCommit"`
	WalkedBack int    `json:"walkedBack"`
	Built      bool   `json:"built"`
	Test       struct {
		Status string `json:"status"` // pass, fail, none, timeout
		Passed int    `json:"passed"`
		Failed int    `json:"failed"`
	} `json:"test"`
	// Lines are cloc code lines of the commit's own code; Loc has the
	// full count and Deps the code of its dependencies.
	Lines struct {
		Total int `json:"total"`
		Test  int `json:"test"`
		Files int `json:"files"`
	} `json:"lines"`
	Loc  Loc    `json:"loc"`
	Deps DepLoc `json:"dependencies"`
	// Sizes are the bytes of the same code and of its dependencies.
	Sizes *Sizes `json:"sizes,omitempty"`
	Diff  struct {
		Added     int      `json:"added"`
		Deleted   int      `json:"deleted"`
		PrevLines int      `json:"prevLines"`
		Churn     float64  `json:"churn"`
		Changed   int      `json:"filesChanged"`
		Created   []string `json:"filesCreated"`
		Removed   []string `json:"filesRemoved"`
		Renamed   []string `json:"filesRenamed"`
	} `json:"diff"`
	Modules        []string `json:"modules"`
	ModulesCreated []string `json:"modulesCreated"`
	ModulesRemoved []string `json:"modulesRemoved"`
	Exported       int      `json:"exported"`
	ExportedDelta  int      `json:"exportedDelta"`
	Graph          Graph    `json:"graph"`
	Requirements   bool     `json:"requirementsChanged"`
	Defects        bool     `json:"defectsFiled"`
	Coder          struct {
		CostUSD   float64 `json:"costUSD"`
		BudgetUSD float64 `json:"budgetUSD"`
		Steps     int     `json:"steps"`
		ToolCalls int     `json:"toolCalls"`
		Wall      float64 `json:"wallSeconds"`
		Status    string  `json:"status"`
		Commits   int     `json:"commits"`
		Warned    bool    `json:"warned"`
	} `json:"coder"`
	Flags []string `json:"flags"`
}

// Flag thresholds; to be set from the pilot.
const (
	wheelspinSteps   = 40
	wheelspinLines   = 30
	earlyStopFrac    = 0.3
	sandboxProfileSB = `(version 1)
(allow default)
(deny file-write*)
(allow file-write* (subpath (param "TREE")) (subpath (param "CACHE")) (subpath (param "HOME2")) (subpath "/private/tmp") (subpath "/private/var/folders") (subpath "/dev"))
(deny network-outbound)
(allow network-outbound (remote ip "localhost:*"))
(allow network-outbound (remote unix-socket))
`
)

// testCommand runs the coder's test script.
const testCommand = "sh ./test.sh"

// hasTests reports whether the coder left a test script in the tree.
func hasTests(tree string) bool {
	_, err := os.Stat(filepath.Join(tree, "test.sh"))
	return err == nil
}

// shell runs a command of the language in dir under a macOS sandbox that
// allows writes only to dir and the caches and no network beyond localhost,
// because the command runs code a coder wrote.
func shell(ctx context.Context, c *Config, t Track, l Language, dir, script string, limit time.Duration) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	prof := filepath.Join(c.Root, "cache", "measure.sb")
	if err := writeOnce(prof, []byte(sandboxProfileSB)); err != nil {
		return "", -1, err
	}
	cmd := exec.CommandContext(ctx, "sandbox-exec", "-f", prof,
		"-D", "TREE="+dir, "-D", "CACHE="+filepath.Join(c.Work, "cache"), "-D", "HOME2="+t.home(c),
		"sh", "-c", script)
	cmd.Dir = dir
	env := append(os.Environ(), gitEnv()...)
	env = append(env, "PATH="+strings.Join(append(append([]string{}, l.Path...), os.Getenv("PATH")), ":"))
	for k, v := range trackEnv(c, t, l) {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	endGroup(cmd.Process.Pid) // servers and watchers a build or test left running
	tidy(t.String()+" measure", dir)
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), code, ctx.Err()
	}
	return out.String(), code, nil
}

// measure exports the stage's last building commit, builds and tests it,
// and computes the mechanical metrics.
func measure(ctx context.Context, c *Config, t Track, k int) (*Metrics, error) {
	l, err := c.lang(t.Lang)
	if err != nil {
		return nil, err
	}
	ws, sd := t.ws(c), t.stageDir(c, k)
	m := &Metrics{Track: t.String(), Stage: k}
	var rec CoderRecord
	if err := readJSON(filepath.Join(sd, "coder.json"), &rec); err != nil {
		return nil, fmt.Errorf("%s S%d: no coder record: %w", t, k, err)
	}
	m.Coder.CostUSD, m.Coder.BudgetUSD = rec.Outcome.CostUSD, rec.Limits.BudgetUSD
	m.Coder.Steps, m.Coder.ToolCalls = rec.Outcome.Steps, rec.Outcome.ToolCalls
	m.Coder.Wall, m.Coder.Status = rec.Outcome.WallSeconds, rec.Outcome.Status
	m.Coder.Commits, m.Coder.Warned = rec.Commits, rec.Outcome.Warned

	tag := stageTag(k)
	m.Head, _ = gitTrim(ws, "rev-parse", tag)
	revs, err := gitTrim(ws, "rev-list", "--first-parent", stageTag(k-1)+".."+tag)
	if err != nil {
		return nil, err
	}
	list := strings.Fields(revs)
	if len(list) == 0 {
		list = []string{m.Head}
	}
	tree := filepath.Join(sd, "tree")
	buildLog := &strings.Builder{}
	limit := time.Duration(c.BuildMinutes) * time.Minute
	for i, rev := range list {
		if i >= c.WalkBack {
			break
		}
		os.RemoveAll(tree)
		if err := export(ws, rev, tree); err != nil {
			return nil, err
		}
		withDeps(ws, tree)
		out, code, err := shell(ctx, c, t, l, tree, l.Build, limit)
		fmt.Fprintf(buildLog, "=== %s exit %d err %v\n%s\n", rev, code, err, out)
		if err != nil || code != 0 {
			// A commit whose own test.sh passes builds too. The coder's script
			// may compile in a way that the configured command does not.
			if !hasTests(tree) {
				continue
			}
			out, code, err = shell(ctx, c, t, l, tree, testCommand, limit)
			fmt.Fprintf(buildLog, "=== %s test.sh exit %d err %v\n%s\n", rev, code, err, out)
			if err != nil || code != 0 {
				continue
			}
			// The later test run starts from a clean export.
			os.RemoveAll(tree)
			if err := export(ws, rev, tree); err != nil {
				return nil, err
			}
			withDeps(ws, tree)
		}
		m.Built, m.Judged, m.WalkedBack = true, rev, i
		break
	}
	os.WriteFile(filepath.Join(sd, "build.log"), []byte(buildLog.String()), 0o644)
	if !m.Built {
		m.Judged = m.Head
		os.RemoveAll(tree)
		if err := export(ws, m.Head, tree); err != nil {
			return nil, err
		}
		withDeps(ws, tree)
	}

	// Every language is tested the same way: the coder's test.sh, or no
	// tests at all.
	if !hasTests(tree) {
		m.Test.Status = "none"
	} else {
		out, code, err := shell(ctx, c, t, l, tree, testCommand, limit)
		os.WriteFile(filepath.Join(sd, "test.log"), []byte(out), 0o644)
		m.Test.Passed, m.Test.Failed = testCounts(out)
		switch {
		case err != nil:
			m.Test.Status = "timeout"
		case code == 0:
			m.Test.Status = "pass"
		default:
			m.Test.Status = "fail"
		}
	}
	// Dependencies are counted while the export has them installed.
	if m.Deps, err = depLoc(ctx, c, t, l, tree); err != nil {
		return nil, err
	}
	s := depSizes(ctx, c, t, l, tree)
	// The build and the tests write into the tree; the judge reads the
	// commit as checked in.
	os.RemoveAll(tree)
	if err := export(ws, m.Judged, tree); err != nil {
		return nil, err
	}

	// Dependencies were measured with the build's tree; the own source is
	// the commit as checked in.
	s.Source, s.Test = ownSizes(l, tree)
	m.Sizes = &s
	if m.Loc, m.Lines.Test, err = ownLoc(ctx, c, l, tree); err != nil {
		return nil, err
	}
	m.Lines.Total, m.Lines.Files = m.Loc.Code, m.Loc.Files
	if err := diffStats(ws, l, stageTag(k-1), m.Judged, m); err != nil {
		return nil, err
	}
	m.Graph = moduleGraph(t.Lang, tree, l)
	m.Modules = m.Graph.Modules
	for _, n := range m.Graph.Exports {
		m.Exported += n
	}
	var prev Metrics
	if k > 0 && readJSON(filepath.Join(t.stageDir(c, k-1), "metrics.json"), &prev) == nil {
		m.ModulesCreated = minus(m.Modules, prev.Modules)
		m.ModulesRemoved = minus(prev.Modules, m.Modules)
		m.ExportedDelta = m.Exported - prev.Exported
	} else {
		m.ModulesCreated = m.Modules
		m.ExportedDelta = m.Exported
	}
	changed, _ := gitTrim(ws, "diff", "--name-only", stageTag(k-1), m.Judged, "--", "REQUIREMENTS.md")
	m.Requirements = changed != ""
	_, err = os.Stat(filepath.Join(tree, "DEFECTS.md"))
	m.Defects = err == nil

	if m.Coder.Steps >= wheelspinSteps && m.Diff.Added+m.Diff.Deleted < wheelspinLines {
		m.Flags = append(m.Flags, "wheelspin")
	}
	if m.Coder.Status == "done" && m.Coder.CostUSD < earlyStopFrac*m.Coder.BudgetUSD && !m.Requirements {
		m.Flags = append(m.Flags, "early-stop")
	}
	if !m.Built {
		m.Flags = append(m.Flags, "no-building-commit")
	}
	return m, writeJSON(filepath.Join(sd, "metrics.json"), m)
}

var (
	passedRe = regexp.MustCompile(`(?i)(\d+)\s+(?:passed|pass\b|tests? passed)`)
	failedRe = regexp.MustCompile(`(?i)(\d+)\s+(?:failed|fail\b|tests? failed)`)
)

func testCounts(out string) (int, int) {
	sum := func(re *regexp.Regexp) int {
		n := 0
		for _, m := range re.FindAllStringSubmatch(out, -1) {
			v, _ := strconv.Atoi(m[1])
			n += v
		}
		return n
	}
	return sum(passedRe), sum(failedRe)
}

var testName = regexp.MustCompile(`(?i)(^test_|_test\.|\.test\.|\.spec\.|_spec\.|^tests?\.|^spec\.)`)

// isTestPath reports a test file: under a test directory, or named as a
// test (x_test.rs, x.test.ts, x.spec.ts, test_x.ri, tests.ri).
func isTestPath(f string) bool {
	parts := strings.Split(strings.ToLower(f), "/")
	for _, d := range parts[:len(parts)-1] {
		switch d {
		case "test", "tests", "__tests__", "spec", "specs", "e2e":
			return true
		}
	}
	return testName.MatchString(parts[len(parts)-1])
}

func hasExt(f string, l Language) bool {
	for _, e := range l.Extensions {
		if strings.HasSuffix(f, e) {
			return true
		}
	}
	return false
}

// withDeps clones the dependencies the coder installed into the export,
// because measurement has no network: node_modules for TypeScript. Rust
// builds offline from the track's own crate cache.
func withDeps(ws, tree string) {
	src := filepath.Join(ws, "node_modules")
	if _, err := os.Stat(src); err != nil {
		return
	}
	if _, err := os.Stat(filepath.Join(tree, "node_modules")); err == nil {
		return
	}
	exec.Command("cp", "-cR", src, filepath.Join(tree, "node_modules")).Run()
}

// excluded reports whether a slash path lies under a name the language
// excludes (build output, dependencies, lockfiles).
func excluded(f string, l Language) bool {
	for _, part := range strings.Split(f, "/") {
		for _, x := range l.Exclude {
			if ok, _ := path.Match(x, part); ok {
				return true
			}
		}
	}
	return false
}

func counted(f string, l Language) bool { return hasExt(f, l) && !excluded(f, l) }

// pathspecs leaves the language's excluded names out of a git diff.
func pathspecs(l Language) []string {
	out := []string{"--", "."}
	for _, x := range l.Exclude {
		out = append(out, ":(exclude,glob)**/"+x, ":(exclude,glob)**/"+x+"/**")
	}
	return out
}

// numstat parses git diff --numstat -z output into (added, deleted, path)
// with the new path of a rename.
func numstat(out string) [][3]string {
	var rows [][3]string
	f := strings.Split(out, "\x00")
	for i := 0; i < len(f); i++ {
		parts := strings.SplitN(f[i], "\t", 3)
		if len(parts) < 3 {
			continue
		}
		p := parts[2]
		if p == "" && i+2 < len(f) { // rename: empty path, then old and new
			p = f[i+2]
			i += 2
		}
		rows = append(rows, [3]string{parts[0], parts[1], p})
	}
	return rows
}

// diffStats fills the diff figures between the previous stage and rev,
// counting only files of the language outside its excluded names.
func diffStats(ws string, l Language, base, rev string, m *Metrics) error {
	num, err := git(ws, "diff", "--numstat", "-z", "-M", base, rev)
	if err != nil {
		return err
	}
	for _, r := range numstat(num) {
		if !counted(r[2], l) {
			continue
		}
		a, _ := strconv.Atoi(r[0])
		d, _ := strconv.Atoi(r[1])
		m.Diff.Added += a
		m.Diff.Deleted += d
		m.Diff.Changed++
	}
	prev, err := git(ws, "diff", "--numstat", "-z", "stage-init", base)
	if err != nil {
		return err
	}
	for _, r := range numstat(prev) {
		if counted(r[2], l) {
			a, _ := strconv.Atoi(r[0])
			m.Diff.PrevLines += a
		}
	}
	if m.Diff.PrevLines > 0 {
		m.Diff.Churn = float64(m.Diff.Deleted) / float64(m.Diff.PrevLines)
	}
	st, err := git(ws, "diff", "--name-status", "-z", "-M", base, rev)
	if err != nil {
		return err
	}
	f := strings.Split(st, "\x00")
	for i := 0; i+1 < len(f); i++ {
		code := f[i]
		if code == "" {
			continue
		}
		switch code[0] {
		case 'R', 'C':
			if i+2 < len(f) && counted(f[i+2], l) && code[0] == 'R' {
				m.Diff.Renamed = append(m.Diff.Renamed, f[i+1]+" -> "+f[i+2])
			}
			i += 2
		case 'A':
			if counted(f[i+1], l) {
				m.Diff.Created = append(m.Diff.Created, f[i+1])
			}
			i++
		case 'D':
			if counted(f[i+1], l) {
				m.Diff.Removed = append(m.Diff.Removed, f[i+1])
			}
			i++
		default:
			i++
		}
	}
	return nil
}

func minus(a, b []string) []string {
	var out []string
	for _, x := range a {
		if !contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}
