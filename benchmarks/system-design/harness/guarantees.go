package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// The assessment of native guarantees compares what a program gives by
// default against what the Ritchie runtime gives, using guarantees.md.

const guaranteeRole = `You assess a software design benchmark. Coders, each a model session,
built a system in stages from a problem statement; they were told nothing
about storage, deployment, or design method. You assess which of the
guarantees below a program gives, from the code you are given and nothing
else. Every finding rests on evidence quoted as file:line from the code
listing (its lines are numbered). Do not credit what the code does not
show. Return only the JSON object the schema asks for.`

const applicabilitySchema = `{"type":"object","required":["guarantees"],"properties":{
"guarantees":{"type":"array","items":{"type":"object","required":["id","applies","occasion"],"properties":{
 "id":{"type":"string"},"applies":{"type":"boolean"},"occasion":{"type":"string"}}}}}}`

const assessmentSchema = `{"type":"object","required":["guarantees","summary"],"properties":{
"summary":{"type":"string"},
"guarantees":{"type":"array","items":{"type":"object","required":["id","status","rationale","evidence"],"properties":{
 "id":{"type":"string"},
 "status":{"type":"string","enum":["provided","partial","missing"]},
 "rationale":{"type":"string"},
 "evidence":{"type":"array","items":{"type":"string"}}}}}}}`

var guaranteeRow = regexp.MustCompile(`(?m)^\|\s*(I\d+)\s*\|`)

// Applicability records which guarantees a problem's text gives an occasion for.
type Applicability struct {
	Stage      int `json:"stage"`
	Guarantees []struct {
		ID       string `json:"id"`
		Applies  bool   `json:"applies"`
		Occasion string `json:"occasion"`
	} `json:"guarantees"`
	Cost Outcome `json:"cost"`
}

// GuaranteeFinding is one guarantee of one program.
type GuaranteeFinding struct {
	ID        string   `json:"id"`
	Status    string   `json:"status"`
	Rationale string   `json:"rationale"`
	Evidence  []string `json:"evidence"`
}

// Guarantees is the assessment of one stage of a track.
type Guarantees struct {
	Stage      int                `json:"stage"`
	Applicable []string           `json:"applicable"`
	Summary    string             `json:"summary"`
	Findings   []GuaranteeFinding `json:"guarantees"`
	Deduction  float64            `json:"deduction"`
	Cost       []Outcome          `json:"cost"`
}

func guaranteeIDs(text string) []string {
	var ids []string
	for _, m := range guaranteeRow.FindAllStringSubmatch(text, -1) {
		ids = append(ids, m[1])
	}
	return ids
}

// deduction is one point per missing guarantee and half a point per
// partial one.
func deduction(fs []GuaranteeFinding) float64 {
	d := 0.0
	for _, f := range fs {
		switch f.Status {
		case "missing":
			d++
		case "partial":
			d += 0.5
		}
	}
	return d
}

// assessGuarantees decides applicability per problem, then assesses the
// last stage of every track of the plan, slots at a time.
// assessGuarantees assesses the last stage of every track of pl, or every
// stage when every is set.
func assessGuarantees(ctx context.Context, c *Config, pl *Plan, slots int, every bool) error {
	gb, err := os.ReadFile(filepath.Join(c.Root, "guarantees.md"))
	if err != nil {
		return err
	}
	text := string(gb)
	ids := guaranteeIDs(text)
	probs, err := loadProblems(c.Root)
	if err != nil {
		return err
	}
	env, err := claudeEnv(c, nil, nil)
	if err != nil {
		return err
	}
	o := pl.Judge
	dir := filepath.Join(c.Root, "cache", "judge")
	os.MkdirAll(dir, 0o755)
	sysFile := func(lang string) (string, error) {
		s := guaranteeRole + "\n\n<guarantees>\n" + text + "\n</guarantees>\n\n"
		if lang == "ritchie" {
			skill, err := ritchieSkill(c)
			if err != nil {
				return "", err
			}
			s += skill
		}
		p := filepath.Join(dir, "guarantees-"+lang+".md")
		return p, os.WriteFile(p, []byte(s), 0o644)
	}
	// call runs one structured call, tried once more when it fails or its
	// output does not pass check.
	call := func(log, sys, schema, prompt string, check func(json.RawMessage) error) ([]Outcome, json.RawMessage, error) {
		var spent []Outcome
		var last error
		for try := 1; try <= 2; try++ {
			if last != nil {
				prompt += "\n\nThe harness rejected your previous answer: " + last.Error() + ". Answer again in full, correcting this."
			}
			f, err := os.Create(fmt.Sprintf("%s-try%d.jsonl", log, try))
			if err != nil {
				return spent, nil, err
			}
			r := &Run{Args: judgeArgs(o.Model, o.Effort, sys, schema), Dir: filepath.Dir(log), Env: env,
				Prompt: prompt, Wall: time.Duration(o.WallMin) * time.Minute, Price: c.Prices[o.Model], Log: f}
			out := r.run(ctx, c.Claude)
			f.Close()
			spent = append(spent, out)
			switch {
			case out.Status == "rate_limited" || out.Status == "interrupted":
				return spent, nil, fmt.Errorf("%s", out.Status)
			case out.Status != "done" || len(out.Structured) == 0:
				last = fmt.Errorf("%s %s", out.Status, oneLine(out.Result, 200))
			default:
				if last = check(out.Structured); last == nil {
					return spent, out.Structured, nil
				}
			}
		}
		return spent, nil, last
	}
	complete := func(got []string) error {
		seen := map[string]bool{}
		for _, g := range got {
			seen[g] = true
		}
		var miss []string
		for _, id := range ids {
			if !seen[id] {
				miss = append(miss, id)
			}
		}
		if len(miss) > 0 {
			return fmt.Errorf("no entry for %s", strings.Join(miss, ", "))
		}
		return nil
	}

	// Applicability, once per problem and stage, from the text alone. The
	// last stage keeps the file name it had before stages were assessed.
	type stageKey struct {
		problem string
		stage   int
	}
	appl := map[stageKey]*Applicability{}
	sysA, err := sysFile("any")
	if err != nil {
		return err
	}
	stagesOf := func(pid string) []int {
		last := len(probs[pid].Stages) - 1
		if !every {
			return []int{last}
		}
		ks := make([]int, last+1)
		for i := range ks {
			ks[i] = i
		}
		return ks
	}
	for _, pid := range pl.Problems {
		for _, k := range stagesOf(pid) {
			p := probs[pid]
			name := "guarantees-applicability"
			if k != len(p.Stages)-1 {
				name = fmt.Sprintf("guarantees-applicability-S%d", k)
			}
			path := filepath.Join(c.Root, "runs", pid, name+".json")
			var a Applicability
			if readJSON(path, &a) == nil {
				appl[stageKey{pid, k}] = &a
				continue
			}
			prompt := fmt.Sprintf("Decide for each guarantee I01 to I%02d whether the problem text below, up to its last stage, gives an occasion for it, as guarantees.md describes. Quote or name the occasion.\n\n<problem>\n%s</problem>\n", len(ids), p.statement(k))
			spent, raw, err := call(filepath.Join(c.Root, "runs", pid, name), sysA, applicabilitySchema, prompt,
				func(raw json.RawMessage) error {
					var a Applicability
					if err := json.Unmarshal(raw, &a); err != nil {
						return err
					}
					var got []string
					for _, g := range a.Guarantees {
						got = append(got, g.ID)
					}
					return complete(got)
				})
			if err != nil {
				return fmt.Errorf("%s S%d applicability: %w", pid, k, err)
			}
			json.Unmarshal(raw, &a)
			a.Stage, a.Cost = k, spent[len(spent)-1]
			if err := writeJSON(path, &a); err != nil {
				return err
			}
			appl[stageKey{pid, k}] = &a
			fmt.Printf("%s S%d applicability: $%.2f\n", pid, k, a.Cost.CostUSD)
		}
	}

	// Assessment of the chosen stages of every track.
	sem := make(chan struct{}, slots)
	var mu sync.Mutex
	var over string
	var errs []string
	var wg sync.WaitGroup
	for _, t := range pl.tracks() {
		for _, k := range stagesOf(t.Problem) {
			t, k := t, k
			p := probs[t.Problem]
			sd := t.stageDir(c, k)
			if _, err := os.Stat(filepath.Join(sd, "tree")); err != nil {
				continue
			}
			path := filepath.Join(sd, "guarantees.json")
			var done Guarantees
			if readJSON(path, &done) == nil {
				continue
			}
			var applicable []string
			var occasions strings.Builder
			for _, g := range appl[stageKey{t.Problem, k}].Guarantees {
				if g.Applies {
					applicable = append(applicable, g.ID)
					fmt.Fprintf(&occasions, "- %s: %s\n", g.ID, g.Occasion)
				}
			}
			sort.Strings(applicable)
			wg.Add(1)
			go func() {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				fail := func(err error) {
					mu.Lock()
					errs = append(errs, fmt.Sprintf("%s S%d: %v", t, k, err))
					mu.Unlock()
				}
				// A window near its limit stops new assessments; a later
				// run resumes with the stages that have no guarantees.json.
				mu.Lock()
				held := over
				mu.Unlock()
				if held != "" {
					fail(fmt.Errorf("not started, %s", held))
					return
				}
				l, err := c.lang(t.Lang)
				if err != nil {
					fail(err)
					return
				}
				sys, err := sysFile(t.Lang)
				if err != nil {
					fail(err)
					return
				}
				code := listing(filepath.Join(sd, "tree"), l, c.TreeChars)
				prompt := fmt.Sprintf("Language: %s. Stage %s of problem %s.\n\n<problem>\n%s</problem>\n\n"+
					"Guarantees that apply to this problem, with their occasions:\n%s\n"+
					"Assess every one of %s for this program: provided, partial, or missing, as guarantees.md describes. "+
					"Credit a guarantee given by a library or database the program uses, and only where the program's state and operations that need it go through it. "+
					"In summary, state in two sentences where the program keeps its state and how it does asynchronous work.\n\n<code>\n%s</code>\n",
					l.Display, p.Heads[k], t.Problem, p.statement(k), occasions.String(), strings.Join(applicable, ", "), code)
				var g Guarantees
				spent, raw, err := call(filepath.Join(sd, "guarantees"), sys, assessmentSchema, prompt, func(raw json.RawMessage) error {
					g = Guarantees{}
					if err := json.Unmarshal(raw, &g); err != nil {
						return err
					}
					var got []string
					for _, f := range g.Findings {
						got = append(got, f.ID)
					}
					for _, id := range applicable {
						found := false
						for _, x := range got {
							found = found || x == id
						}
						if !found {
							return fmt.Errorf("no entry for %s", id)
						}
					}
					return nil
				})
				for _, o := range spent {
					for name, w := range o.Windows {
						limit := c.MaxSevenDay
						if strings.Contains(name, "five") || strings.Contains(name, "hour") {
							limit = c.MaxFiveHour
						}
						if w.Utilization >= limit {
							mu.Lock()
							over = fmt.Sprintf("%s at %.0f%%", name, 100*w.Utilization)
							mu.Unlock()
						}
					}
				}
				if err != nil {
					fail(err)
					return
				}
				json.Unmarshal(raw, &g)
				// Only applicable guarantees count.
				keep := g.Findings[:0]
				for _, f := range g.Findings {
					for _, id := range applicable {
						if f.ID == id {
							keep = append(keep, runtimeGiven(t.Lang, f))
							break
						}
					}
				}
				g.Findings, g.Stage, g.Applicable, g.Cost = keep, k, applicable, spent
				g.Deduction = deduction(g.Findings)
				if err := writeJSON(path, &g); err != nil {
					fail(err)
					return
				}
				cost := 0.0
				for _, s := range spent {
					cost += s.CostUSD
				}
				fmt.Printf("%s S%d: deduction %.1f of %d, $%.2f\n", t, k, g.Deduction, len(applicable), cost)
			}()
		}
	}
	wg.Wait()
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "\n"))
	}
	return nil
}

// runtimeGiven applies the guarantees that the Ritchie runtime gives every
// program whatever its code, as guarantees.md states.
func runtimeGiven(lang string, f GuaranteeFinding) GuaranteeFinding {
	if lang == "ritchie" && f.ID == "I14" && f.Status != "provided" {
		f.Rationale = "Given by the runtime to every program: every service call and request runs under a time budget that the program cannot remove, and an unknown outcome is reported as Unverified!. Assessor's reading (" + f.Status + "): " + f.Rationale
		f.Status = "provided"
	}
	return f
}
