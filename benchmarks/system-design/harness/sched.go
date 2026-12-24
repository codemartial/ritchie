package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Plan is a run of the benchmark: which tracks, under which limits.
type Plan struct {
	Name      string   `json:"name"`
	Problems  []string `json:"problems"`
	Languages []string `json:"languages"`
	Replicas  []int    `json:"replicas"`
	Model     string   `json:"model"`
	Coder     struct {
		BudgetUSD map[string]float64 `json:"budgetUSD"`
		MaxTurns  int                `json:"maxTurns"`
		WallMin   int                `json:"wallMinutes"`
		Effort    string             `json:"effort"`
	} `json:"coder"`
	Judge      JudgeOpts `json:"judge"`
	CoderSlots int       `json:"coderSlots"`
	JudgeSlots int       `json:"judgeSlots"`
	Attempts   int       `json:"attempts"`
	StopAfter  int       `json:"stopAfterStage"` // -1: all stages
	// Substitute maps a language to replacements in its configured note,
	// material, and readable paths, such as another skill directory.
	Substitute map[string]map[string]string `json:"substitute"`
	// System maps a language to a file appended to its coders' system
	// prompt.
	System map[string]string `json:"system"`
}

func (pl *Plan) tracks() []Track {
	var out []Track
	for _, p := range pl.Problems {
		for _, l := range pl.Languages {
			for _, r := range pl.Replicas {
				out = append(out, Track{p, l, pl.Model, r})
			}
		}
	}
	return out
}

func (pl *Plan) limits(lang string) StageLimits {
	return StageLimits{BudgetUSD: pl.Coder.BudgetUSD[lang], MaxTurns: pl.Coder.MaxTurns,
		WallMin: pl.Coder.WallMin, Effort: pl.Coder.Effort}
}

// gate holds back new sessions while the plan's usage windows are near
// their limit.
type gate struct {
	mu    sync.Mutex
	until time.Time
	why   string
}

func (g *gate) wait(ctx context.Context) error {
	for {
		g.mu.Lock()
		d := time.Until(g.until)
		why := g.why
		g.mu.Unlock()
		if d <= 0 {
			return waitOnline(ctx)
		}
		log.Printf("paused %s until %s (%s)", d.Round(time.Second), time.Now().Add(d).Format(time.DateTime), why)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(d, 10*time.Minute)):
		}
	}
}

// reachable reports whether the API's host resolves and accepts a
// connection.
func reachable() bool {
	conn, err := net.DialTimeout("tcp", "api.anthropic.com:443", 10*time.Second)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// waitOnline returns once the API is reachable, so that a network outage
// holds the queue instead of failing the sessions it starts.
func waitOnline(ctx context.Context) error {
	for logged := false; !reachable(); logged = true {
		if !logged {
			log.Printf("paused: api.anthropic.com unreachable; checking every 30s")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Second):
		}
	}
	return nil
}

func (g *gate) hold(until time.Time, why string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if until.After(g.until) {
		g.until, g.why = until, why
	}
}

// observe pauses the queue when a session reports a window near its limit
// or a rejected request.
func (g *gate) observe(c *Config, o Outcome) {
	for name, w := range o.Windows {
		limit := c.MaxSevenDay
		if strings.Contains(name, "five") || strings.Contains(name, "hour") {
			limit = c.MaxFiveHour
		}
		if w.Utilization >= limit && w.ResetsAt > 0 {
			g.hold(time.Unix(w.ResetsAt, 0).Add(time.Minute), fmt.Sprintf("%s at %.0f%%", name, 100*w.Utilization))
		}
	}
	if o.Status == "rate_limited" {
		until := time.Now().Add(30 * time.Minute)
		if o.ResetsAt > 0 {
			until = time.Unix(o.ResetsAt, 0).Add(time.Minute)
		}
		g.hold(until, "usage limit reached")
	}
}

type runner struct {
	c        *Config
	pl       *Plan
	problems map[string]*Problem
	coders   *slots
	judges   *slots
	gate     gate
	wg       sync.WaitGroup
}

func runPlan(ctx context.Context, c *Config, pl *Plan) error {
	probs, err := loadProblems(c.Root)
	if err != nil {
		return err
	}
	for _, l := range pl.Languages {
		lang, err := c.lang(l)
		if err != nil {
			return err
		}
		if lang.Pending != "" {
			return fmt.Errorf("%s: %s", l, lang.Pending)
		}
		if pl.Coder.BudgetUSD[l] <= 0 {
			return fmt.Errorf("plan has no budget for %s", l)
		}
	}
	if pl.Attempts == 0 {
		pl.Attempts = 3
	}
	r := &runner{c: c, pl: pl, problems: probs,
		coders: newSlots(max(pl.CoderSlots, 1)),
		judges: newSlots(max(pl.JudgeSlots, 1))}
	mctx, stopMonitor := context.WithCancel(ctx)
	defer stopMonitor()
	go monitor(mctx, c, pl, &r.gate)
	var tw sync.WaitGroup
	for _, t := range pl.tracks() {
		if probs[t.Problem] == nil {
			return fmt.Errorf("unknown problem %s", t.Problem)
		}
		tw.Add(1)
		go func() {
			defer tw.Done()
			if err := r.track(ctx, t); err != nil {
				log.Printf("%s: stopped: %v", t, err)
			}
		}()
	}
	tw.Wait()
	r.wg.Wait()
	return nil
}

// track runs the stages of one track in order, resuming after the last
// finished stage, and queues each finished stage for measurement and
// judging.
func (r *runner) track(ctx context.Context, t Track) error {
	p := r.problems[t.Problem]
	last := len(p.Stages) - 1
	if r.pl.StopAfter >= 0 && r.pl.StopAfter < last {
		last = r.pl.StopAfter
	}
	for k := 0; k <= last; k++ {
		sd := t.stageDir(r.c, k)
		if _, err := os.Stat(filepath.Join(sd, "coder.json")); err == nil && tagExists(t.ws(r.c), stageTag(k)) {
			r.afterStage(ctx, t, p, k)
			continue
		}
		// Attempts of an earlier, interrupted run keep their transcripts.
		prior, _ := filepath.Glob(filepath.Join(sd, "coder-*.jsonl"))
		done, fails := false, 0
		for attempt := 1; !done; attempt++ {
			n := len(prior) + attempt
			if err := r.gate.wait(ctx); err != nil {
				return err
			}
			if err := r.coders.acquire(ctx, r.priority(t, k)); err != nil {
				return err
			}
			log.Printf("%s S%d: coder starts (attempt %d)", t, k, n)
			rec, err := runCoder(ctx, r.c, t, p, k, r.pl.limits(t.Lang), n)
			r.coders.release()
			if err != nil {
				return fmt.Errorf("S%d: %w", k, err)
			}
			o := rec.Outcome
			r.gate.observe(r.c, o)
			log.Printf("%s S%d: coder %s, $%.2f, %d steps, %d commits, %.0f min", t, k, o.Status, o.CostUSD, o.Steps, rec.Commits, o.WallSeconds/60)
			switch o.Status {
			case "rate_limited":
				continue // the next attempt waits at the gate and starts from the base again
			case "interrupted":
				return ctx.Err()
			case "error":
				if !reachable() {
					continue // the network failed, not the coder: this attempt does not count
				}
				if fails++; fails >= r.pl.Attempts {
					return fmt.Errorf("S%d: coder failed %d times: %s", k, fails, o.ExitError+o.Result)
				}
				continue
			}
			done = true
		}
		r.afterStage(ctx, t, p, k)
	}
	return nil
}

// judgeRuns is the number of judge runs for stage k of track t.
func judgeRuns(o JudgeOpts, t Track, k int) int {
	runs := max(o.Runs, 1)
	h := sha256.Sum256([]byte(fmt.Sprintf("%s/S%d", t, k)))
	if float64(binary.BigEndian.Uint32(h[:4]))/(1<<32) < o.Extra {
		runs++
	}
	return runs
}

// afterStage measures stage k (now, before the next stage changes the
// workspace) and queues its judge runs, which run in order.
func (r *runner) afterStage(ctx context.Context, t Track, p *Problem, k int) {
	sd := t.stageDir(r.c, k)
	if _, err := os.Stat(filepath.Join(sd, "metrics.json")); err != nil {
		m, err := measure(ctx, r.c, t, k)
		if err != nil {
			log.Printf("%s S%d: measure: %v", t, k, err)
			return
		}
		log.Printf("%s S%d: built %v, tests %s, %d lines (+%d -%d), flags %v", t, k, m.Built, m.Test.Status, m.Lines.Total, m.Diff.Added, m.Diff.Deleted, m.Flags)
	}
	var pending []int
	for n := 1; n <= judgeRuns(r.pl.Judge, t, k); n++ {
		if _, err := os.Stat(filepath.Join(sd, fmt.Sprintf("judge-%d.json", n))); err != nil {
			pending = append(pending, n)
		}
	}
	if len(pending) == 0 {
		return
	}
	// The runs of a stage go one after another, so that a later run reads
	// the stage's code from the prompt cache that the earlier run wrote.
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		for _, n := range pending {
			if !r.judgeRun(ctx, t, p, k, n) {
				return
			}
		}
	}()
}

// judgeRun runs judge run n of stage k, with one retry, and records a run
// that fails twice. It returns false when the run was stopped.
func (r *runner) judgeRun(ctx context.Context, t Track, p *Problem, k, n int) bool {
	sd := t.stageDir(r.c, k)
	for try := 1; try <= 2; try++ {
		if r.gate.wait(ctx) != nil {
			return false
		}
		if r.judges.acquire(ctx, r.priority(t, k)) != nil {
			return false
		}
		j, err := judge(ctx, r.c, t, p, k, n, r.pl.Judge)
		r.judges.release()
		if j != nil {
			for _, o := range j.Cost {
				r.gate.observe(r.c, o)
			}
		}
		if err == nil {
			os.Remove(filepath.Join(sd, fmt.Sprintf("judge-%d.failed", n)))
			log.Printf("%s S%d: judge %d total %.1f %v", t, k, n, j.Total, j.Scores)
			return true
		}
		log.Printf("%s S%d: judge %d try %d: %v", t, k, n, try, err)
		if ctx.Err() != nil {
			return false // stopped, not failed: a resumed run judges it again
		}
		if !reachable() {
			try-- // the network failed, not the judge: this try does not count
		}
	}
	os.WriteFile(filepath.Join(sd, fmt.Sprintf("judge-%d.failed", n)), []byte(time.Now().String()), 0o644)
	return true
}

// priority orders the queue for slots: earlier problems of the plan first,
// so that each problem finishes as early as it can, then earlier stages.
func (r *runner) priority(t Track, k int) int {
	for i, p := range r.pl.Problems {
		if p == t.Problem {
			return i*100 + k
		}
	}
	return len(r.pl.Problems)*100 + k
}

// slots is a counting semaphore that hands a freed slot to the waiter with
// the lowest priority value.
type slots struct {
	mu   sync.Mutex
	free int
	wait []*waiter
}

type waiter struct {
	prio int
	ch   chan struct{}
}

func newSlots(n int) *slots { return &slots{free: n} }

func (s *slots) acquire(ctx context.Context, prio int) error {
	s.mu.Lock()
	if s.free > 0 && len(s.wait) == 0 {
		s.free--
		s.mu.Unlock()
		return nil
	}
	w := &waiter{prio, make(chan struct{})}
	s.wait = append(s.wait, w)
	s.mu.Unlock()
	select {
	case <-w.ch:
		return nil
	case <-ctx.Done():
		s.mu.Lock()
		for i, x := range s.wait {
			if x == w {
				s.wait = append(s.wait[:i], s.wait[i+1:]...)
				s.mu.Unlock()
				return ctx.Err()
			}
		}
		s.mu.Unlock()
		s.release() // granted while stopping: pass it on
		return ctx.Err()
	}
}

func (s *slots) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.wait) == 0 {
		s.free++
		return
	}
	best := 0
	for i, w := range s.wait {
		if w.prio < s.wait[best].prio {
			best = i
		}
	}
	w := s.wait[best]
	s.wait = append(s.wait[:best], s.wait[best+1:]...)
	close(w.ch)
}
