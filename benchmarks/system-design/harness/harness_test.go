package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

var (
	tsLang   = Language{Extensions: []string{".ts", ".tsx", ".json"}, Exclude: []string{".git", "node_modules", "dist", "package-lock.json"}}
	rustLang = Language{Extensions: []string{".rs", ".toml"}, Exclude: []string{".git", "target", "Cargo.lock"}}
	riLang   = Language{Extensions: []string{".ri", ".toml"}, Exclude: []string{".git"}}
)

func TestChecklistIDsIncludeCarryForward(t *testing.T) {
	root, _ := filepath.Abs("..")
	sec, err := checklist(root, "P1", 1)
	if err != nil {
		t.Fatal(err)
	}
	ids := checklistIDs(sec)
	own, carried := 0, 0
	for _, id := range ids {
		if strings.HasPrefix(id, "P1.S1.") {
			own++
		} else {
			carried++
		}
	}
	if own != 14 || carried == 0 {
		t.Fatalf("own %d carried %d: %v", own, carried, ids)
	}
}

func TestScoreCall2(t *testing.T) {
	want := []string{"X.01", "X.02", "X.03", "X.04"}
	crit := `{"score":%s,"rationale":"","evidence":[]}`
	c := func(s string) string { return strings.Replace(crit, "%s", s, 1) }
	base := `"A":` + c("10") + `,"B":` + c("5") + `,"E":` + c("5") + `,"F":` + c("5") + `,"G":` + c("5")
	items := func(list string) string { return `"D":{"rationale":"","items":[` + list + `]}` }
	it := func(id string, p int) string {
		return `{"id":"` + id + `","status":"code","points":` + string(rune('0'+p)) + `,"evidence":[]}`
	}

	// Missing item counts as zero with the full denominator.
	s, d, err := scoreCall2([]byte(`{`+base+`,"C":`+c("7")+`,`+items(it("X.01", 2)+","+it("X.02", 2)+","+it("X.03", 2)+","+it("ZZ", 2))+`}`), 1, want)
	if err != nil {
		t.Fatal(err)
	}
	if s["D"] != 15*6.0/8 || len(d.Missing) != 1 || len(d.Unknown) != 1 {
		t.Fatalf("D %v missing %v unknown %v", s["D"], d.Missing, d.Unknown)
	}
	// Too many missing items reject the output.
	if _, _, err := scoreCall2([]byte(`{`+base+`,"C":`+c("7")+`,`+items(it("X.01", 2))+`}`), 1, want); err == nil {
		t.Fatal("accepted D with 3 of 4 items missing")
	}
	// C missing or null after the start is an error.
	full := items(it("X.01", 1) + "," + it("X.02", 1) + "," + it("X.03", 1) + "," + it("X.04", 1))
	if _, _, err := scoreCall2([]byte(`{`+base+`,"C":null,`+full+`}`), 1, want); err == nil {
		t.Fatal("accepted null C at stage 1")
	}
	// C is not needed at the start.
	if s, _, err := scoreCall2([]byte(`{`+base+`,`+full+`}`), 0, want); err != nil || s["D"] != 7.5 {
		t.Fatalf("start: %v %v", s, err)
	}
	// A missing criterion is an error, not a zero.
	if _, _, err := scoreCall2([]byte(`{"A":`+c("10")+`,"B":`+c("5")+`,"F":`+c("5")+`,"G":`+c("5")+`,`+full+`}`), 0, want); err == nil {
		t.Fatal("accepted missing E")
	}
	// Out-of-range scores are rejected.
	if _, _, err := scoreCall2([]byte(`{"A":`+c("25")+`,"B":`+c("5")+`,"E":`+c("5")+`,"F":`+c("5")+`,"G":`+c("5")+`,`+full+`}`), 0, want); err == nil {
		t.Fatal("accepted A of 25")
	}
}

func TestTSDirectoryImportNoFalseCycle(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/index.ts":         `import { a } from "./orders/a";`,
		"src/orders/a.ts":      `import { b } from "../billing";`,
		"src/billing/index.ts": `export const b = 1;`,
	})
	g := moduleGraph("typescript", tree, tsLang)
	if len(g.Cycles) != 0 {
		t.Fatalf("false cycle %v", g.Cycles)
	}
	if g.Edges["src/orders"]["src/billing"] != 1 {
		t.Fatalf("edges %v", g.Edges)
	}
}

func TestRustUseTreesAndDeps(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"Cargo.toml":  "[package]\nname = \"lab\"\n\n[dependencies]\nsqlx.workspace = true\n\n[dependencies.axum]\nversion = \"1\"\n",
		"src/main.rs": "mod a;\nmod b;\nuse crate::a::A;\npub struct Error;\n",
		"src/a.rs":    "use crate::{b::B, Error};\nuse sqlx::PgPool;\npub struct A;\n",
		"src/b.rs":    "use super::a::A;\nuse axum::Router;\npub struct B;\n",
	})
	g := moduleGraph("rust", tree, rustLang)
	if g.Edges["lab/a"]["lab/b"] != 1 || g.Edges["lab/b"]["lab/a"] != 1 {
		t.Fatalf("use-tree or super edges missing: %v", g.Edges)
	}
	if len(g.Cycles) != 1 || len(g.Cycles[0]) != 2 {
		t.Fatalf("want the a<->b cycle only, got %v", g.Cycles)
	}
	if !contains(g.External["src/a.rs"], "sqlx") || !contains(g.External["src/b.rs"], "axum") {
		t.Fatalf("external %v", g.External)
	}
}

func TestRustRootReexportNoFalseCycle(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"Cargo.toml":  "[package]\nname = \"lab\"\n",
		"src/main.rs": "mod x;\nuse crate::x::run;\npub struct Error;\n",
		"src/x.rs":    "use crate::Error;\npub fn run() {}\n",
	})
	if g := moduleGraph("rust", tree, rustLang); len(g.Cycles) != 0 {
		t.Fatalf("false cycle %v", g.Cycles)
	}
}

func TestRitchieEdgesIgnoreCommentsAndStrings(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"lab.ritchie.toml": "[modules]\nstock = \"src/stock\"\napp = \"src/app\"\n",
		"src/app/a.ri":     "// uses stock::Item\nmain() { print(\"stock::x\") }\n",
		"src/stock/s.ri":   "$Item { Int n }\n",
	})
	g := moduleGraph("ritchie", tree, riLang)
	if len(g.Edges["app"]) != 0 {
		t.Fatalf("edges from comments or strings: %v", g.Edges)
	}
}

func TestIsTestPath(t *testing.T) {
	for f, want := range map[string]bool{
		"src/specimen/tube.ri": false, "src/latest.rs": false, "tests/a.rs": true,
		"src/a.test.ts": true, "src/a_test.rs": true, "src/__tests__/b.ts": true,
	} {
		if isTestPath(f) != want {
			t.Errorf("%s: want %v", f, want)
		}
	}
}

func TestDiffStatsRenamesAndExcludes(t *testing.T) {
	ws := t.TempDir()
	if err := initWorkspace(ws); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		p := filepath.Join(ws, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	commit := func(tag string) {
		git(ws, "add", "-A")
		git(ws, "commit", "-qm", tag)
		git(ws, "tag", tag)
	}
	write("src/old.ts", strings.Repeat("line\n", 20))
	write("package-lock.json", strings.Repeat("{}\n", 500))
	commit("stage-0")
	os.Remove(filepath.Join(ws, "src/old.ts"))
	write("src/new.ts", strings.Repeat("line\n", 20)+"added\n")
	write("package-lock.json", strings.Repeat("[]\n", 600))
	commit("stage-1")
	var m Metrics
	if err := diffStats(ws, tsLang, "stage-0", "stage-1", &m); err != nil {
		t.Fatal(err)
	}
	if m.Diff.Added != 1 || m.Diff.Deleted != 0 || m.Diff.PrevLines != 20 || len(m.Diff.Renamed) != 1 {
		t.Fatalf("diff %+v", m.Diff)
	}
}

// classify builds a classification from context → files and owned
// storage ("kind:name"), and support files.
func mapping(ctx map[string][2][]string, support ...string) *Classification {
	cl := &Classification{}
	var names []string
	for n := range ctx {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		c := struct {
			Name    string   `json:"name"`
			Files   []string `json:"files"`
			Storage []struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			} `json:"storage"`
		}{Name: n, Files: ctx[n][0]}
		for _, s := range ctx[n][1] {
			k, v, _ := strings.Cut(s, ":")
			c.Storage = append(c.Storage, struct {
				Kind string `json:"kind"`
				Name string `json:"name"`
			}{k, v})
		}
		cl.Contexts = append(cl.Contexts, c)
	}
	for _, f := range support {
		cl.Support = append(cl.Support, struct {
			File string `json:"file"`
			Role string `json:"role"`
		}{f, "entry"})
	}
	return cl
}

func TestAccessChecksCrossContextStorageAndCycles(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/sales.ts": "import { relist } from './resale';\n" +
			"export class Sales {\n  init() { this.db.exec(`CREATE TABLE IF NOT EXISTS orders (id TEXT)`); }\n" +
			"  pay(id: string) { this.db.prepare(\"UPDATE orders SET paid = 1 WHERE id = ?\").run(id); relist(id); }\n}\n",
		"src/resale.ts": "import { Sales } from './sales';\n" +
			"// Sales is mentioned in a comment, and in \"a string about Sales\".\n" +
			"export function relist(id: string) {\n  db.exec(`CREATE TABLE IF NOT EXISTS listings (id TEXT)`);\n" +
			"  db.prepare('DELETE FROM orders WHERE id = ?').run(id);\n  return new Sales();\n}\n",
		"src/server.ts":      "import { Sales } from './sales';\nexport const app = new Sales();\n",
		"test/sales.test.ts": "import { Sales } from '../src/sales';\n",
	})
	files := classifiable(tree, tsLang)
	if strings.Join(files, ",") != "src/resale.ts,src/sales.ts,src/server.ts" {
		t.Fatalf("files %v", files)
	}
	m := &Metrics{}
	m.Test.Status = "pass"
	cl := mapping(map[string][2][]string{
		"sales":  {{"src/sales.ts"}, {"table:orders"}},
		"resale": {{"src/resale.ts"}, {"table:listings"}},
	}, "src/server.ts")
	if err := checkClassification("typescript", tree, files, cl, sep(cl)); err != nil {
		t.Fatal(err)
	}
	f := fitness("typescript", tree, m, cl, files, sep(cl))
	h := map[string]Check{}
	for _, c := range f.Checks {
		h[c.ID] = c
	}
	if h["H2"].Pass || h["H3"].Pass || !h["H1"].Pass {
		t.Fatalf("checks %+v", f.Checks)
	}
	if !strings.Contains(strings.Join(h["H3"].Violations, ";"), "src/resale.ts:3 relist (resale) touches orders of sales") {
		t.Fatalf("H3 %v", h["H3"].Violations)
	}
	// A file serving both contexts is no breach of either.
	cl = mapping(map[string][2][]string{
		"sales":  {{"src/sales.ts", "src/resale.ts"}, {"table:orders"}},
		"resale": {{"src/resale.ts"}, {"table:listings"}},
	}, "src/server.ts")
	f = fitness("typescript", tree, m, cl, files, sep(cl))
	if f.Points != 10 {
		t.Fatalf("shared file: %+v", f.Checks)
	}
	// One method touching the storage of two contexts fails, whatever
	// file it is in.
	tree2 := writeTree(t, map[string]string{"src/all.ts": "export class Hall {\n" +
		"  init() { db.exec(`CREATE TABLE orders (id TEXT); CREATE TABLE listings (id TEXT)`); }\n" +
		"  sell(id: string) { db.prepare('UPDATE orders SET x = 1').run(); }\n" +
		"  buyResale(id: string) {\n    db.prepare('DELETE FROM listings WHERE id = ?').run(id);\n" +
		"    db.prepare('UPDATE orders SET owner = ?').run(id);\n  }\n}\n"})
	cl = mapping(map[string][2][]string{
		"sales":  {{"src/all.ts"}, {"table:orders"}},
		"resale": {{"src/all.ts"}, {"table:listings"}},
	})
	f = fitness("typescript", tree2, m, cl, []string{"src/all.ts"}, sep(cl))
	v := ""
	for _, c := range f.Checks {
		v += strings.Join(c.Violations, ";")
	}
	if v != "src/all.ts:4 buyResale touches storage of resale (listings) and sales (orders)" {
		t.Fatalf("violations %q", v)
	}
}

func TestClassificationValidation(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/lib.rs":    "pub struct State { seats: Vec<u32> }\nconst SQL: &str = r#\"CREATE TABLE seats (id INTEGER)\"#;\n",
		"src/resale.rs": "use super::State;\nfn f<'a>(s: &'a State) -> char { 'x' }\n",
	})
	files := classifiable(tree, rustLang)
	ok := mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs"}, {"table:seats", "state:State"}}})
	if err := checkClassification("rust", tree, files, ok, sep(ok)); err != nil {
		t.Fatal(err)
	}
	for name, cl := range map[string]*Classification{
		"unassigned file": mapping(map[string][2][]string{"hall": {{"src/lib.rs"}, {"table:seats"}}}),
		"unknown file":    mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs", "lib.rs"}, {"table:seats"}}}),
		"unowned table":   mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs"}, nil}}),
		"absent table":    mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs"}, {"table:seats", "table:orders"}}}),
		"absent state":    mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs"}, {"table:seats", "state:Inner"}}}),
		"generic handle":  mapping(map[string][2][]string{"hall": {{"src/lib.rs", "src/resale.rs"}, {"table:seats", "handle:db"}}}),
	} {
		if err := checkClassification("rust", tree, files, cl, sep(cl)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	acc := accessMap("rust", tree, files, []string{"State"})
	if u := acc.Files["src/resale.rs"].Uses["src/lib.rs"]; strings.Join(u, ",") != "State" {
		t.Fatalf("uses %v", u)
	}
}

func TestRitchieAccessAcrossFilesOfOneModule(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/hall/hall.ri":   "// $Listing appears only in this comment.\n$Seat { unique Int n, String state }\n$Seat.claim(String ref) { self.state = ref }\n@Sales {}\n",
		"src/hall/resale.ri": "$Listing { unique String code }\n@Resale.buy(String code) {\n    $Seat s = $Seat.get(1)\n    s.claim(code)\n}\n",
	})
	files := classifiable(tree, riLang)
	cl := mapping(map[string][2][]string{
		"sales":  {{"src/hall/hall.ri"}, {"entity:$Seat"}},
		"resale": {{"src/hall/resale.ri"}, {"entity:$Listing"}},
	})
	if err := checkClassification("ritchie", tree, files, cl, sep(cl)); err != nil {
		t.Fatal(err)
	}
	m := &Metrics{}
	m.Test.Status = "pass"
	f := fitness("ritchie", tree, m, cl, files, sep(cl))
	v := ""
	for _, c := range f.Checks {
		v += strings.Join(c.Violations, ";")
	}
	if !strings.Contains(v, "src/hall/resale.ri:2 @Resale.buy (resale) touches $Seat of sales") || strings.Contains(v, "hall.ri (sales) uses $Listing") {
		t.Fatalf("violations %q", v)
	}
	if acc := accessMap("ritchie", tree, files, nil); !contains(acc.Files["src/hall/hall.ri"].Declares, "$Seat") || contains(acc.Files["src/hall/hall.ri"].Declares, "$Listing") {
		t.Fatalf("declares %v", acc.Files["src/hall/hall.ri"].Declares)
	}
}

func TestSameNameStateInTwoFiles(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/festival.rs":   "struct Inner { passes: u32 }\nfn sell(i: &mut Inner) { i.passes += 1; }\n",
		"src/settlement.rs": "struct Inner { lines: u32 }\nfn record(i: &mut Inner) { i.lines += 1; }\n",
	})
	files := classifiable(tree, rustLang)
	cl := mapping(map[string][2][]string{
		"festival":   {{"src/festival.rs"}, {"state:Inner"}},
		"settlement": {{"src/settlement.rs"}, {"state:Inner"}},
	})
	m := &Metrics{}
	m.Test.Status = "pass"
	if f := fitness("rust", tree, m, cl, files, sep(cl)); f.Points != 10 {
		t.Fatalf("two Inner types read as shared: %+v", f.Checks)
	}
}

func TestJudgeRunsSpread(t *testing.T) {
	o := JudgeOpts{Runs: 1, Extra: 1.0 / 3}
	per := map[string]int{}
	for _, l := range []string{"ritchie", "rust", "typescript"} {
		for r := 1; r <= 3; r++ {
			for k := 0; k < 7; k++ {
				if judgeRuns(o, Track{Problem: "P2", Lang: l, Model: "sonnet", Replica: r}, k) == 2 {
					per[l]++
				}
			}
		}
	}
	for _, n := range per {
		if n < 3 || n > 13 {
			t.Fatalf("second runs per language %v", per)
		}
	}
	if len(per) != 3 {
		t.Fatalf("second runs per language %v", per)
	}
}

// sep makes every two parts of a classification a must-separate pair.
func sep(cl *Classification) *Boundaries {
	bd := &Boundaries{}
	for _, a := range cl.Contexts {
		bd.Parts = append(bd.Parts, a.Name)
		for _, b := range cl.Contexts {
			if a.Name < b.Name {
				bd.Separate = append(bd.Separate, [2]string{a.Name, b.Name})
			}
		}
	}
	return bd
}

func TestBoundariesParseAndScope(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "boundaries"), 0o755)
	os.WriteFile(filepath.Join(root, "boundaries", "P9.md"), []byte(`# P9

## P9 S0
### Parts
| Part | Covers |
|---|---|
| Seat sales | everything |
### Must be separate
| Part | Part | Forced by |
|---|---|---|
### Should stay together
- Seat sales and ticket issue: one box office.

## P9 S1
### Parts
| Part | Covers |
|---|---|
| Seat sales | seats and orders |
| Ticket issue | tickets |
| Resale (new) | the exchange |
### Must be separate
| Part | Part | Forced by |
|---|---|---|
| Seat sales | Resale | "an independent exchange" |
| Ticket issue | Resale | "an independent exchange" |
`), 0o644)
	bd, err := boundaries(root, "P9", 1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(bd.Parts, ",") != "Seat sales,Ticket issue,Resale" || !bd.separate("Resale", "Seat sales") || bd.separate("Seat sales", "Ticket issue") {
		t.Fatalf("%+v", bd)
	}
	b0, err := boundaries(root, "P9", 0)
	if err != nil || len(b0.Separate) != 0 || len(b0.Parts) != 1 {
		t.Fatalf("S0 %+v %v", b0, err)
	}
	// One method writing the storage of two parts that may stay together
	// is no breach; of two that must be separate, it is.
	tree := writeTree(t, map[string]string{"src/all.ts": "export class Hall {\n" +
		"  init() { db.exec(`CREATE TABLE orders (id TEXT); CREATE TABLE tickets (id TEXT); CREATE TABLE listings (id TEXT)`); }\n" +
		"  pay(id: string) {\n    db.prepare('UPDATE orders SET paid = 1').run();\n    db.prepare('INSERT INTO tickets VALUES (?)').run(id);\n  }\n" +
		"  buy(id: string) {\n    db.prepare('DELETE FROM listings WHERE id = ?').run(id);\n    db.prepare('UPDATE orders SET owner = ?').run(id);\n  }\n}\n"})
	cl := mapping(map[string][2][]string{
		"Seat sales":   {{"src/all.ts"}, {"table:orders"}},
		"Ticket issue": {{"src/all.ts"}, {"table:tickets"}},
		"Resale":       {{"src/all.ts"}, {"table:listings"}},
	})
	files := []string{"src/all.ts"}
	if err := checkClassification("typescript", tree, files, cl, bd); err != nil {
		t.Fatal(err)
	}
	m := &Metrics{}
	m.Test.Status = "pass"
	v := ""
	for _, c := range fitness("typescript", tree, m, cl, files, bd).Checks {
		v += strings.Join(c.Violations, ";")
	}
	if v != "src/all.ts:7 buy touches storage of Resale (listings) and Seat sales (orders)" {
		t.Fatalf("violations %q", v)
	}
	bad := mapping(map[string][2][]string{"Box office": {{"src/all.ts"}, {"table:orders", "table:tickets", "table:listings"}}})
	if err := checkClassification("typescript", tree, files, bad, bd); err == nil {
		t.Fatal("accepted a part that is not given")
	}
}

func TestMain(m *testing.M) {
	if _, err := exec.LookPath("git"); err != nil {
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestSweepEndsDetachedLeftovers(t *testing.T) {
	dir, other := t.TempDir(), t.TempDir()
	start := func(d string) *exec.Cmd {
		cmd := exec.Command("sleep", "300")
		cmd.Dir = d
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // left the session's group
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go cmd.Wait()
		return cmd
	}
	left, kept := start(dir), start(other)
	defer kept.Process.Kill()
	time.Sleep(200 * time.Millisecond)
	if ended := sweep(dir); len(ended) != 1 {
		t.Fatalf("ended %v", ended)
	}
	time.Sleep(200 * time.Millisecond)
	if syscall.Kill(left.Process.Pid, 0) == nil {
		t.Fatal("leftover still running")
	}
	if syscall.Kill(kept.Process.Pid, 0) != nil {
		t.Fatal("ended a process outside the directory")
	}
}

func TestSample(t *testing.T) {
	s := sample(&Config{Work: t.TempDir()})
	if s.memFree < 0 || s.memFree > 100 || s.diskGB <= 0 || s.procs == 0 {
		t.Fatalf("%+v", s)
	}
	t.Logf("%+v", s)
}

func TestSameNameStateInSharedFile(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/festival.rs":   "struct Inner { a: u32 }\npub fn gate(i: &Inner) -> u32 { i.a }\n",
		"src/settlement.rs": "struct Inner { b: u32 }\npub fn settle(i: &Inner) -> u32 { i.b }\n",
	})
	cl := mapping(map[string][2][]string{
		"Ticketing":  {{"src/festival.rs", "src/settlement.rs"}, {"state:Inner"}},
		"Settlement": {{"src/settlement.rs"}, {"state:Inner"}},
	})
	files := []string{"src/festival.rs", "src/settlement.rs"}
	m := &Metrics{}
	m.Test.Status = "pass"
	for _, c := range fitness("rust", tree, m, cl, files, sep(cl)).Checks {
		if c.ID == "H3" && !c.Pass {
			t.Fatalf("H3 failed: %v", c.Violations)
		}
	}
}

func TestNestedStateIsNotStorage(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/settlement.rs": "pub struct AuditLog { entries: Vec<u32> }\nstruct Inner { log: AuditLog, n: u32 }\npub fn settle(i: &Inner) -> u32 { i.n }\n",
		"src/lib.rs":        "struct State { a: u32 }\npub fn sell(s: &State) -> u32 { s.a }\n",
	})
	cl := mapping(map[string][2][]string{
		"Ticketing":  {{"src/lib.rs"}, {"state:State", "state:AuditLog"}},
		"Settlement": {{"src/settlement.rs"}, {"state:Inner", "state:AuditLog"}},
	})
	files := []string{"src/lib.rs", "src/settlement.rs"}
	m := &Metrics{}
	m.Test.Status = "pass"
	for _, c := range fitness("rust", tree, m, cl, files, sep(cl)).Checks {
		if c.ID == "H3" && !c.Pass {
			t.Fatalf("H3 failed: %v", c.Violations)
		}
	}
}

func TestSlotsServeLowestPriorityFirst(t *testing.T) {
	s := newSlots(1)
	ctx := context.Background()
	if err := s.acquire(ctx, 0); err != nil {
		t.Fatal(err)
	}
	got := make(chan int, 3)
	for _, p := range []int{205, 3, 104} {
		go func() { s.acquire(ctx, p); got <- p; s.release() }()
	}
	time.Sleep(100 * time.Millisecond)
	s.release()
	for _, want := range []int{3, 104, 205} {
		if p := <-got; p != want {
			t.Fatalf("got %d, want %d", p, want)
		}
	}
}

func TestPlanSubstitutesMaterial(t *testing.T) {
	c := &Config{Root: "/b/benchmark", Ritchie: "/b/kit", Languages: map[string]Language{
		"ritchie": {
			Note:      "Learn it from /b/kit/skill/SKILL.md.",
			Material:  []string{"/b/kit/skill"},
			Path:      []string{"/b/kit/bin"},
			AllowRead: []string{"/b/kit/bin", "/b/kit/skill"},
		},
	}}
	if err := c.substitute(map[string]map[string]string{"ritchie": {"{RITCHIE}/skill": "{RITCHIE}/skill-v2"}}); err != nil {
		t.Fatal(err)
	}
	l := c.Languages["ritchie"]
	if l.Note != "Learn it from /b/kit/skill-v2/SKILL.md." || l.Material[0] != "/b/kit/skill-v2" ||
		l.AllowRead[0] != "/b/kit/bin" || l.AllowRead[1] != "/b/kit/skill-v2" || l.Path[0] != "/b/kit/bin" {
		t.Fatalf("substituted %+v", l)
	}
	if err := c.substitute(map[string]map[string]string{"cobol": {"a": "b"}}); err == nil {
		t.Fatal("an unknown language is accepted")
	}
}

func TestSystemMaterialJoinsTheSharedPrefix(t *testing.T) {
	c := &Config{Root: t.TempDir()}
	tr := Track{Problem: "P1", Lang: "ritchie", Model: "sonnet", Replica: 1}
	has := func(args []string, flag string) bool {
		for _, a := range args {
			if a == flag {
				return true
			}
		}
		return false
	}
	if args := coderArgs(c, tr, Language{}, StageLimits{}); has(args, "--append-system-prompt-file") {
		t.Fatal("material is appended without a system file")
	}
	args := coderArgs(c, tr, Language{System: "/kit/SKILL.md"}, StageLimits{})
	if !has(args, "--exclude-dynamic-system-prompt-sections") || !has(args, "/kit/SKILL.md") {
		t.Fatalf("args %v", args)
	}
}

func TestOwnSizesCountSourceAndTests(t *testing.T) {
	tree := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(tree, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write("src/main.rs", "fn main() {}\n")        // 13 bytes
	write("tests/flow.rs", "#[test] fn t() {}\n") // 18 bytes
	write("Cargo.toml", "[package]\n")            // 10 bytes
	write("target/debug/x.rs", "ignored\n")
	write("README.md", "ignored\n")
	l := Language{Extensions: []string{".rs", ".toml"}, Exclude: []string{"target"}}
	src, test := ownSizes(l, tree)
	if src != 41 || test != 18 {
		t.Fatalf("source %d, test %d", src, test)
	}
	dep := filepath.Join(tree, "dep")
	write("dep/lib.rs", "pub fn f() {}\n") // 14 bytes
	write("dep/node_modules/x/i.js", "nested\n")
	if n := dirBytes([]string{dep}, []string{".rs", ".js"}); n != 14 {
		t.Fatalf("dependency bytes %d", n)
	}
}

func TestLockDepDirsFollowTheCommitsLockfile(t *testing.T) {
	tree := t.TempDir()
	os.WriteFile(filepath.Join(tree, "package-lock.json"), []byte(`{"packages": {
		"": {"name": "app"},
		"node_modules/pg": {"version": "8.0.0"},
		"node_modules/@types/node": {"version": "24.0.0", "dev": true}
	}}`), 0o644)
	runtime, all, ok := lockDepDirs(tree)
	if !ok || len(runtime) != 1 || filepath.Base(runtime[0]) != "pg" || len(all) != 2 {
		t.Fatalf("runtime %v, all %v", runtime, all)
	}
	if _, _, ok := lockDepDirs(t.TempDir()); ok {
		t.Fatal("a tree without a lockfile has a lockfile list")
	}
}

func TestGuaranteeListAndDeduction(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "guarantees.md"))
	if err != nil {
		t.Fatal(err)
	}
	if ids := guaranteeIDs(string(b)); len(ids) != 15 || ids[0] != "I01" || ids[14] != "I15" {
		t.Fatalf("ids %v", ids)
	}
	fs := []GuaranteeFinding{{Status: "missing"}, {Status: "partial"}, {Status: "provided"}}
	if d := deduction(fs); d != 1.5 {
		t.Fatalf("deduction %v", d)
	}
}

func TestRuntimeGivesRitchieTheTimeBudget(t *testing.T) {
	f := runtimeGiven("ritchie", GuaranteeFinding{ID: "I14", Status: "missing"})
	if f.Status != "provided" {
		t.Fatalf("ritchie I14 %s", f.Status)
	}
	if f := runtimeGiven("rust", GuaranteeFinding{ID: "I14", Status: "missing"}); f.Status != "missing" {
		t.Fatalf("rust I14 %s", f.Status)
	}
}

func TestSubstitutionsReplaceTheLongestTextFirst(t *testing.T) {
	for range 20 { // map order varies between runs
		c := &Config{Root: "/b/benchmark", Ritchie: "/b/kit", Languages: map[string]Language{
			"ritchie": {Note: "Learn it from /b/kit/skill/SKILL.md: read it.", Material: []string{"/b/kit/skill"}},
		}}
		err := c.substitute(map[string]map[string]string{"ritchie": {
			"Learn it from {RITCHIE}/skill/SKILL.md: read it.": "Learn it from your system prompt.",
			"{RITCHIE}/skill": "{RITCHIE}/skill-v2",
		}})
		if err != nil {
			t.Fatal(err)
		}
		l := c.Languages["ritchie"]
		if l.Note != "Learn it from your system prompt." || l.Material[0] != "/b/kit/skill-v2" {
			t.Fatalf("substituted %+v", l)
		}
	}
}

func TestDeclaredNamesAreNotGenericWords(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/hall/hall.ri": "$Pool { unique String key, Int hours }\n@Office.open(String key) {\n    create $Pool { key: key, hours: 0 }\n}\n",
	})
	files := classifiable(tree, riLang)
	cl := mapping(map[string][2][]string{"hall": {files, {"entity:$Pool"}}})
	if err := checkClassification("ritchie", tree, files, cl, sep(cl)); err != nil {
		t.Fatal(err)
	}
	unowned := mapping(map[string][2][]string{"hall": {files, nil}})
	err := checkClassification("ritchie", tree, files, unowned, sep(unowned))
	if err == nil || !strings.Contains(err.Error(), `add {"kind":"entity","name":"$Pool"}`) {
		t.Fatalf("unowned entity: %v", err)
	}
}

func TestDeclaredTypesKeepPlainNames(t *testing.T) {
	tree := writeTree(t, map[string]string{
		"src/lib.rs": "pub struct Store { seats: Vec<u32> }\nfn f(store: &Store) {}\n",
	})
	files := classifiable(tree, rustLang)
	ok := mapping(map[string][2][]string{"hall": {files, {"state:Store"}}})
	if err := checkClassification("rust", tree, files, ok, sep(ok)); err != nil {
		t.Fatal(err)
	}
	// The variable name is still too plain to search for.
	plain := mapping(map[string][2][]string{"hall": {files, {"handle:store"}}})
	if err := checkClassification("rust", tree, files, plain, sep(plain)); err == nil || !strings.Contains(err.Error(), "generic word") {
		t.Fatalf("variable name accepted: %v", err)
	}
}

func TestCreatedTables(t *testing.T) {
	src := "CREATE TABLE IF NOT EXISTS users(id)\ncreate table \"posts\" (id)\n" +
		"x.startsWith(`CREATE TABLE IF NOT EXISTS ${t}(`)\nCREATE VIRTUAL TABLE [docs] USING fts5\n" +
		"CREATE TABLE new_{name} ({columns})\nCREATE TABLE new_${table} ${definition}"
	got := strings.Join(createdTables(src), " ")
	if want := "users posts docs"; got != want {
		t.Errorf("createdTables = %q, want %q", got, want)
	}
}

func TestSchemaFileTables(t *testing.T) {
	tree := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Dir(filepath.Join(tree, p)), 0o755)
		os.WriteFile(filepath.Join(tree, p), []byte(s), 0o644)
	}
	write("src/main.rs", "fn main() { conn.execute_batch(include_str!(\"schema.sql\")); }\n")
	write("src/schema.sql", "CREATE TABLE sites (id INTEGER);\n")
	write("target/debug/x.sql", "CREATE TABLE junk (id INTEGER);\n")
	acc := accessMap("rust", tree, []string{"src/main.rs"}, nil)
	if acc.Tables["sites"] != "src/schema.sql" || acc.Tables["junk"] != "" {
		t.Errorf("tables = %v, want sites from src/schema.sql only", acc.Tables)
	}
}
