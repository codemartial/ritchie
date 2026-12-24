// Package limits decides, right after the source check, whether the compiler
// implements every construct of a program, from the limits of the lowering and of the
// backend.
package limits

import (
	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/gen"
	"ritchie.dev/internal/lower"
)

// Check returns a limit.unsupported-syntax diagnostic at each construct that a later stage does not implement.
func Check(p *check.Program, lowered *lower.Lowered) []diagnostics.Record {
	if len(lowered.Limits) > 0 {
		return lowered.Limits
	}
	return gen.Limits(p)
}
