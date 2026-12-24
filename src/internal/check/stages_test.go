package check

import (
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/testsrc"
)

var AfterPhaseA func(*Program) ([]diagnostics.Record, error)

// check runs the source check, phase A, and the check after it, and returns the diagnostics of the first to report.
func check(files []testsrc.File) []diagnostics.Record { return checkWith(files, Options{}) }

// checkWith runs the checks of check under the given options.
func checkWith(files []testsrc.File, opts Options) []diagnostics.Record {
	trees, diags := testsrc.Parse(files)
	if len(diags) > 0 {
		return diags
	}
	p, ds, err := Check(trees, opts)
	if err != nil {
		return append(ds, diagnostics.Record{Reason: "internal", Message: err.Error()})
	}
	if len(ds) > 0 {
		return ds
	}
	ds, err = AfterPhaseA(p)
	if err != nil {
		return append(ds, diagnostics.Record{Reason: "internal", Message: err.Error()})
	}
	return ds
}

// checkKernel parses and checks a kernel program in silent mode and returns its diagnostics.
func checkKernel(files []testsrc.File) ([]diagnostics.Record, error) {
	trees, diags := testsrc.Parse(files)
	if len(diags) > 0 {
		return diags, nil
	}
	p, ds, err := CheckKernel(trees, Options{})
	if err != nil {
		return ds, err
	}
	return append(ds, p.Flights()...), nil
}
