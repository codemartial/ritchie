// Package lower rewrites a checked source program into a kernel program by the rules of
// RITCHIE-MIN.md: phase A applies every rewrite but the handler lowering and leaves
// block handlers, raise-set inference runs over that program, and phase B lowers the
// handlers to outcome matches.
package lower

import (
	"fmt"

	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/syntax"
)

// Lowered is a checked source program after both phases of the lowering, with what the lowering reports.
type Lowered struct {
	Limits  []diagnostics.Record
	Diags   []diagnostics.Record
	options check.Options
	kernel  []*syntax.File
	err     error

	sequential bool
}

// Run lowers a checked source program under the schedule of the build.
func Run(p *check.Program, sequential bool) *Lowered {
	out := &Lowered{options: p.Options, sequential: sequential}
	out.kernel, out.Limits, out.Diags, out.err = run(p, sequential)
	return out
}

// Check types the lowered program in silent mode and returns it with its types and raise sets.
func (l *Lowered) Check() (*check.Program, []diagnostics.Record, error) {
	if l.err != nil {
		return nil, nil, l.err
	}
	if len(l.Diags) > 0 {
		return nil, l.Diags, nil
	}
	if len(l.Limits) > 0 {
		return nil, nil, internal("the lowering met a construct that the limits pass did not reject", l.Limits)
	}
	out, diags, err := check.CheckKernel(l.kernel, l.options)
	if err != nil {
		return nil, nil, err
	}
	out.Modes = out.Ownership()
	if !l.sequential {
		out.Ahead = out.RunAhead()
	}
	return out, append(diags, out.Flights()...), nil
}

// Lower lowers a checked source program and checks the result.
func Lower(p *check.Program, sequential bool) (*check.Program, []diagnostics.Record, error) {
	return Run(p, sequential).Check()
}

// run applies both phases and returns the kernel files or the diagnostics that prevent them.
func run(p *check.Program, sequential bool) (kernel []*syntax.File, limits, diags []diagnostics.Record, err error) {
	a := &lowerer{p: p, routines: map[syntax.Expr]bool{}, inline: map[*syntax.Handled]bool{}, whole: map[syntax.Expr]bool{}}
	var files []*syntax.File
	for _, f := range p.Files {
		files = append(files, a.file(f))
	}
	if len(a.diags) > 0 {
		if len(p.Unread) > 0 {
			return nil, nil, p.Unread, nil
		}
		diagnostics.Sort(a.diags)
		return nil, a.diags, nil, nil
	}
	pA, diags, err := check.CheckKernel(files, p.Options)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w, which is the program after phase A", err)
	}
	if len(diags) > 0 {
		return nil, nil, diags, nil
	}
	if len(p.Unread) > 0 {
		return nil, nil, p.Unread, nil
	}
	b := &outcomes{p: pA, fl: newFlights(pA, sequential, a.inline)}
	for _, f := range pA.Files {
		kernel = append(kernel, b.file(f))
	}
	if len(b.diags) > 0 {
		diagnostics.Sort(b.diags)
		return nil, b.diags, nil, nil
	}
	return kernel, nil, nil, nil
}

// internal is the error of a lowered program that a later stage rejects.
func internal(what string, diags []diagnostics.Record) error {
	var parts []string
	for _, d := range diags {
		parts = append(parts, fmt.Sprintf("%s at %s:%d:%d: %s", d.Reason, d.Path, d.Span.Start.Line, d.Span.Start.Column, d.Message))
	}
	return fmt.Errorf("internal error: %s: %v", what, parts)
}

// unsupported reports a form that parses but has no rule yet, at its origin and with its construct's name.
func unsupported(diags *[]diagnostics.Record, n syntax.Node) {
	o := n.Where()
	*diags = append(*diags, o.File.Record(diagnostics.UnsupportedSyntax, o.Start, o.End, fmt.Sprintf("%s is not supported", o.Construct)))
}
