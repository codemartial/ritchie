package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Track is one (problem, language, model, replica) run.
type Track struct {
	Problem string
	Lang    string
	Model   string
	Replica int
}

func (t Track) String() string {
	return fmt.Sprintf("%s/%s/%s/r%d", t.Problem, t.Lang, t.Model, t.Replica)
}

func parseTrack(s string) (Track, error) {
	var t Track
	parts := strings.Split(s, "/")
	if len(parts) != 4 {
		return t, fmt.Errorf("track %q: want P/lang/model/rN", s)
	}
	t.Problem, t.Lang, t.Model = parts[0], parts[1], parts[2]
	_, err := fmt.Sscanf(parts[3], "r%d", &t.Replica)
	return t, err
}

func (t Track) dir(c *Config) string { return filepath.Join(c.Root, "runs", t.String()) }

// work is the track's directory under work/, named by a hash so that
// nothing a coder can see names the benchmark, the problem, the model, or
// the replica.
func (t Track) work(c *Config) string {
	h := sha256.Sum256([]byte("bench:" + t.String()))
	return filepath.Join(c.Work, hex.EncodeToString(h[:5]))
}

func (t Track) ws(c *Config) string      { return filepath.Join(t.work(c), "system") }
func (t Track) records(c *Config) string { return filepath.Join(t.dir(c), "records") }

// home holds the track's tool caches and configuration, outside the
// workspace so a coder does not commit them.
func (t Track) home(c *Config) string { return filepath.Join(t.work(c), "home") }

// trackEnv is the language's environment plus the track's own cache and
// configuration directories.
func trackEnv(c *Config, t Track, l Language) map[string]string {
	env := map[string]string{
		"XDG_CACHE_HOME":  filepath.Join(t.home(c), "cache"),
		"XDG_CONFIG_HOME": filepath.Join(t.home(c), "config"),
	}
	for k, v := range l.Env {
		env[k] = strings.ReplaceAll(v, "{TRACK_HOME}", t.home(c))
	}
	os.MkdirAll(env["XDG_CACHE_HOME"], 0o755)
	os.MkdirAll(env["XDG_CONFIG_HOME"], 0o755)
	return env
}

func (t Track) stageDir(c *Config, k int) string {
	return filepath.Join(t.records(c), fmt.Sprintf("S%d", k))
}

// StageLimits are the limits of one coder stage.
type StageLimits struct {
	BudgetUSD float64 `json:"budgetUSD"`
	MaxTurns  int     `json:"maxTurns"`
	WallMin   int     `json:"wallMinutes"`
	Effort    string  `json:"effort"`
}

// CoderRecord is records/S<k>/coder.json.
type CoderRecord struct {
	Track       string      `json:"track"`
	Stage       int         `json:"stage"`
	Attempt     int         `json:"attempt"`
	Limits      StageLimits `json:"limits"`
	Outcome     Outcome     `json:"outcome"`
	Started     time.Time   `json:"started"`
	Commits     int         `json:"commits"`
	Uncommitted int         `json:"uncommittedFiles"`
	Head        string      `json:"head"`
}

const warning = "About 80% of your budget is used. Bring the work to a state that builds and commit it."

func fill(s string, vars map[string]string) string {
	for k, v := range vars {
		s = strings.ReplaceAll(s, "{"+k+"}", v)
	}
	return s
}

// coderPrompt fills prompts/coder.md for one stage. The template's HTML
// comments are notes for the harness and are not sent.
func coderPrompt(c *Config, t Track, p *Problem, k int, lim StageLimits) (string, error) {
	b, err := os.ReadFile(filepath.Join(c.Root, "prompts", "coder.md"))
	if err != nil {
		return "", err
	}
	tpl := stripComments(string(b))
	l, err := c.lang(t.Lang)
	if err != nil {
		return "", err
	}
	entry := "The repository holds the organisation's current system. Make the change that the request below describes."
	if k == 0 {
		entry = "The repository is empty. Build the system that the request below describes."
	}
	note := l.Note
	if note != "" {
		note = "\n" + note
	}
	out := fill(tpl, map[string]string{
		"LANGUAGE":      l.Display,
		"WORKSPACE":     t.ws(c),
		"LANGUAGE_NOTE": note,
		"ENTRY":         entry,
		"REQUEST_TEXT":  p.Stages[k],
		"BUDGET":        fmt.Sprintf("$%.2f of model usage at API list prices", lim.BudgetUSD),
	})
	return strings.TrimSpace(out) + "\n", nil
}

func stripComments(s string) string {
	for {
		i := strings.Index(s, "<!--")
		if i < 0 {
			return s
		}
		j := strings.Index(s[i:], "-->")
		if j < 0 {
			return s[:i]
		}
		s = s[:i] + s[i+j+3:]
	}
}

// sandboxSettings is the --settings JSON of a coder: Bash runs in the
// sandbox with no way out, reads only the workspace and the language's
// material, writes only the workspace and the language's caches, and
// reaches only the language's registries.
func sandboxSettings(c *Config, l Language, t Track) string {
	allowRead := append([]string{t.ws(c), t.home(c)}, l.AllowRead...)
	allowRead = append(allowRead, l.Material...)
	s := map[string]any{
		"sandbox": map[string]any{
			"enabled":                  true,
			"failIfUnavailable":        true,
			"allowUnsandboxedCommands": false,
			"autoAllowBashIfSandboxed": true,
			"filesystem": map[string]any{
				"denyRead":   c.DenyRead,
				"allowRead":  allowRead,
				"allowWrite": append([]string{t.home(c)}, l.AllowWrite...),
			},
			"network": map[string]any{
				"allowedDomains":  orEmpty(l.Domains),
				"strictAllowlist": true,
				// Servers on localhost, so coders can test HTTP layers.
				"allowLocalBinding": true,
			},
		},
		"permissions": map[string]any{
			"blockReadsOutsideWorkingDirectories":  true,
			"blockWritesOutsideWorkingDirectories": true,
		},
		"autoMemoryEnabled":          false,
		"includeCoAuthoredBy":        false,
		"cleanupPeriodDays":          1,
		"spinnerTipsEnabled":         false,
		"enableAllProjectMcpServers": false,
	}
	b, _ := json.Marshal(s)
	return string(b)
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func coderArgs(c *Config, t Track, l Language, lim StageLimits) []string {
	args := []string{
		"-p",
		"--model", t.Model,
		"--output-format", "stream-json", "--verbose",
		"--input-format", "stream-json",
		"--setting-sources", "",
		"--strict-mcp-config",
		"--no-session-persistence",
		"--max-turns", fmt.Sprint(lim.MaxTurns),
		"--max-budget-usd", fmt.Sprintf("%.2f", lim.BudgetUSD),
		// Isolation comes from the OS sandbox and the file-tool blocks,
		// which hold in every mode; prompts would only deny work at random.
		"--permission-mode", "bypassPermissions",
		"--permission-prompts", "none",
		"--tools", c.CoderTools,
		"--settings", sandboxSettings(c, l, t),
		"--include-partial-messages",
	}
	if lim.Effort != "" {
		args = append(args, "--effort", lim.Effort)
	}
	for _, m := range l.Material {
		args = append(args, "--add-dir", m)
	}
	if l.System != "" {
		// The per-session sections move to the first user message, so the
		// system prompt and the material after it form a prefix that every
		// session of the language shares in the prompt cache.
		args = append(args, "--exclude-dynamic-system-prompt-sections",
			"--append-system-prompt-file", l.System)
	}
	return args
}

// runCoder runs stage k of a track: one fresh session from the state the
// previous stage left, then the stage's commit bookkeeping.
func runCoder(ctx context.Context, c *Config, t Track, p *Problem, k int, lim StageLimits, attempt int) (*CoderRecord, error) {
	l, err := c.lang(t.Lang)
	if err != nil {
		return nil, err
	}
	if l.Pending != "" {
		return nil, fmt.Errorf("%s: %s", t.Lang, l.Pending)
	}
	ws := t.ws(c)
	if err := initWorkspace(ws); err != nil {
		return nil, err
	}
	os.MkdirAll(t.dir(c), 0o755)
	os.WriteFile(filepath.Join(t.dir(c), "workspace.txt"), []byte(ws+"\n"), 0o644)
	base := stageTag(k - 1)
	if !tagExists(ws, base) {
		return nil, fmt.Errorf("%s: stage %d has no base tag %s", t, k, base)
	}
	// A stage starts from its base: work of an interrupted attempt is dropped.
	if _, err := git(ws, "reset", "-q", "--hard", base); err != nil {
		return nil, err
	}
	if _, err := git(ws, "clean", "-qfdx"); err != nil {
		return nil, err
	}
	prompt, err := coderPrompt(c, t, p, k, lim)
	if err != nil {
		return nil, err
	}
	sd := t.stageDir(c, k)
	if err := os.MkdirAll(sd, 0o755); err != nil {
		return nil, err
	}
	os.WriteFile(filepath.Join(sd, "prompt.md"), []byte(prompt), 0o644)
	logf, err := os.Create(filepath.Join(sd, fmt.Sprintf("coder-%d.jsonl", attempt)))
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	env, err := claudeEnv(c, trackEnv(c, t, l), l.Path)
	if err != nil {
		return nil, err
	}
	rec := &CoderRecord{Track: t.String(), Stage: k, Attempt: attempt, Limits: lim, Started: time.Now()}
	r := &Run{
		Args:      coderArgs(c, t, l, lim),
		Dir:       ws,
		Env:       env,
		Prompt:    prompt,
		Wall:      time.Duration(lim.WallMin) * time.Minute,
		Price:     c.Prices[t.Model],
		BudgetUSD: lim.BudgetUSD,
		WarnAt:    c.Warn,
		Warning:   warning,
		Log:       logf,
		Stream:    true,
	}
	rec.Outcome = r.run(ctx, c.Claude)
	tidy(fmt.Sprintf("%s S%d coder", t, k), t.work(c)) // the track's workspace and home: one coder per track at a time
	if rec.Outcome.Status == "rate_limited" || rec.Outcome.Status == "interrupted" {
		writeJSON(filepath.Join(sd, fmt.Sprintf("coder-%d.json", attempt)), rec)
		return rec, nil
	}
	if err := closeStage(ws, sd, k, rec); err != nil {
		return rec, err
	}
	writeJSON(filepath.Join(sd, fmt.Sprintf("coder-%d.json", attempt)), rec)
	return rec, writeJSON(filepath.Join(sd, "coder.json"), rec)
}

// closeStage saves uncommitted work as a patch for the record, discards it,
// and tags HEAD as the end of the stage.
func closeStage(ws, sd string, k int, rec *CoderRecord) error {
	status, err := gitTrim(ws, "status", "--porcelain")
	if err != nil {
		return err
	}
	if status != "" {
		rec.Uncommitted = len(strings.Split(status, "\n"))
		git(ws, "add", "-A")
		if patch, err := git(ws, "diff", "--cached", "--binary"); err == nil {
			os.WriteFile(filepath.Join(sd, "uncommitted.patch"), []byte(patch), 0o644)
		}
		git(ws, "reset", "-q", "--hard")
		// Ignored files (installed dependencies) stay for measurement;
		// the next stage starts from a clean checkout anyway.
		git(ws, "clean", "-qfd")
	}
	commits, err := commitsSince(ws, stageTag(k-1))
	if err != nil {
		return err
	}
	rec.Commits = len(commits)
	rec.Head, _ = gitTrim(ws, "rev-parse", "HEAD")
	_, err = git(ws, "tag", "-f", stageTag(k))
	return err
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// writeOnce writes a file through a temporary name and a rename, so a
// concurrent reader sees the old or the new content, not a partial one,
// and skips the write when the content is already there.
func writeOnce(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && string(old) == string(b) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
