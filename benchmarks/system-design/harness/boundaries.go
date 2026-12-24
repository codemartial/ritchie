package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Boundaries are the parts of the business at one stage of a problem,
// decided before any run from the problem text. The judge maps files and
// storage onto the parts; the fitness functions check the pairs that must
// be separate. The rest of the section (what should stay together, what is
// open, tenants) is given to the judge for B.
type Boundaries struct {
	Text     string      // the stage's section, as given to the judge
	Parts    []string    // the parts, from the Parts table
	Separate [][2]string // pairs that must be separate
}

var boundaryRow = regexp.MustCompile(`(?m)^\|([^|\n]*)\|([^|\n]*)\|`)

// boundaries reads boundaries/<problem>.md for stage k: the "### Parts"
// table (| part | covers |) and the "### Must be separate" table
// (| part | part | forced by |), whose parts must be in the Parts table.
func boundaries(root, problem string, k int) (*Boundaries, error) {
	b, err := os.ReadFile(filepath.Join(root, "boundaries", problem+".md"))
	if err != nil {
		return nil, err
	}
	head := fmt.Sprintf("## %s S%d\n", problem, k)
	s := string(b)
	i := strings.Index(s, head)
	if i < 0 {
		return nil, fmt.Errorf("%s: no section %q", problem, strings.TrimSpace(head))
	}
	sec := s[i:]
	if j := strings.Index(sec[len(head):], "\n## "); j >= 0 {
		sec = sec[:len(head)+j]
	}
	bd := &Boundaries{Text: strings.TrimSpace(sec)}
	rows := func(sub string, h string) [][]string {
		var out [][]string
		for _, m := range boundaryRow.FindAllStringSubmatch(section(sub, h), -1) {
			a, c := name(m[1]), name(m[2])
			if a == "" || a == "Part" || strings.HasPrefix(a, "---") {
				continue
			}
			out = append(out, []string{a, c})
		}
		return out
	}
	for _, r := range rows(sec, "### Parts") {
		bd.Parts = append(bd.Parts, r[0])
	}
	if len(bd.Parts) == 0 {
		return nil, fmt.Errorf("%s S%d: no parts", problem, k)
	}
	for _, r := range rows(sec, "### Must be separate") {
		for _, p := range r {
			if !contains(bd.Parts, p) {
				return nil, fmt.Errorf("%s S%d: %q is not in the parts", problem, k, p)
			}
		}
		bd.Separate = append(bd.Separate, [2]string{r[0], r[1]})
	}
	return bd, nil
}

// name trims a table cell and the (new) or (changed) mark after a part.
func name(cell string) string {
	cell = strings.TrimSpace(cell)
	for _, mark := range []string{"(new)", "(changed)"} {
		cell = strings.TrimSpace(strings.TrimSuffix(cell, mark))
	}
	return cell
}

// section returns the text under a ### heading, up to the next heading.
func section(s, head string) string {
	i := strings.Index(s, head)
	if i < 0 {
		return ""
	}
	rest := s[i+len(head):]
	if j := strings.Index(rest, "\n#"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// separate reports whether two parts must be separate.
func (b *Boundaries) separate(x, y string) bool {
	for _, p := range b.Separate {
		if p[0] == x && p[1] == y || p[0] == y && p[1] == x {
			return true
		}
	}
	return false
}

// anySeparate reports whether some part of xs and some part of ys must be
// separate, and names the first such pair.
func (b *Boundaries) anySeparate(xs, ys []string) (string, string, bool) {
	for _, x := range xs {
		for _, y := range ys {
			if x != y && b.separate(x, y) {
				return x, y, true
			}
		}
	}
	return "", "", false
}
