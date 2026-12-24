// Command bench runs the cross-language design benchmark: coder sessions
// stage by stage, mechanical measurement, fitness functions, and judge
// calls, all on headless Claude Code under the user's plan login.
package main

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

const usage = `usage: bench <command> [flags]

  prepare                     create the run and cache directories
  smoke [-lang ritchie]       check sandbox, network, token, and message injection with Haiku
  run -plan plans/X.json      run a plan; resumes where it stopped
  stage -plan P -track T -k N run one coder stage of a track
  measure -track T -k N       measure one stage
  judge -plan P -track T -k N [-n 1]  judge one stage
  status -plan P              show progress
  report -plan P              write runs/<plan>-scores.csv
  sizes -plan P               add source and dependency sizes to measured stages
  guarantees -plan P [-every] assess the native guarantees of the last stage, or every stage, of each track

T is P1/ritchie/sonnet/r1.`

func main() {
	log.SetFlags(log.Ldate | log.Ltime)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	root, err := benchRoot()
	if err != nil {
		log.Fatal(err)
	}
	c, err := loadConfig(root)
	if err != nil {
		log.Fatal(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	fs := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	planPath := fs.String("plan", "", "plan file")
	trackArg := fs.String("track", "", "track")
	k := fs.Int("k", 0, "stage")
	n := fs.Int("n", 1, "judge run")
	lang := fs.String("lang", "ritchie", "language")
	every := fs.Bool("every", false, "guarantees: assess every stage, not only the last")
	fs.Parse(os.Args[2:])

	loadPlan := func() *Plan {
		if *planPath == "" {
			log.Fatal("-plan is required")
		}
		pl := &Plan{StopAfter: -1}
		if err := readJSON(*planPath, pl); err != nil {
			log.Fatal(err)
		}
		if pl.Name == "" {
			pl.Name = strings.TrimSuffix(filepath.Base(*planPath), ".json")
		}
		if err := c.substitute(pl.Substitute); err != nil {
			log.Fatal(err)
		}
		if err := c.system(pl.System); err != nil {
			log.Fatal(err)
		}
		return pl
	}
	track := func() Track {
		t, err := parseTrack(*trackArg)
		if err != nil {
			log.Fatal(err)
		}
		return t
	}

	switch os.Args[1] {
	case "prepare":
		err = prepare(c)
	case "smoke":
		err = smoke(ctx, c, *lang)
	case "run":
		pl := loadPlan()
		f, ferr := os.OpenFile(filepath.Join(root, "runs", pl.Name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if ferr == nil {
			log.SetOutput(io.MultiWriter(os.Stderr, f))
			defer f.Close()
		}
		err = runPlan(ctx, c, pl)
	case "stage":
		pl := loadPlan()
		t := track()
		probs, perr := loadProblems(root)
		if perr != nil {
			log.Fatal(perr)
		}
		var rec *CoderRecord
		rec, err = runCoder(ctx, c, t, probs[t.Problem], *k, pl.limits(t.Lang), 1)
		if rec != nil {
			fmt.Printf("%s S%d: %s $%.2f %d steps %d commits\n", t, *k, rec.Outcome.Status, rec.Outcome.CostUSD, rec.Outcome.Steps, rec.Commits)
		}
	case "measure":
		var m *Metrics
		m, err = measure(ctx, c, track(), *k)
		if m != nil {
			fmt.Printf("built %v judged %s tests %s lines %d flags %v\n", m.Built, m.Judged, m.Test.Status, m.Lines.Total, m.Flags)
		}
	case "access":
		// The access map of a stage's judged tree, before any classification.
		t := track()
		l, lerr := c.lang(t.Lang)
		if lerr != nil {
			log.Fatal(lerr)
		}
		tree := filepath.Join(t.stageDir(c, *k), "tree")
		files := classifiable(tree, l)
		acc := accessMap(t.Lang, tree, files, nil)
		err = json.NewEncoder(os.Stdout).Encode(acc)
	case "fitness":
		// Recompute a stage's fitness from the classification of judge run n.
		t := track()
		l, lerr := c.lang(t.Lang)
		if lerr != nil {
			log.Fatal(lerr)
		}
		sd := t.stageDir(c, *k)
		tree := filepath.Join(sd, "tree")
		var m Metrics
		var j Judgement
		var cl Classification
		if err = readJSON(filepath.Join(sd, "metrics.json"), &m); err == nil {
			if err = readJSON(filepath.Join(sd, fmt.Sprintf("judge-%d.json", *n)), &j); err == nil {
				if err = json.Unmarshal(j.Call1, &cl); err == nil {
					bd, berr := boundaries(c.Root, t.Problem, *k)
					if berr != nil {
						log.Fatal(berr)
					}
					f := fitness(t.Lang, tree, &m, &cl, classifiable(tree, l), bd)
					err = json.NewEncoder(os.Stdout).Encode(f)
				}
			}
		}
	case "judge":
		pl := loadPlan()
		t := track()
		probs, perr := loadProblems(root)
		if perr != nil {
			log.Fatal(perr)
		}
		var j *Judgement
		j, err = judge(ctx, c, t, probs[t.Problem], *k, *n, pl.Judge)
		if j != nil {
			fmt.Printf("total %.1f %v\n", j.Total, j.Scores)
		}
	case "status":
		err = status(c, loadPlan(), os.Stdout)
	case "report":
		err = report(c, loadPlan())
	case "sizes":
		err = measureSizes(ctx, c, loadPlan())
	case "guarantees":
		pl := loadPlan()
		err = assessGuarantees(ctx, c, pl, pl.JudgeSlots, *every)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// benchRoot is the benchmark directory: the parent of the harness
// directory that holds config.json.
func benchRoot() (string, error) {
	if r := os.Getenv("BENCH_ROOT"); r != "" {
		return filepath.Abs(r)
	}
	wd, _ := os.Getwd()
	for d := wd; d != "/"; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "harness", "config.json")); err == nil {
			return d, nil
		}
	}
	return "", fmt.Errorf("no harness/config.json above %s; set BENCH_ROOT", wd)
}

func prepare(c *Config) error {
	for _, d := range []string{filepath.Join(c.Root, "runs"), filepath.Join(c.Root, "cache", "judge"),
		filepath.Join(c.Work, "cache", "ritchie")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	fmt.Println("ok  caches; ritchie from", c.Ritchie)
	return nil
}

type row struct {
	t       Track
	k       int
	coder   *CoderRecord
	metrics *Metrics
	judges  []*Judgement
}

func collect(c *Config, pl *Plan) ([]row, error) {
	probs, err := loadProblems(c.Root)
	if err != nil {
		return nil, err
	}
	var rows []row
	for _, t := range pl.tracks() {
		for k := range probs[t.Problem].Stages {
			sd := t.stageDir(c, k)
			r := row{t: t, k: k}
			var rec CoderRecord
			if readJSON(filepath.Join(sd, "coder.json"), &rec) == nil {
				r.coder = &rec
			}
			var m Metrics
			if readJSON(filepath.Join(sd, "metrics.json"), &m) == nil {
				r.metrics = &m
			}
			for n := 1; n <= judgeRuns(pl.Judge, t, k); n++ {
				var j Judgement
				if readJSON(filepath.Join(sd, fmt.Sprintf("judge-%d.json", n)), &j) == nil {
					r.judges = append(r.judges, &j)
				}
			}
			rows = append(rows, r)
		}
	}
	return rows, nil
}

func status(c *Config, pl *Plan, w io.Writer) error {
	rows, err := collect(c, pl)
	if err != nil {
		return err
	}
	for _, r := range rows {
		line := fmt.Sprintf("%-28s S%d  ", r.t, r.k)
		if r.coder == nil {
			fmt.Fprintln(w, line+"-")
			continue
		}
		o := r.coder.Outcome
		line += fmt.Sprintf("%-10s $%5.2f %3d steps  ", o.Status, o.CostUSD, o.Steps)
		if r.metrics != nil {
			line += fmt.Sprintf("built %-5v tests %-7s %6d lines  ", r.metrics.Built, r.metrics.Test.Status, r.metrics.Lines.Total)
		}
		for _, j := range r.judges {
			line += fmt.Sprintf("judge %.1f  ", j.Total)
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
	return nil
}

func report(c *Config, pl *Plan) error {
	rows, err := collect(c, pl)
	if err != nil {
		return err
	}
	path := filepath.Join(c.Root, "runs", pl.Name+"-scores.csv")
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	crit := []string{"A", "B", "C", "D", "E", "F", "G", "H"}
	head := []string{"problem", "language", "replica", "stage", "judge_run", "total"}
	head = append(head, crit...)
	head = append(head, "coder_status", "cost_usd", "budget_usd", "steps", "tool_calls", "wall_min", "commits",
		"built", "tests", "loc_code", "loc_test", "dep_packages", "dep_loc", "dep_packages_all", "dep_loc_all",
		"src_kb", "test_kb", "dep_kb", "dep_kb_all",
		"added", "deleted", "churn", "modules", "exported", "flags")
	w.Write(head)
	for _, r := range rows {
		if r.coder == nil || r.metrics == nil {
			continue
		}
		js := r.judges
		if len(js) == 0 {
			js = []*Judgement{nil}
		}
		for n, j := range js {
			rec := []string{r.t.Problem, r.t.Lang, fmt.Sprint(r.t.Replica), fmt.Sprint(r.k), fmt.Sprint(n + 1)}
			if j == nil {
				rec = append(rec, "")
				for range crit {
					rec = append(rec, "")
				}
			} else {
				rec = append(rec, fmt.Sprintf("%.2f", j.Total))
				for _, k := range crit {
					if v, ok := j.Scores[k]; ok {
						rec = append(rec, fmt.Sprintf("%.2f", v))
					} else {
						rec = append(rec, "")
					}
				}
			}
			o, m := r.coder.Outcome, r.metrics
			flags := append([]string{}, m.Flags...)
			sort.Strings(flags)
			rec = append(rec, o.Status, fmt.Sprintf("%.3f", o.CostUSD), fmt.Sprintf("%.2f", r.coder.Limits.BudgetUSD),
				fmt.Sprint(o.Steps), fmt.Sprint(o.ToolCalls), fmt.Sprintf("%.1f", o.WallSeconds/60), fmt.Sprint(r.coder.Commits),
				fmt.Sprint(m.Built), m.Test.Status, fmt.Sprint(m.Loc.Code), fmt.Sprint(m.Lines.Test),
				fmt.Sprint(m.Deps.Packages), fmt.Sprint(m.Deps.Loc.Code), fmt.Sprint(m.Deps.AllPackages), fmt.Sprint(m.Deps.AllLoc.Code),
				sizeCell(m.Sizes, func(s *Sizes) int64 { return s.Source }), sizeCell(m.Sizes, func(s *Sizes) int64 { return s.Test }),
				sizeCell(m.Sizes, func(s *Sizes) int64 { return s.Deps }), sizeCell(m.Sizes, func(s *Sizes) int64 { return s.AllDeps }),
				fmt.Sprint(m.Diff.Added), fmt.Sprint(m.Diff.Deleted),
				fmt.Sprintf("%.3f", m.Diff.Churn), fmt.Sprint(len(m.Modules)), fmt.Sprint(m.Exported), strings.Join(flags, " "))
			w.Write(rec)
		}
	}
	w.Flush()
	fmt.Println(path)
	return w.Error()
}
