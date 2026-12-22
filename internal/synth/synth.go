// Package synth lowers an analysed design to the RTL IR
// (internal/rtl, docs/rtl-ir.md): the synthesis elaboration of #75 and
// the registers, latches and memories of #77.
//
// The hierarchy, the generics and the port associations are the
// simulator's (internal/elab), and expressions are evaluated by the one
// evaluator (internal/sema over internal/eval) with signals as symbolic
// values: eval moves them around like any other value, and the
// operations on them become cells (ops.go, and ieee.go for the
// functions of std_logic_1164 and numeric_std). A process is executed
// once (exec.go); both sides of a decision that depends on a signal
// run, and what they assign meets in a multiplexer. An assignment under
// a clock edge makes a register, one that is missing on some path a
// latch, and an array that is only read and written word by word a
// memory (mem.go).
//
// Elaborate is a pure function of the analysis and the options. It
// charges one step budget, and what it cannot build is a synth/
// diagnostic at the source, never a panic.
package synth

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

type span2 = cst.Range

// Options configure Elaborate.
type Options struct {
	// Top names the top entity or configuration ("work.cpu").
	Top string
	// StepBudget bounds the evaluation steps (0: DefaultSteps).
	StepBudget int64
	// BlackBoxes are the entities ("lib.ent" or "ent", lower case) that
	// stay instances without a body.
	BlackBoxes []string
	// Generics replace the defaults of the top's generics.
	Generics []hier.Override
	// Env is the world of the constants that read files or call std.env
	// functions.
	Env elab.InterpOptions
}

// DefaultSteps is the step budget of an elaboration.
const DefaultSteps = 200_000_000

func hashOf(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Elaborate returns the RTL IR of the design below o.Top. The design is
// nil if a diagnostic is an error.
func Elaborate(r *sema.Result, o Options) (*rtl.Design,
	[]diag.Diagnostic,
) {
	if o.StepBudget <= 0 {
		o.StepBudget = DefaultSteps
	}
	b := eval.NewBudget(o.StepBudget)
	ed, ds := elab.Elaborate(r, elab.Options{Top: o.Top, Budget: b,
		Env: o.Env.Env, Constants: &o.Env, Generics: o.Generics})
	if ed == nil || ed.Top == nil || hasError(ds) {
		return nil, ds
	}
	d := &design{o: o, d: ed, stmts: ed.Statements(), budget: b,
		out: &rtl.Design{}, units: map[string]*unit{},
		names: map[string]bool{}, keys: map[*hier.Instance]string{},
		files: map[*sema.File]span.FileID{}, types: map[string]string{},
		taken: map[string]bool{},
		procs: map[*hier.Instance][]*elab.Proc{},
		seen:  map[string]bool{}, latchName: map[string]string{},
		diags: ds, consts: map[constKey]constant{}}
	for _, p := range ed.Procs {
		d.procs[p.Inst] = append(d.procs[p.Inst], p)
	}
	u := d.module(ed.Top)
	if u.failed || hasError(d.diags) {
		return nil, d.diags
	}
	d.out.Top = u.mod.Name
	return d.out, d.diags
}

func hasError(ds []diag.Diagnostic) bool {
	for _, g := range ds {
		if g.Severity == diag.Error {
			return true
		}
	}
	return false
}
