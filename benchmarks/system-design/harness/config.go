package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// Price is a model's list price in USD per million tokens.
type Price struct {
	In          float64 `json:"in"`
	Out         float64 `json:"out"`
	CacheRead   float64 `json:"cacheRead"`
	CacheWrite5 float64 `json:"cacheWrite5m"`
	CacheWrite1 float64 `json:"cacheWrite1h"`
}

// Language holds what the harness needs to run, build, and scan one language.
type Language struct {
	Display    string            `json:"display"`
	Extensions []string          `json:"extensions"`
	Note       string            `json:"note"`
	Material   []string          `json:"material"`
	Path       []string          `json:"path"`
	Env        map[string]string `json:"env"`
	AllowRead  []string          `json:"allowRead"`
	AllowWrite []string          `json:"allowWrite"`
	Domains    []string          `json:"domains"`
	Build      string            `json:"build"`
	Test       string            `json:"test"`
	Exclude    []string          `json:"exclude"`
	Pending    string            `json:"pending"`
	// System is a file of material appended to the coder's system prompt,
	// which sessions then share through the prompt cache.
	System string `json:"system"`
}

// Config is harness/config.json with every path made absolute.
type Config struct {
	Root          string              `json:"-"`
	Work          string              `json:"-"` // workspaces and coder caches, outside the benchmark tree
	WorkDir       string              `json:"work"`
	Ritchie       string              `json:"-"` // installation prefix of the ritchie command
	Skill         string              `json:"-"` // the Ritchie skill: SKILL.md and its topic files under skill/
	Claude        string              `json:"claude"`
	TokenService  string              `json:"tokenService"`
	Prices        map[string]Price    `json:"prices"`
	Languages     map[string]Language `json:"languages"`
	CoderTools    string              `json:"coderTools"`
	DenyRead      []string            `json:"denyRead"`
	Warn          float64             `json:"warnFraction"`
	MaxFiveHour   float64             `json:"maxFiveHourUtilization"`
	MaxSevenDay   float64             `json:"maxSevenDayUtilization"`
	TreeChars     int                 `json:"treeCharLimit"`
	DiffChars     int                 `json:"diffCharLimit"`
	BuildMinutes  int                 `json:"buildMinutes"`
	WalkBack      int                 `json:"walkBack"`
	Modularity    string              `json:"modularity"`
	ModularityFor map[string][]string `json:"modularitySkills"`
}

func loadConfig(root string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(root, "harness", "config.json"))
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := json.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("config.json: %w", err)
	}
	c.Root = root
	// The benchmark sits in benchmarks/ of the public release, beside skill/.
	c.Skill = filepath.Join(root, "..", "..", "skill")
	c.Work = c.abs(c.WorkDir)
	if c.Work == "" {
		return nil, fmt.Errorf("config.json: work is empty")
	}
	bin, err := exec.LookPath("ritchie")
	if err != nil {
		return nil, fmt.Errorf("the ritchie command is not on PATH: %w", err)
	}
	if bin, err = filepath.EvalSymlinks(bin); err != nil {
		return nil, err
	}
	c.Ritchie = filepath.Dir(filepath.Dir(bin))
	c.Claude = c.abs(c.Claude)
	c.Modularity = c.abs(c.Modularity)
	for i, p := range c.DenyRead {
		c.DenyRead[i] = c.abs(p)
	}
	for name, l := range c.Languages {
		for _, list := range [][]string{l.Material, l.Path, l.AllowRead, l.AllowWrite} {
			for i, p := range list {
				list[i] = c.abs(p)
			}
		}
		for k, v := range l.Env {
			l.Env[k] = c.expand(v)
		}
		l.Note = c.expand(l.Note)
		c.Languages[name] = l
	}
	return c, nil
}

// expand replaces {ROOT}, {WORK}, {RITCHIE}, {SKILL}, and {HOME} in a
// configuration value. {RITCHIE} is the installation prefix that holds
// bin/ritchie, and {SKILL} is the directory of the Ritchie skill.
func (c *Config) expand(s string) string {
	home, _ := os.UserHomeDir()
	s = strings.ReplaceAll(s, "{ROOT}", c.Root)
	s = strings.ReplaceAll(s, "{WORK}", c.Work)
	s = strings.ReplaceAll(s, "{RITCHIE}", c.Ritchie)
	s = strings.ReplaceAll(s, "{SKILL}", c.Skill)
	return strings.ReplaceAll(s, "{HOME}", home)
}

// abs makes a configured path absolute: ~ is the home directory, and a
// relative path is relative to the benchmark root.
func (c *Config) abs(p string) string {
	p = c.expand(p)
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	if strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, p[2:])
	}
	return filepath.Join(c.Root, p)
}

// substitute replaces, in the note, material, and readable paths of each
// language given, every occurrence of one configured value by another, so
// a plan can give its coders other material than the configuration does.
func (c *Config) substitute(subs map[string]map[string]string) error {
	for name, pairs := range subs {
		l, err := c.lang(name)
		if err != nil {
			return err
		}
		// The longest text is replaced first, so a pair that rewrites a
		// sentence applies before a pair that rewrites a path inside it.
		froms := make([]string, 0, len(pairs))
		for from := range pairs {
			froms = append(froms, from)
		}
		sort.Slice(froms, func(i, j int) bool {
			if len(froms[i]) != len(froms[j]) {
				return len(froms[i]) > len(froms[j])
			}
			return froms[i] < froms[j]
		})
		for _, from := range froms {
			from, to := c.expand(from), c.expand(pairs[from])
			l.Note = strings.ReplaceAll(l.Note, from, to)
			for _, list := range [][]string{l.Material, l.AllowRead} {
				for i, p := range list {
					list[i] = strings.ReplaceAll(p, from, to)
				}
			}
		}
		c.Languages[name] = l
	}
	return nil
}

// system gives each language listed the file appended to its coders'
// system prompt.
func (c *Config) system(files map[string]string) error {
	for name, f := range files {
		l, err := c.lang(name)
		if err != nil {
			return err
		}
		l.System = c.abs(f)
		if _, err := os.Stat(l.System); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		c.Languages[name] = l
	}
	return nil
}

func (c *Config) lang(name string) (Language, error) {
	l, ok := c.Languages[name]
	if !ok {
		return l, fmt.Errorf("unknown language %q", name)
	}
	return l, nil
}

// cost prices one usage record at a model's list price.
func (p Price) cost(u Usage) float64 {
	w5, w1 := u.CacheCreation.Ephemeral5m, u.CacheCreation.Ephemeral1h
	if w5+w1 == 0 {
		w5 = u.CacheCreationInputTokens
	}
	return (float64(u.InputTokens)*p.In +
		float64(u.OutputTokens)*p.Out +
		float64(u.CacheReadInputTokens)*p.CacheRead +
		float64(w5)*p.CacheWrite5 +
		float64(w1)*p.CacheWrite1) / 1e6
}
