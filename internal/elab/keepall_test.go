package elab

import (
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
)

// keepAll is o with every diagnostic of the run appended to made, the
// repeated ones that Kernel.Diagnostics leaves out too.
func keepAll(o sim.Options, made *[]diag.Diagnostic) sim.Options {
	o.Reported = func(d diag.Diagnostic) { *made = append(*made, d) }
	return o
}
