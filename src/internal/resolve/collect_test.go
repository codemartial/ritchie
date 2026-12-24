package resolve

import (
	"ritchie.dev/internal/diagnostics"
	"ritchie.dev/internal/testsrc"
)

// collect parses the files of a source set and collects them.
func collect(files []testsrc.File) []diagnostics.Record {
	trees, diags := testsrc.Parse(files)
	_, ds := Collect(trees, nil)
	return append(diags, ds...)
}
