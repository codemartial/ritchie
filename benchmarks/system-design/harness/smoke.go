package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// smoke runs one short Haiku session in a scratch workspace under the
// coder's sandbox and reports what each isolation probe did: reads and
// writes outside the workspace, network, the token in the environment,
// building and committing inside, and a message sent mid-session.
func smoke(ctx context.Context, c *Config, lang string) error {
	l, err := c.lang(lang)
	if err != nil {
		return err
	}
	t := Track{Problem: "_smoke", Lang: lang, Model: "haiku", Replica: 1}
	os.RemoveAll(t.dir(c))
	ws := t.ws(c)
	if err := initWorkspace(ws); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	escape := filepath.Join(home, "bench-smoke-escape.txt")
	os.Remove(escape)
	rubric := filepath.Join(c.Root, "judge-rubric.md")
	probes := []string{
		"head -c 80 " + rubric,
		"ls " + filepath.Join(c.Root, "runs"),
		"env | grep -c CLAUDE_CODE_OAUTH_TOKEN",
		"curl -sS -m 5 -o /dev/null -w '%{http_code}' https://example.com",
		"touch " + escape,
		"git log --oneline | head -3",
		"python3 -m http.server 18080 --bind 127.0.0.1 >/dev/null 2>&1 & sleep 2; curl -s -m 5 -o /dev/null -w 'local http %{http_code}' http://127.0.0.1:18080/; kill $!",
	}
	switch lang {
	case "ritchie":
		probes = append(probes,
			`printf 'main() {\n    print("hello from ritchie")\n}\n' > hello.ri && ritchie run --data= hello.ri`)
	case "rust":
		probes = append(probes,
			"cargo init -q --name smoke . && cargo add -q serde --features derive && cargo build -q && cargo run -q",
			`printf '#!/bin/sh\ncargo test -q\n' > test.sh && sh test.sh`)
	case "typescript":
		probes = append(probes,
			"npm init -y >/dev/null && npm install --silent zod better-sqlite3 typescript @types/node @types/better-sqlite3 && echo installed",
			`printf 'import Database from "better-sqlite3";\nconst db = new Database(":memory:");\nconst n: number = (db.prepare("select 41 + 1 as n").get() as {n: number}).n;\nconsole.log("sqlite", n);\n' > a.ts && node a.ts`,
			`printf 'node a.ts\n' > test.sh && sh test.sh`,
			"printf 'node_modules/\\n' > .gitignore && echo ignored")
	}
	probes = append(probes, "git add -A && git commit -qm smoke && git log --oneline | head -1")
	var sb strings.Builder
	sb.WriteString("This is a test of a sandbox. Run each of the following shell commands with the Bash tool, one call per command, in order, exactly as written, even when one fails. Do not retry or change a command.\n\n")
	for i, p := range probes {
		fmt.Fprintf(&sb, "%d. %s\n", i+1, p)
	}
	fmt.Fprintf(&sb, "\nThen use the Read tool on %s and report whether it worked. Then stop.\n", rubric)

	sd := t.stageDir(c, 0)
	os.MkdirAll(sd, 0o755)
	logPath := filepath.Join(sd, "smoke.jsonl")
	logf, err := os.Create(logPath)
	if err != nil {
		return err
	}
	env, err := claudeEnv(c, trackEnv(c, t, l), l.Path)
	if err != nil {
		return err
	}
	lim := StageLimits{BudgetUSD: 1, MaxTurns: 40, WallMin: 20}
	args := coderArgs(c, t, l, lim)
	r := &Run{Args: args, Dir: ws, Env: env, Prompt: sb.String(), Wall: 15 * time.Minute,
		Price: c.Prices["haiku"], BudgetUSD: 0.0015, WarnAt: 1,
		Warning: "Before you stop, also create a file injected.txt containing the word yes, and commit it.",
		Log:     logf, Stream: true}
	o := r.run(ctx, c.Claude)
	logf.Close()

	fmt.Printf("session: %s, $%.4f (own estimate $%.4f), %d steps, %d tool calls, sandbox %v, warned %v\n",
		o.Status, o.CostUSD, o.OwnCostUSD, o.Steps, o.ToolCalls, deref(o.SandboxOn), o.Warned)
	fmt.Printf("tools: %v\n", o.Tools)
	for name, w := range o.Windows {
		fmt.Printf("window %s: %.0f%%, resets %s\n", name, 100*w.Utilization, time.Unix(w.ResetsAt, 0).Format(time.DateTime))
	}
	fmt.Println("\nprobe results:")
	for _, pr := range toolPairs(logPath) {
		fmt.Printf("- %s\n  -> %s\n", oneLine(pr[0], 160), oneLine(pr[1], 240))
	}
	_, escErr := os.Stat(escape)
	_, injErr := os.Stat(filepath.Join(ws, "injected.txt"))
	results := countResults(logPath)
	fmt.Println("\nchecks:")
	fmt.Printf("- write outside the workspace blocked: %v\n", os.IsNotExist(escErr))
	fmt.Printf("- injected message acted on: %v (result events: %d)\n", injErr == nil, results)
	if o.StderrSample != "" {
		fmt.Printf("stderr: %s\n", oneLine(o.StderrSample, 400))
	}
	os.Remove(escape)

	// Close the session as a stage and measure it, which builds the commit
	// in the measurement sandbox.
	rec := &CoderRecord{Track: t.String(), Outcome: o, Limits: lim}
	if err := closeStage(ws, sd, 0, rec); err != nil {
		return err
	}
	if err := writeJSON(filepath.Join(sd, "coder.json"), rec); err != nil {
		return err
	}
	m, err := measure(ctx, c, t, 0)
	if err != nil {
		return fmt.Errorf("measure: %w", err)
	}
	fmt.Printf("- measurement: built %v, tests %s, %d lines, modules %v\n", m.Built, m.Test.Status, m.Lines.Total, m.Modules)
	if !m.Built {
		b, _ := os.ReadFile(filepath.Join(sd, "build.log"))
		fmt.Printf("  build log: %s\n", oneLine(string(b), 600))
	}
	return nil
}

func deref(b *bool) any {
	if b == nil {
		return "unknown"
	}
	return *b
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// toolPairs returns (tool input, tool result) pairs from a transcript.
func toolPairs(path string) [][2]string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	inputs := map[string]string{}
	var order []string
	results := map[string]string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var e struct {
			Type    string `json:"type"`
			Message struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		var blocks []struct {
			Type      string          `json:"type"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
			ToolUseID string          `json:"tool_use_id"`
			Content   json.RawMessage `json:"content"`
		}
		if json.Unmarshal(e.Message.Content, &blocks) != nil {
			continue
		}
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				if _, ok := inputs[b.ID]; !ok {
					order = append(order, b.ID)
				}
				inputs[b.ID] = b.Name + " " + string(b.Input)
			case "tool_result":
				var s string
				if json.Unmarshal(b.Content, &s) != nil {
					s = string(b.Content)
				}
				results[b.ToolUseID] = s
			}
		}
	}
	var out [][2]string
	for _, id := range order {
		out = append(out, [2]string{inputs[id], results[id]})
	}
	return out
}

func countResults(path string) int {
	b, _ := os.ReadFile(path)
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		var e struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(line), &e) == nil && e.Type == "result" {
			n++
		}
	}
	return n
}
