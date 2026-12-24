package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Usage is the usage record of one model message or of a whole session.
type Usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreation            struct {
		Ephemeral5m int `json:"ephemeral_5m_input_tokens"`
		Ephemeral1h int `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func (u *Usage) max(v Usage) {
	u.InputTokens = max(u.InputTokens, v.InputTokens)
	u.OutputTokens = max(u.OutputTokens, v.OutputTokens)
	u.CacheCreationInputTokens = max(u.CacheCreationInputTokens, v.CacheCreationInputTokens)
	u.CacheReadInputTokens = max(u.CacheReadInputTokens, v.CacheReadInputTokens)
	u.CacheCreation.Ephemeral5m = max(u.CacheCreation.Ephemeral5m, v.CacheCreation.Ephemeral5m)
	u.CacheCreation.Ephemeral1h = max(u.CacheCreation.Ephemeral1h, v.CacheCreation.Ephemeral1h)
}

// Window is one usage window of the plan as a rate_limit_event reports it.
type Window struct {
	Utilization float64 `json:"utilization"`
	ResetsAt    int64   `json:"resetsAt"`
	Status      string  `json:"status"`
}

type rateLimitInfo struct {
	Status         string            `json:"status"`
	ResetsAt       int64             `json:"resetsAt"`
	RateLimitType  string            `json:"rateLimitType"`
	Utilization    *float64          `json:"utilization"`
	UnifiedWindows map[string]Window `json:"unifiedWindows"`
}

// event is the part of a stream-json line the harness reads.
type event struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Message *struct {
		ID      string            `json:"id"`
		Usage   *Usage            `json:"usage"`
		Content []json.RawMessage `json:"content"`
	} `json:"message"`
	RateLimit *rateLimitInfo `json:"rate_limit_info"`
	Stream    *struct {
		Type    string `json:"type"`
		Message *struct {
			ID    string `json:"id"`
			Usage *Usage `json:"usage"`
		} `json:"message"`
		Usage *Usage `json:"usage"`
	} `json:"event"`

	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	TotalCostUSD     float64         `json:"total_cost_usd"`
	NumTurns         int             `json:"num_turns"`
	DurationMS       int64           `json:"duration_ms"`
	Usage            *Usage          `json:"usage"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	TerminalReason   string          `json:"terminal_reason"`
	SessionID        string          `json:"session_id"`

	SandboxEnabled *bool    `json:"sandbox_enabled"`
	Tools          []string `json:"tools"`
}

// Outcome is what one claude session ended with.
type Outcome struct {
	Status       string            `json:"status"` // done, max_turns, budget, wall_time, rate_limited, error
	Subtype      string            `json:"subtype"`
	Result       string            `json:"result,omitempty"`
	CostUSD      float64           `json:"costUSD"`
	OwnCostUSD   float64           `json:"ownCostUSD"`
	Turns        int               `json:"turns"`
	Steps        int               `json:"steps"`
	ToolCalls    int               `json:"toolCalls"`
	WallSeconds  float64           `json:"wallSeconds"`
	Usage        Usage             `json:"usage"`
	Warned       bool              `json:"warned"`
	Windows      map[string]Window `json:"windows,omitempty"`
	ResetsAt     int64             `json:"resetsAt,omitempty"`
	Structured   json.RawMessage   `json:"structured,omitempty"`
	ExitError    string            `json:"exitError,omitempty"`
	SandboxOn    *bool             `json:"sandboxOn,omitempty"`
	Tools        []string          `json:"tools,omitempty"`
	StderrSample string            `json:"stderrSample,omitempty"`
}

var (
	tokenOnce sync.Once
	token     string
	tokenErr  error
)

// oauthToken reads the plan token from the keychain once. It is passed to
// child processes only and is not written anywhere.
func oauthToken(service string) (string, error) {
	tokenOnce.Do(func() {
		out, err := exec.Command("security", "find-generic-password", "-s", service, "-w").Output()
		if err != nil {
			tokenErr = fmt.Errorf("keychain item %q unreadable (unlock the keychain): %v", service, err)
			return
		}
		token = strings.TrimSpace(string(out))
		if token == "" {
			tokenErr = fmt.Errorf("keychain item %q is empty", service)
		}
	})
	return token, tokenErr
}

// claudeEnv is the environment of a claude process: the harness's own,
// without API keys or the variables of an enclosing Claude Code session,
// plus the plan token and extra entries.
func claudeEnv(c *Config, extra map[string]string, path []string) ([]string, error) {
	tok, err := oauthToken(c.TokenService)
	if err != nil {
		return nil, err
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch {
		case k == "ANTHROPIC_API_KEY", k == "ANTHROPIC_BASE_URL", k == "ANTHROPIC_AUTH_TOKEN",
			k == "CLAUDECODE", strings.HasPrefix(k, "CLAUDE_CODE_"), k == "PATH":
			continue
		}
		if _, over := extra[k]; over {
			continue
		}
		env = append(env, kv)
	}
	p := append(append([]string{}, path...), os.Getenv("PATH"))
	env = append(env, "PATH="+strings.Join(p, ":"), "CLAUDE_CODE_OAUTH_TOKEN="+tok)
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return append(env, gitEnv()...), nil
}

// Run describes one claude -p process.
type Run struct {
	Args      []string
	Dir       string
	Env       []string
	Prompt    string        // first user message
	Wall      time.Duration // wall-time limit
	Price     Price
	BudgetUSD float64 // for the warning; 0 for none
	WarnAt    float64
	Warning   string
	Log       io.Writer // stream-json transcript
	Stream    bool      // stream-json input (coder); otherwise prompt on stdin as text
}

func userMessage(text string) []byte {
	b, _ := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": text},
	})
	return append(b, '\n')
}

// run starts claude and follows its stream until the session ends.
func (r *Run) run(ctx context.Context, bin string) Outcome {
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, r.Wall)
	defer cancel()
	cmd := exec.Command(bin, r.Args...)
	cmd.Dir = r.Dir
	cmd.Env = r.Env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdin, _ := cmd.StdinPipe()
	stdout, _ := cmd.StdoutPipe()
	var stderr strings.Builder
	cmd.Stderr = &limited{w: &stderr, n: 4000}
	o := Outcome{Windows: map[string]Window{}}
	if err := cmd.Start(); err != nil {
		o.Status, o.ExitError = "error", err.Error()
		return o
	}
	finished := make(chan struct{})
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		select {
		case <-finished:
			return
		default:
		}
		syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-finished:
		case <-time.After(5 * time.Second):
			syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
	}()
	var inMu sync.Mutex
	inOpen := true
	send := func(b []byte) {
		inMu.Lock()
		defer inMu.Unlock()
		if inOpen {
			stdin.Write(b)
		}
	}
	closeIn := func() {
		inMu.Lock()
		defer inMu.Unlock()
		if inOpen {
			stdin.Close()
			inOpen = false
		}
	}
	if r.Stream {
		send(userMessage(r.Prompt))
	} else {
		io.WriteString(stdin, r.Prompt)
		closeIn()
	}

	perMsg := map[string]*Usage{}
	seenTool := map[string]bool{}
	var order []string
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	current := ""
	usageOf := func(id string) *Usage {
		u, ok := perMsg[id]
		if !ok {
			u = &Usage{}
			perMsg[id] = u
			order = append(order, id)
		}
		return u
	}
	warn := func() {
		if r.BudgetUSD <= 0 || o.Warned {
			return
		}
		spent := 0.0
		for _, id := range order {
			spent += r.Price.cost(*perMsg[id])
		}
		if spent >= r.WarnAt*r.BudgetUSD {
			o.Warned = true
			send(userMessage(r.Warning))
		}
	}
	for sc.Scan() {
		line := sc.Bytes()
		var e event
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		// Partial messages carry each message's final output tokens in
		// message_delta; text deltas are not kept in the transcript.
		if e.Type == "stream_event" {
			if e.Stream == nil {
				continue
			}
			switch e.Stream.Type {
			case "message_start":
				if e.Stream.Message != nil {
					current = e.Stream.Message.ID
					if e.Stream.Message.Usage != nil {
						usageOf(current).max(*e.Stream.Message.Usage)
					}
				}
			case "message_delta":
				if current != "" && e.Stream.Usage != nil {
					usageOf(current).max(*e.Stream.Usage)
					warn()
				}
			default:
				continue
			}
		}
		if r.Log != nil {
			r.Log.Write(line)
			r.Log.Write([]byte{'\n'})
		}
		switch e.Type {
		case "system":
			if e.Subtype == "init" {
				o.SandboxOn, o.Tools = e.SandboxEnabled, e.Tools
			}
		case "assistant":
			if e.Message == nil || e.Message.Usage == nil {
				continue
			}
			usageOf(e.Message.ID).max(*e.Message.Usage)
			for _, c := range e.Message.Content {
				var b struct {
					Type string `json:"type"`
					ID   string `json:"id"`
				}
				if json.Unmarshal(c, &b) == nil && b.Type == "tool_use" && !seenTool[b.ID] {
					seenTool[b.ID] = true
					o.ToolCalls++
				}
			}
			warn()
		case "rate_limit_event":
			if e.RateLimit == nil {
				continue
			}
			for k, w := range e.RateLimit.UnifiedWindows {
				o.Windows[k] = w
			}
			if e.RateLimit.Status == "rejected" {
				o.Status = "rate_limited"
				o.ResetsAt = e.RateLimit.ResetsAt
			}
		case "result":
			o.Subtype, o.Result = e.Subtype, e.Result
			o.CostUSD = e.TotalCostUSD // the session total so far, not the turn's
			o.Turns += e.NumTurns
			if e.Usage != nil {
				o.Usage = *e.Usage
			}
			o.Structured = e.StructuredOutput
			if o.Status != "rate_limited" {
				o.Status = classify(e)
			}
			closeIn()
		}
	}
	closeIn()
	err := cmd.Wait()
	endGroup(cmd.Process.Pid) // whatever the session left running in its group
	timedOut := ctx.Err() != nil
	close(finished)
	if timedOut && (o.Status == "" || o.Status == "done") {
		o.Status = "wall_time"
		if ctx.Err() == context.Canceled {
			o.Status = "interrupted"
		}
	}
	if err != nil && o.Status == "" {
		o.Status, o.ExitError = "error", err.Error()
	}
	if o.Status == "" {
		o.Status = "error"
	}
	o.Steps = len(order)
	for _, id := range order {
		o.OwnCostUSD += r.Price.cost(*perMsg[id])
	}
	o.WallSeconds = time.Since(start).Seconds()
	o.StderrSample = stderr.String()
	return o
}

func classify(e event) string {
	switch {
	case e.Subtype == "error_max_turns":
		return "max_turns"
	case e.Subtype == "error_max_budget_usd":
		return "budget"
	case e.IsError && isUsageLimit(e.Result):
		return "rate_limited"
	case e.IsError:
		return "error"
	}
	return "done"
}

func isUsageLimit(s string) bool {
	s = strings.ToLower(s)
	return strings.Contains(s, "usage limit") || strings.Contains(s, "rate limit") || strings.Contains(s, "limit reached")
}

// limited keeps the first n bytes written to it.
type limited struct {
	w io.Writer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if l.n > 0 {
		k := min(len(p), l.n)
		l.w.Write(p[:k])
		l.n -= k
	}
	return len(p), nil
}
