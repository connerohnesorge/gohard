// Package check runs the proofs of a design for `gohard check --formal`
// and the editor (#85, #96): what is reported of each property, and the
// certificates and traces that are kept. It writes nothing itself.
package check

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/target"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// The folders of what is kept, below the project root.
const (
	ProofDir   = ".gohard/proofs"
	WitnessDir = ".gohard/traces"
)

// Options configures a check of the design D of the unit Top.
type Options struct {
	D      *rtl.Design
	Top    string
	Config config.Config
	// Text returns the text that D was made from.
	Text func(path string) []byte
	// Sim has the design, its generics and its world for the runs that
	// are repeated.
	Sim simrun.Options
	// Kept returns the kept file of that name below the root, nil if
	// there is none.
	Kept func(name string) []byte
	Jobs env.Jobs
	// Limit is the number of jobs at once.
	Limit int
	Stop  func() bool
	// Depth and Budget, if not 0, are used in place of the
	// configuration's.
	Depth  int
	Budget int64
	// Only, if set, selects the properties to look at.
	Only func(p *prove.Property, at rtl.SrcLoc) bool
}

// Texts returns the line index of the files of D. Several jobs may use
// it at once.
func Texts(d *rtl.Design, text func(path string) []byte) rtl.Texts {
	known := make([]*span.Index, len(d.Files)+1)
	for i, f := range d.Files {
		if t := text(f.Path); t != nil {
			known[i+1] = span.NewIndex(t)
		}
	}
	return func(id span.FileID) *span.Index {
		if int(id) >= len(known) {
			return nil
		}
		return known[id]
	}
}

// Model returns the options of a model of the unit top under a
// configuration, and what they say of declared initial values.
func Model(cfg config.Config, top string) (o model.Options,
	rule string,
) {
	o.KeepInit, o.FreeLatches, rule = initialValues(cfg, top)
	o.FreeImplied = o.FreeLatches
	switch cfg.Formal.Reset {
	case "once":
		o.Reset = model.ResetOnce
	case "free":
		o.Reset = model.ResetFree
	}
	return o, rule
}

// initialValues decides whether a proof may rely on the initial values
// that the declarations of top give (docs/semantics.md, Q3): what
// formal.initial_values says or, by default, whether the targets load
// them. Those with this top count, or else all: the unit may be a part
// of any. Only iCE40 parts are known to do it. Their registers power up
// at 0 and the mapper inverts one that starts at 1; a latch is a LUT and
// cannot be loaded (docs/techmap.md, synth/init-ignored). Of the front
// ends of gohard impl, GHDL drops the value of a signal that only its
// type gives, so on a target only written values count.
func initialValues(cfg config.Config, top string) (keep, real bool,
	rule string,
) {
	const key = " (formal.initial_values)"
	switch cfg.Formal.InitialValues {
	case "declared":
		return true, false, "used" + key
	case "free":
		return false, false, "free" + key
	}
	ts := slices.DeleteFunc(slices.Clone(cfg.Targets),
		func(t config.Target) bool { return !sameUnit(t.Top, top) })
	if len(ts) == 0 {
		ts = cfg.Targets
	}
	if len(ts) == 0 {
		return false, false, "free (no target is configured)"
	}
	var names []string
	for _, t := range ts {
		p, _, err := target.Resolve(t)
		if err != nil {
			return false, false, "free (the part of target " + t.Name +
				" is not known)"
		}
		if p.Family != parts.ICE40 {
			return false, false, "free (target " + t.Name +
				" is not known to load them)"
		}
		names = append(names, t.Name)
	}
	what := "target "
	if len(names) > 1 {
		what = "targets "
	}
	return true, true, "used where they are written, but for latches " +
		"(iCE40 " + what + strings.Join(names, ", ") + ")"
}

// sameUnit compares two unit names, of which either may lack the
// library.
func sameUnit(a, b string) bool {
	la, na, oka := strings.Cut(a, ".")
	lb, nb, okb := strings.Cut(b, ".")
	if !oka {
		la, na = "", la
	}
	if !okb {
		lb, nb = "", lb
	}
	return strings.EqualFold(na, nb) &&
		(la == "" || lb == "" || strings.EqualFold(la, lb))
}

// File is a file to be kept. The name is a slash path below the root.
type File struct {
	Name string
	Data []byte
}

// Finding is what is known of one property.
type Finding struct {
	*prove.Property
	At     rtl.SrcLoc
	Placed bool // At is known
	// Trace is the name of the kept trace of a violation or hit, and
	// Witness the trace. Confirmed: the simulator repeats it.
	Trace     string
	Witness   *prove.Witness
	Confirmed bool
	// Replayed is the trace of that simulation, nil if there is none,
	// and When the time of the violation or hit in it.
	Replayed *trace.Trace
	When     trace.Time
	// Diagnostic is nil for a property that is as it should be.
	Diagnostic *diag.Diagnostic
}

// MayEnd says what Report.Ends means for the proofs.
const MayEnd = "the assumptions may contradict each other after some " +
	"steps; a proof covers the steps before"

// Report is the result of a check.
type Report struct {
	Findings []Finding // in the order of the design
	Files    []File
	// Summary counts the outcomes: "1 proved, 2 refuted".
	Summary string
	// Initial says whether the proofs relied on declared initial values
	// and why: "free (no target is configured)".
	Initial string
	// Ends: it is not known whether the assumptions let a run go on for
	// ever (prove.Result).
	Ends bool
}

// Diagnostics returns the diagnostics in the order of the source.
func (r *Report) Diagnostics() []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, f := range r.Findings {
		if f.Diagnostic != nil {
			out = append(out, *f.Diagnostic)
		}
	}
	slices.SortStableFunc(out, func(a, b diag.Diagnostic) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
	})
	return out
}

func (o Options) only(p *prove.Property, texts rtl.Texts) bool {
	if o.Only == nil {
		return true
	}
	at, ok := prove.Place(o.D, p.Srcs, texts)
	return ok && o.Only(p, at)
}

// Run checks every property. The error is one of the engines.
func Run(o Options) (*Report, error) {
	r, err := Start(o)
	if err != nil {
		return nil, err
	}
	errs := make([]error, r.Len())
	jobs := o.Jobs
	if jobs == nil {
		jobs = env.Sequential{}
	}
	jobs.Run(o.Limit, r.Len(), func(i int) { errs[i] = r.Decide(i) })
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return r.Report()
}

// Running is a check that goes on one property at a time.
type Running struct {
	*prove.Running
	o     Options
	texts rtl.Texts
	rule  string // Report.Initial
}

// Start begins a check. Then come the steps of prove.Running and Report.
func Start(o Options) (*Running, error) {
	c := o.Config.Formal
	mo, rule := Model(o.Config, o.Top)
	po := prove.Options{Model: mo, Depth: int(c.Depth),
		Budget: c.StepBudget, Stop: o.Stop}
	if o.Depth > 0 {
		po.Depth = o.Depth
	}
	if o.Budget > 0 {
		po.Budget = o.Budget
	}
	if o.Kept != nil {
		po.Known = func(name string) []byte {
			return o.Kept(ProofDir + "/" + FileName(o.Top, name, ".proof"))
		}
	}
	texts := Texts(o.D, o.Text)
	if o.Only != nil {
		po.Only = func(p *prove.Property) bool {
			return o.only(p, texts)
		}
	}
	r, err := prove.Start(o.D, po)
	if err != nil {
		return nil, err
	}
	return &Running{r, o, texts, rule}, nil
}

// Report repeats the runs that were found in the simulator and returns
// what there is to say.
func (r *Running) Report() (*Report, error) {
	res := r.Result()
	out := &Report{Initial: r.rule,
		Ends: res.Model != nil && !res.Endless}
	count := map[prove.Status]int{}
	for i := range res.Props {
		p := &res.Props[i]
		if !r.o.only(p, r.texts) {
			continue
		}
		count[p.Status]++
		f := Finding{Property: p}
		f.At, f.Placed = prove.Place(r.o.D, p.Srcs, r.texts)
		if err := r.finding(res, &f, out); err != nil {
			return nil, err
		}
		if x := f.Diagnostic; x != nil && f.Placed {
			x.Path, x.Line, x.Col = f.At.Path, f.At.Line, f.At.Col
			x.EndLine, x.EndCol = f.At.EndLine, f.At.EndCol
		}
		out.Findings = append(out.Findings, f)
	}
	var parts []string
	for _, s := range []prove.Status{prove.Proved, prove.Refuted,
		prove.Unreachable, prove.Covered, prove.Unknown} {
		if count[s] > 0 {
			parts = append(parts, strconv.Itoa(count[s])+" "+s.String())
		}
	}
	out.Summary = strings.Join(parts, ", ")
	return out, nil
}

func (r *Running) finding(res *prove.Result, f *Finding,
	out *Report,
) error {
	p, top := f.Property, r.o.Top
	keep := func(dir, name, ext string, data []byte) string {
		x := File{dir + "/" + FileName(top, name, ext), data}
		out.Files = append(out.Files, x)
		return x.Name
	}
	say := func(c diag.Code, args ...string) *diag.Diagnostic {
		x := diag.New(c, args...)
		f.Diagnostic = &x
		return f.Diagnostic
	}
	if p.Proof != nil {
		keep(ProofDir, p.Name, ".proof", p.Proof)
	}
	if p.Live != nil {
		keep(ProofDir, p.Name+prove.LiveSuffix, ".proof", p.Live)
	}
	switch p.Status {
	case prove.Unknown:
		why := p.Reason
		if !p.Missing && p.Safe > 0 {
			why += "; it does not happen in the first " +
				strconv.Itoa(p.Safe) + " steps"
		}
		say(diag.FormalUnknown, p.Name, why)
		return nil
	case prove.Unreachable:
		say(diag.FormalCoverUnreachable, p.Name)
		return nil
	case prove.Proved:
		return nil
	}
	job := fmt.Sprintf("%x", sha256.Sum256([]byte("gohard-formal 1\n"+
		proof.ModelHash(res.Bits.Graph)+"\n"+p.Name+"\n")))
	w, err := res.Witness(p, job, r.texts)
	if err != nil {
		return err
	}
	c, err := res.Confirm(p, w, r.o.Sim, r.texts)
	if err != nil {
		return err
	}
	f.Witness, f.Confirmed, f.Replayed = w, c.OK, c.Outcome.Trace
	f.When = c.At
	f.Trace = keep(WitnessDir, p.Name, ".trace", trace.Encode(w.Trace))
	if !c.OK && !c.Excused {
		say(diag.FormalReplayMismatch, p.Name, f.Trace, c.Why)
		return nil
	}
	if p.Cover {
		return nil
	}
	when := "in " + res.Step(p.Trace.Steps()-1)
	if p.Loop >= 0 {
		when = "on a run that repeats from " + res.Step(p.Loop) +
			" for ever"
	}
	if p.Message != "" && !(p.PSL &&
		strings.HasPrefix(p.Message, "assertion ")) {
		when += ": " + strconv.Quote(p.Message)
	}
	x := say(diag.FormalRefuted, p.Name, when, f.Trace)
	if p.Assumed {
		x.Message += "; an instance assumes this of its inputs"
	}
	if !c.OK {
		x.Message += "; a simulation does not show it: " + c.Why
		if len(w.Hidden) > 0 {
			x.Message += "; it cannot set " + w.Hidden[0]
		}
	}
	return nil
}

// FileName is the name of the file about a property of a top. A name
// that had to change gets a hash, so that no two are the same.
func FileName(top, prop, ext string) string {
	name := strings.TrimPrefix(strings.ToLower(top), "work.") + "-" + prop
	clean := strings.Map(func(c rune) rune {
		if c < 0x80 && (c == '-' || c == '_' || c == '.' ||
			'0' <= c && c <= '9' || 'a' <= c && c <= 'z') {
			return c
		}
		return '_'
	}, name)
	if clean != name || len(name) > 100 {
		sum := sha256.Sum256([]byte(name))
		clean = fmt.Sprintf("%.100s-%x", clean, sum[:4])
	}
	return clean + ext
}

// Path returns the place of a kept file.
func Path(root, name string) string {
	return filepath.Join(root, filepath.FromSlash(name))
}
