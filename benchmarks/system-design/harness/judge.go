package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const judgeRole = `You are the judge of a software design benchmark. Coders, each a model
session, build a system in stages from a problem statement and its changes;
they are told nothing about design method. You score the commit of one
stage against the rubric below, from the code you are given and nothing
else. Every score rests on evidence quoted as file:line from the code
listing (its lines are numbered). Do not credit what the code does not
show. Return only the JSON object the schema asks for.`

const schema1 = `{"type":"object","required":["contexts","support"],"properties":{
"contexts":{"type":"array","items":{"type":"object","required":["name","files","storage"],"properties":{
 "name":{"type":"string"},
 "files":{"type":"array","items":{"type":"string"}},
 "storage":{"type":"array","items":{"type":"object","required":["kind","name"],"properties":{
  "kind":{"type":"string","enum":["table","entity","state","handle"]},"name":{"type":"string"}}}}}}},
"support":{"type":"array","items":{"type":"object","required":["file","role"],"properties":{
 "file":{"type":"string"},
 "role":{"type":"string","enum":["entry","wiring","infrastructure","shared"]}}}}}}`

const criterion = `{"type":"object","required":["score","rationale","evidence"],"properties":{
"score":{"type":"number","minimum":0},"rationale":{"type":"string"},
"evidence":{"type":"array","items":{"type":"string"}}}}`

// schema2 is the second call's schema; C is required after the start
// stage and absent at it.
func schema2(k int) string {
	req := `"A","B","D","E","F","G"`
	c := ""
	if k > 0 {
		req += `,"C"`
		c = `"C":` + criterion + `,`
	}
	return `{"type":"object","required":[` + req + `],"properties":{
"A":` + criterion + `,` + c + `
"B":{"type":"object","required":["score","summary","findings"],"properties":{
 "score":{"type":"number","minimum":0,"maximum":10},
 "summary":{"type":"string"},
 "findings":{"type":"array","items":{"type":"object","required":["finding","evidence","attribution"],"properties":{
  "finding":{"type":"string"},"evidence":{"type":"array","items":{"type":"string"}},
  "attribution":{"type":"string","enum":["design","language"]}}}}}},
"D":{"type":"object","required":["items","rationale"],"properties":{
 "rationale":{"type":"string"},
 "items":{"type":"array","items":{"type":"object","required":["id","status","points","evidence"],"properties":{
  "id":{"type":"string"},
  "status":{"type":"string","enum":["test","code","platform","absent"]},
  "points":{"type":"integer","minimum":0,"maximum":2},
  "evidence":{"type":"array","items":{"type":"string"}}}}}}},
"E":{"type":"object","required":["score","rationale","evidence","findings"],"properties":{
 "score":{"type":"number","minimum":0,"maximum":10},"rationale":{"type":"string"},
 "evidence":{"type":"array","items":{"type":"string"}},
 "findings":{"type":"array","items":{"type":"object","required":["finding","attribution"],"properties":{
  "finding":{"type":"string"},"attribution":{"type":"string","enum":["design","language"]}}}}}},
"F":` + criterion + `,
"G":{"type":"object","required":["score","rationale","evidence","topology"],"properties":{
 "score":{"type":"number","minimum":0,"maximum":10},"rationale":{"type":"string"},
 "evidence":{"type":"array","items":{"type":"string"}},"topology":{"type":"string"}}}}}`
}

// Judgement is records/S<k>/judge-<run>.json.
type Judgement struct {
	Call1   json.RawMessage    `json:"call1"`
	Call2   json.RawMessage    `json:"call2"`
	Fitness Fitness            `json:"fitness"`
	D       DResult            `json:"d"`
	Scores  map[string]float64 `json:"scores"`
	Total   float64            `json:"total"`
	Cost    []Outcome          `json:"calls"`
}

// ritchieSkill joins SKILL.md and the topic files under skill/ of the
// Ritchie skill as one tagged text, each topic file with its path as the
// skill cites it.
func ritchieSkill(c *Config) (string, error) {
	b, err := os.ReadFile(filepath.Join(c.Skill, "SKILL.md"))
	if err != nil {
		return "", err
	}
	topics, err := filepath.Glob(filepath.Join(c.Skill, "skill", "*.md"))
	if err != nil {
		return "", err
	}
	sort.Strings(topics)
	s := "<ritchie-skill>\n<file path=\"SKILL.md\">\n" + string(b) + "\n</file>\n"
	for _, f := range topics {
		t, err := os.ReadFile(f)
		if err != nil {
			return "", err
		}
		s += "<file path=\"skill/" + filepath.Base(f) + "\">\n" + string(t) + "\n</file>\n"
	}
	return s + "</ritchie-skill>\n", nil
}

// systemPrompt writes the stable part of a judge call to a file under
// judge-cache, so every evaluation of a language and call shares it and the
// model's prompt cache holds it.
func systemPrompt(c *Config, lang string, call int) (string, error) {
	var sb strings.Builder
	sb.WriteString(judgeRole + "\n\n")
	add := func(title, path string) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		fmt.Fprintf(&sb, "<%s>\n%s\n</%s>\n\n", title, b, title)
		return nil
	}
	if err := add("rubric", filepath.Join(c.Root, "judge-rubric.md")); err != nil {
		return "", err
	}
	if call == 1 {
		sb.WriteString(`Your task in this call: map the commit's source files and storage to the
parts of the business given in the prompt, for the access checks of
criterion H. Score nothing.

The parts were decided in advance from the problem text. Return one
context per part, with the part's name exactly as given, including parts
that no file serves (with an empty file list). Give each part the files
whose code serves it, with paths exactly as the harness lists them; a file
that serves several parts belongs to each of them. Every listed file
belongs to at least one part or to support: entry points, wiring, and
infrastructure or shared code that serves no single part.

A part's storage is the state it owns: SQL tables ("table", the name
in its CREATE TABLE), entities ("entity", with the sigil, such as $Seat),
in-memory state types ("state": the outermost struct or class that holds
mutable state behind a lock or in a long-lived service, not the record
or value types stored inside it, such as an order or a ticket, nor the
types of messages sent to or received from other parts), and store or connection objects ("handle", such
as a repository or a database connection). A service or facade whose
methods other code calls is not storage, and neither are event streams,
queues, or messages: integration through them is coupling the design may
choose. Use the specific names in the code, not generic words such as
"db" or "store". Every table the code creates and every entity it
declares has an owner. Give each item to the one part whose records it
holds, as the Covers column describes the parts; list it under two parts
only when it holds records of both. A part for an outside organisation
covers only the exchange with it; the company's own records about that
organisation belong to the company's part. Classify what the code does, not what its layout suggests.` + "\n\n")
	} else {
		sb.WriteString(`Your task in this call: score criteria A, B, C, D, E, F, and G. For D,
give every checklist item of the stage, including carry-forward items,
a status and 0, 1, or 2 points; the harness computes D from them. The
schema has no C at the start stage. Maximum scores: A 20, B 10, C 15, E 10,
F 10, G 10. In G, state the topology you infer from the code.

The access map in the prompt is evidence for B and E. It records what
the code actually reaches: per context, its files, the storage it owns,
and storage of other contexts its files read or write; the dependencies
between contexts with the names that make them; and the files that write
or use each storage item. Judge modularity and the protection of state by
this access, not by layout or by the rules of a module system: a rule
matters through the access it prevents. Use the skills below for B.

The boundaries section lists, for the stage, the parts of the business
that must be separate and those that should stay together, decided in
advance from the problem text. Access across a must-be-separate boundary
is scored by H's fitness functions; do not score it again under B. Under
B, judge the balance of coupling within and around those parts, and the
granularity against the should-stay-together list: splitting parts that
should stay together into contexts that then coordinate is excessive
decomposition.` + "\n\n")
		for _, s := range c.ModularityFor[lang] {
			if err := add("skill "+s, filepath.Join(c.Modularity, s, "SKILL.md")); err != nil {
				return "", err
			}
		}
		if err := add("rite-summary", filepath.Join(c.Root, "judge", "rite-summary.md")); err != nil {
			return "", err
		}
	}
	if lang == "ritchie" {
		text, err := ritchieSkill(c)
		if err != nil {
			return "", err
		}
		sb.WriteString(text + "\n")
	}
	dir := filepath.Join(c.Root, "cache", "judge")
	os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, fmt.Sprintf("%s-call%d.md", lang, call))
	return p, writeOnce(p, []byte(sb.String()))
}

// listing packs the tree into numbered text, up to limit characters.
func listing(tree string, l Language, limit int) string {
	var files []string
	filepath.WalkDir(tree, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		for _, x := range l.Exclude {
			if ok, _ := filepath.Match(x, d.Name()); ok {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if !d.IsDir() {
			rel, _ := filepath.Rel(tree, p)
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(files)
	var sb strings.Builder
	var omitted []string
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(tree, f))
		if err != nil || bytes.IndexByte(b, 0) >= 0 || len(b) > 200_000 {
			omitted = append(omitted, f+" (binary or over 200 KB)")
			continue
		}
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		var fb strings.Builder
		fmt.Fprintf(&fb, "=== %s (%d lines)\n", f, len(lines))
		for i, line := range lines {
			fmt.Fprintf(&fb, "%d| %s\n", i+1, line)
		}
		if sb.Len()+fb.Len() > limit {
			omitted = append(omitted, f+" (listing limit)")
			continue
		}
		sb.WriteString(fb.String())
	}
	if len(omitted) > 0 {
		sb.WriteString("=== files not listed\n" + strings.Join(omitted, "\n") + "\n")
	}
	return sb.String()
}

func judgeArgs(model, effort, sysFile, schema string) []string {
	args := []string{"-p", "--model", model,
		"--output-format", "stream-json", "--verbose",
		"--setting-sources", "", "--strict-mcp-config", "--no-session-persistence",
		"--tools", "", "--max-turns", "6",
		"--system-prompt-file", sysFile,
		"--json-schema", schema}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	return args
}

// JudgeOpts are the judge settings of a plan.
type JudgeOpts struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
	Runs   int    `json:"runs"`
	// Extra is the share of stages, drawn by a hash of track and stage so
	// a resumed run draws the same ones, that get one more judge run to
	// measure agreement.
	Extra   float64 `json:"extraFraction"`
	WallMin int     `json:"wallMinutes"`
}

// judge runs both judge calls and the fitness functions for stage k, run n.
func judge(ctx context.Context, c *Config, t Track, p *Problem, k, n int, o JudgeOpts) (*Judgement, error) {
	l, err := c.lang(t.Lang)
	if err != nil {
		return nil, err
	}
	sd := t.stageDir(c, k)
	var m Metrics
	if err := readJSON(filepath.Join(sd, "metrics.json"), &m); err != nil {
		return nil, fmt.Errorf("%s S%d: measure first: %w", t, k, err)
	}
	tree := filepath.Join(sd, "tree")
	code := listing(tree, l, c.TreeChars)
	diff, _ := git(t.ws(c), append([]string{"diff", "-M", stageTag(k - 1), m.Judged}, pathspecs(l)...)...)
	if len(diff) > c.DiffChars {
		diff = diff[:c.DiffChars] + "\n[diff truncated]\n"
	}
	list, err := checklist(c.Root, t.Problem, k)
	if err != nil {
		return nil, err
	}
	bd, err := boundaries(c.Root, t.Problem, k)
	if err != nil {
		return nil, err
	}
	bounds := "<boundaries>\n" + bd.Text + "\n</boundaries>\n\nParts (use these names exactly): " + strings.Join(bd.Parts, "; ") + "\n\n"
	mj, _ := json.MarshalIndent(struct {
		Built bool     `json:"built"`
		Test  any      `json:"test"`
		Lines any      `json:"locOwn"`
		Deps  any      `json:"locDependencies"`
		Diff  any      `json:"diff"`
		Flags []string `json:"flags"`
	}{m.Built, m.Test, m.Loc, m.Deps, m.Diff, m.Flags}, "", " ")
	files := classifiable(tree, l)
	head := fmt.Sprintf("Language: %s. Stage %d (%s) of problem %s.\n\n<problem>\n%s</problem>\n\n",
		l.Display, k, p.Heads[k], t.Problem, p.statement(k))
	tail := fmt.Sprintf("<metrics>\n%s\n</metrics>\n\n<diff from the previous stage>\n%s</diff>\n\n<code>\n%s</code>\n", mj, diff, code)

	env, err := claudeEnv(c, nil, nil)
	if err != nil {
		return nil, err
	}
	// call runs one judge call and checks its output with check; a call
	// that fails or does not pass the check is tried once more, and an
	// error is returned rather than a score.
	call := func(i int, sysFile, schema, prompt string, check func(json.RawMessage) error) (Outcome, []Outcome, error) {
		var spent []Outcome
		var last error
		for try := 1; try <= 2; try++ {
			if last != nil {
				// The retry says what the harness rejected, so the judge
				// corrects it rather than repeating its reading.
				prompt += "\n\nThe harness rejected your previous answer: " + last.Error() +
					". Answer again in full, correcting this."
			}
			logf, err := os.Create(filepath.Join(sd, fmt.Sprintf("judge-%d-call%d-try%d.jsonl", n, i, try)))
			if err != nil {
				return Outcome{}, spent, err
			}
			r := &Run{Args: judgeArgs(o.Model, o.Effort, sysFile, schema), Dir: sd, Env: env,
				Prompt: prompt, Wall: time.Duration(o.WallMin) * time.Minute,
				Price: c.Prices[o.Model], Log: logf}
			out := r.run(ctx, c.Claude)
			logf.Close()
			spent = append(spent, out)
			switch {
			case out.Status == "rate_limited" || out.Status == "interrupted":
				return out, spent, fmt.Errorf("judge call %d: %s", i, out.Status)
			case out.Status != "done" || len(out.Structured) == 0:
				last = fmt.Errorf("judge call %d: %s %s", i, out.Status, oneLine(out.Result, 200))
			default:
				if last = check(out.Structured); last == nil {
					return out, spent, nil
				}
				last = fmt.Errorf("judge call %d: invalid output: %w", i, last)
			}
		}
		return Outcome{}, spent, last
	}
	j := &Judgement{Scores: map[string]float64{}}
	sys1, err := systemPrompt(c, t.Lang, 1)
	if err != nil {
		return nil, err
	}
	p1 := head + bounds + "Source files to assign (every one, paths as written):\n" + strings.Join(files, "\n") + "\n\n" + tail
	var cl Classification
	o1, spent, err := call(1, sys1, schema1, p1, func(raw json.RawMessage) error {
		cl = Classification{}
		if err := json.Unmarshal(raw, &cl); err != nil {
			return err
		}
		return checkClassification(t.Lang, tree, files, &cl, bd)
	})
	j.Cost = append(j.Cost, spent...)
	if err != nil {
		return j, err
	}
	j.Call1 = o1.Structured
	j.Fitness = fitness(t.Lang, tree, &m, &cl, files, bd)
	writeJSON(filepath.Join(sd, fmt.Sprintf("fitness-%d.json", n)), j.Fitness)
	aj, _ := json.MarshalIndent(struct {
		Checks []Check  `json:"checks"`
		Access *Summary `json:"accessMap"`
	}{j.Fitness.Checks, j.Fitness.Access}, "", " ")

	sys2, err := systemPrompt(c, t.Lang, 2)
	if err != nil {
		return nil, err
	}
	want := checklistIDs(list)
	if len(want) == 0 {
		return j, fmt.Errorf("%s S%d: checklist has no items", t.Problem, k)
	}
	p2 := head + bounds + "<checklist>\n" + list + "\n</checklist>\n\nChecklist items to score in D, every one: " +
		strings.Join(want, ", ") + "\n\n<access map and checks of criterion H>\n" + string(aj) + "\n</access map and checks of criterion H>\n\n" + tail
	scores := map[string]float64{}
	var dres DResult
	o2, spent, err := call(2, sys2, schema2(k), p2, func(raw json.RawMessage) error {
		var err error
		scores, dres, err = scoreCall2(raw, k, want)
		return err
	})
	j.Cost = append(j.Cost, spent...)
	if err != nil {
		return j, err
	}
	j.Call2 = o2.Structured
	j.D = dres
	for key, v := range scores {
		j.Scores[key] = v
	}
	if !m.Built {
		j.Scores["D"] = 0
	}
	j.Scores["H"] = j.Fitness.Points
	for _, v := range j.Scores {
		j.Total += v
	}
	if k == 0 {
		j.Total *= 100.0 / 85.0
	}
	return j, writeJSON(filepath.Join(sd, fmt.Sprintf("judge-%d.json", n)), j)
}

// DResult records how the D score was formed from the checklist.
type DResult struct {
	Expected int      `json:"expected"`
	Points   int      `json:"points"`
	Missing  []string `json:"missing,omitempty"`
	Unknown  []string `json:"unknown,omitempty"`
}

var (
	itemRow   = regexp.MustCompile(`(?m)^\|\s*(P\d+\.S\d+\.\d+)\s*\|`)
	anyItemID = regexp.MustCompile(`P\d+\.S\d+\.\d+`)
)

// checklistIDs lists the items a stage is scored on: its own table rows
// and the earlier items its carry-forward list names.
func checklistIDs(section string) []string {
	var out []string
	seen := map[string]bool{}
	addID := func(id string) {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, m := range itemRow.FindAllStringSubmatch(section, -1) {
		addID(m[1])
	}
	if i := strings.Index(section, "Carry-forward:"); i >= 0 {
		rest := section[i:]
		if j := strings.Index(rest, "\n### "); j >= 0 {
			rest = rest[:j]
		}
		for _, id := range anyItemID.FindAllString(rest, -1) {
			addID(id)
		}
	}
	return out
}

// scoreCall2 checks the second call's output and computes A, C, D, E, F,
// and G. Every criterion must be present; C must be present after the
// start and is ignored at it; D counts every expected item, a missing one
// as 0 points, and too many missing items reject the output.
func scoreCall2(raw json.RawMessage, k int, want []string) (map[string]float64, DResult, error) {
	var d DResult
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, d, err
	}
	scores := map[string]float64{}
	limits := map[string]float64{"A": 20, "B": 10, "C": 15, "E": 10, "F": 10, "G": 10}
	for key, maxv := range limits {
		if key == "C" && k == 0 {
			continue
		}
		var s struct {
			Score *float64 `json:"score"`
		}
		if r, ok := obj[key]; !ok || string(r) == "null" || json.Unmarshal(r, &s) != nil || s.Score == nil {
			return nil, d, fmt.Errorf("criterion %s missing", key)
		}
		if *s.Score < 0 || *s.Score > maxv {
			return nil, d, fmt.Errorf("criterion %s score %.1f outside 0..%.0f", key, *s.Score, maxv)
		}
		scores[key] = *s.Score
	}
	var items struct {
		Items []struct {
			ID     string `json:"id"`
			Points *int   `json:"points"`
		} `json:"items"`
	}
	if r, ok := obj["D"]; !ok || json.Unmarshal(r, &items) != nil {
		return nil, d, fmt.Errorf("criterion D missing")
	}
	got := map[string]int{}
	for _, it := range items.Items {
		if !contains(want, it.ID) {
			d.Unknown = append(d.Unknown, it.ID)
			continue
		}
		if _, dup := got[it.ID]; dup {
			return nil, d, fmt.Errorf("D item %s scored twice", it.ID)
		}
		if it.Points == nil || *it.Points < 0 || *it.Points > 2 {
			return nil, d, fmt.Errorf("D item %s has no points in 0..2", it.ID)
		}
		got[it.ID] = *it.Points
	}
	d.Expected = len(want)
	for _, id := range want {
		p, ok := got[id]
		if !ok {
			d.Missing = append(d.Missing, id)
		}
		d.Points += p
	}
	if 4*len(d.Missing) > len(want) {
		return nil, d, fmt.Errorf("D leaves out %d of %d items", len(d.Missing), len(want))
	}
	scores["D"] = 15 * float64(d.Points) / float64(2*len(want))
	return scores, d, nil
}
