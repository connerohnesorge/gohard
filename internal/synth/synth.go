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
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/span"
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
	// Text returns the text of a file as it is on disk, for its hash in
	// the IR; nil: as analyzed, which Strip may have changed.
	Text func(path string) []byte
	// Properties also lowers assertions and PSL directives, to property
	// cells and the registers that watch them (property.go).
	Properties bool
	// Antecedents adds a cover of the left side of each implication to
	// them (rtl.AntecedentSuffix).
	Antecedents bool
	// Checks adds the properties that decide the findings of #103
	// (checks.go), and keeps the design if its only errors are
	// combinational loops. It needs Properties.
	Checks bool

	plain bool // leaves out package infer's Run, for tests
}

// DefaultSteps is the step budget of an elaboration.
const DefaultSteps = 20_000_000

// maxFlat bounds the nets and cells of the flat design the loop check
// looks at.
const maxFlat = 20_000_000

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
	for i := range ds {
		ds[i] = translate(ds[i], o)
	}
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
		diags: ds, consts: map[constKey]constant{},
		typeIDs:  map[*sema.Type]int{},
		attrs:    map[*sema.Decl][]attrSpec{},
		attrRead: map[*sema.Unit]bool{}, codes: map[string]string{},
		enums: map[string]*sema.Type{}, generics: map[string]bool{}}
	for _, p := range ed.Procs {
		d.procs[p.Inst] = append(d.procs[p.Inst], p)
	}
	if e := ed.Top.Entity; ed.Top.Arch == nil || ed.Top.Arch.Opaque {
		// A black box below the top is fine, but there is nothing to
		// make of this one.
		g := diag.New(diag.SynthUnsupported, "an entity "+
			"without an architecture that can be read")
		d.reportSpan(g, e.File, e.Span)
		return nil, d.diags
	}
	u := d.module(ed.Top)
	if u.failed || hasError(d.diags) {
		return nil, d.diags
	}
	d.out.Top = u.mod.Name
	if d.flat(d.out.Top); d.stop || d.shorted ||
		d.looped && !o.Checks {
		return nil, d.diags
	}
	if !o.plain {
		d.infer()
	}
	if o.Checks {
		d.machines()
	}
	return d.out, d.diags
}

func stepLimit(n int64) string {
	return strconv.FormatInt(n, 10) + " steps (synth.step_budget)"
}

// translate words a finding of the simulator's elaboration for
// synthesis.
func translate(g diag.Diagnostic, o Options) diag.Diagnostic {
	var n diag.Diagnostic
	switch g.Code {
	case diag.SimUnknownTestbench:
		n = diag.New(diag.CLIUsage, "no entity or configuration "+o.Top)
	case diag.SimBudgetExceeded:
		n = diag.New(diag.SynthBudgetExceeded, stepLimit(o.StepBudget))
	case diag.SimRuntimeError:
		m := strings.TrimSuffix(g.Message, " at 0 fs")
		m = strings.Replace(m, " of the testbench ", " of ", 1)
		n = diag.New(diag.SynthUnsupported, m)
	default:
		return g
	}
	g.Code, g.Severity, g.Message = n.Code, n.Severity, n.Message
	return g
}

func hasError(ds []diag.Diagnostic) bool {
	for _, g := range ds {
		if g.Severity == diag.Error {
			return true
		}
	}
	return false
}
