// This file gives the tests of the checker the stages after the source check, which the
// checker package cannot import.
package check_test

import (
	"ritchie.dev/internal/check"
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/lower"
)

// init assigns the stages after the source check to the helper of the checker tests.
func init() {
	check.AfterPhaseA = func(p *check.Program) ([]diagnostics.Record, error) {
		l := lower.Run(p, false)
		if len(l.Limits) > 0 {
			return l.Diags, nil
		}
		_, ds, err := l.Check()
		return ds, err
	}
}
