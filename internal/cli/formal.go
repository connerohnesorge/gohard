package cli

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/export"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

func init() { lookup("formal").Run = runFormal }

// A formalFormat is a model format of `gohard formal export` (#93).
type formalFormat struct {
	Name  string
	Write func(*model.Model, export.Options) ([]byte, error)
}

var formalFormats = []formalFormat{
	{"aiger", func(m *model.Model, o export.Options) ([]byte, error) {
		return export.AIGER(m, false, o)
	}},
	{"btor2", export.BTOR2},
	{"smt2", export.SMT2},
}

func formalFormatNames() []string {
	var out []string
	for _, f := range formalFormats {
		out = append(out, f.Name)
	}
	return out
}

// runFormal is `gohard formal export|gen-tests [PATH...] --top NAME`: it
// checks the project like `gohard check` and then writes the model of
// the top's properties (#93), or a trace for each cover directive that
// can be hit (#96).
func runFormal(inv *Invocation) Result {
	sub := *inv
	sub.Command, sub.Args = lookup("check"), inv.Args[1:]
	sub.values = map[string][]string{}
	for _, f := range []string{"define", "strict"} {
		if v := inv.values[f]; len(v) > 0 {
			sub.values[f] = v
		}
	}
	gen := inv.Args[0] == "gen-tests"
	if gen && !inv.IsSet("out") {
		return inv.usage("gohard formal gen-tests needs --out FOLDER")
	}
	var text []byte
	sub.analyzed = func(r *diag.Report, in simInput) {
		f, ok := newFormal(inv, r, in)
		if !ok {
			return
		}
		tops := f.pick(r)
		if gen {
			for _, t := range tops {
				f.genTests(r, t)
			}
			return
		}
		if len(tops) > 1 {
			r.Diagnostics = append(r.Diagnostics, newUsage(
				"gohard formal export needs --top NAME (design tops: "+
					strings.Join(tops, ", ")+")"))
			return
		}
		if len(tops) == 1 {
			text = f.export(r, tops[0])
		}
	}
	res := runCheck(&sub)
	if text == nil || res.Report.Exit() != diag.ExitClean {
		return res
	}
	if !inv.IsSet("out") {
		if len(res.Report.Diagnostics) > 0 {
			inv.Logf("%s", strings.TrimSuffix(string(
				diag.RenderText(res.Report)), "\n"))
		}
		return Result{Stdout: text}
	}
	target := inv.String("out")
	if err := env.WriteAtomic(inv.Env.FS, target, text, 0); err != nil {
		return inv.Fail(diag.New(diag.CLIOutputFailed,
			filepath.ToSlash(target), errReason(err)))
	}
	return res
}

// formal is a project whose properties are looked at.
type formal struct {
	synthesis
	// closing and only are for closeCovers.
	closing bool
	only    func(p *prove.Property, at rtl.SrcLoc) bool
}

func newFormal(inv *Invocation, r *diag.Report, in simInput) (
	formal, bool,
) {
	s, ok := newSynthesis(inv, r, in)
	s.properties = true
	return formal{synthesis: s}, ok
}

// pick returns the --top unit or every design top.
func (f formal) pick(r *diag.Report) []string {
	if t := f.inv.String("top"); t != "" {
		return []string{t}
	}
	tops := f.tops()
	if len(tops) == 0 {
		// Nothing to check must not pass silently.
		r.Diagnostics = append(r.Diagnostics, newUsage(
			"no design top was found: an entity with ports that is no "+
				"testbench; name one with --top"))
	}
	return tops
}

func (f formal) export(r *diag.Report, top string) []byte {
	d := f.run(r, top)
	if d == nil || blocked(r.Diagnostics) {
		return nil
	}
	o, rule := check.Model(f.in.cfg, top, f.res)
	f.initial(top, rule)
	m, err := model.Build(d, d.Top, o)
	var out []byte
	name := f.inv.String("format")
	if err == nil {
		i := slices.IndexFunc(formalFormats,
			func(x formalFormat) bool { return x.Name == name })
		out, err = formalFormats[i].Write(m,
			export.Options{Texts: check.Texts(d, f.text)})
	}
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, diag.New(
			diag.FormalUnsupported, top, err.Error()))
		return nil
	}
	for _, n := range d.Modules {
		f.unchecked(r, d, n)
	}
	return out
}

// initial logs what a model takes declared initial values for.
func (f formal) initial(top, rule string) {
	f.inv.Logf("formal %s: declared initial values are %s", top, rule)
}

// unchecked reports the properties of the source that a model leaves
// out.
func (f formal) unchecked(r *diag.Report, d *rtl.Design,
	m *rtl.Module,
) {
	for _, n := range m.Notes {
		if n.Kind != rtl.NoteUnchecked {
			continue
		}
		why, _ := n.Attr(rtl.AttrSafety)
		x := diag.New(diag.FormalUnknown, prove.Name(n.Subject), why)
		f.place(&x, d, n.Srcs)
		r.Diagnostics = append(r.Diagnostics, x)
	}
}

func (f formal) place(x *diag.Diagnostic, d *rtl.Design,
	srcs []rtl.Span,
) {
	l, ok := prove.Place(d, srcs, check.Texts(d, f.text))
	if ok {
		x.Path, x.Line, x.Col = l.Path, l.Line, l.Col
		x.EndLine, x.EndCol = l.EndLine, l.EndCol
	}
}

func formalRequested(inv *Invocation) bool {
	return inv.Command.Name == "check" && inv.Bool("formal")
}

// checkFormal is check --formal: it decides the assertions and covers of
// the --top unit, or of every design top.
func checkFormal(inv *Invocation, r *diag.Report, in simInput) {
	if inv.IsSet("generic") &&
		(inv.IsSet("replay") || inv.IsSet("repro")) {
		return // refused by loadReplay
	}
	f, ok := newFormal(inv, r, in)
	if !ok {
		return
	}
	f.checks = inv.Bool("synth")
	found := 0
	tops := f.pick(r)
	for _, t := range tops {
		found += f.check(r, t)
	}
	if len(tops) > 0 && found == 0 && !f.checks && !blocked(r.Diagnostics) {
		r.Diagnostics = append(r.Diagnostics, newUsage(
			"--formal found no assertion or PSL directive in "+
				strings.Join(tops, ", ")))
	}
}

// coverBudget bounds the work for each cover that a simulation missed.
const coverBudget = 20_000_000

// closeCovers asks the engines about the covers that check --sim missed
// (#96), in the designs that can be synthesized. Where that gives no
// answer the report stays as it is.
func closeCovers(inv *Invocation, r *diag.Report, in simInput) {
	open := slices.ContainsFunc(r.Diagnostics,
		func(x diag.Diagnostic) bool { return x.Code == diag.SimCoverMiss })
	if !open || inv.IsSet("generic") {
		return
	}
	quiet := &diag.Report{}
	f, ok := newFormal(inv, quiet, in)
	if !ok {
		return
	}
	f.closing = true
	f.only = func(p *prove.Property, at rtl.SrcLoc) bool {
		return p.Cover && slices.ContainsFunc(r.Diagnostics,
			func(x diag.Diagnostic) bool { return missed(x, at) })
	}
	tops := f.tops()
	if t := inv.String("top"); t != "" {
		tops = []string{t}
	}
	for _, t := range tops {
		quiet.Diagnostics = nil
		out := f.decide(quiet, t)
		if out == nil {
			continue
		}
		f.keep(r, t, out)
		for _, x := range out.Findings {
			if x.Status == prove.Unreachable ||
				x.Status == prove.Covered && x.Diagnostic != nil {
				r.Diagnostics = append(r.Diagnostics, *x.Diagnostic)
			}
		}
	}
}

// decide checks one top; the report is nil after an error.
func (f formal) decide(r *diag.Report, top string) *check.Report {
	f.antecedents = true
	d, ds := f.elaborate(top)
	if d == nil || blocked(r.Diagnostics) || blocked(slices.DeleteFunc(
		slices.Clone(ds), func(x diag.Diagnostic) bool {
			// A proof may show that it is none.
			return f.checks && x.Code == diag.SynthCombLoop
		})) {
		f.add(r, d, ds)
		return nil
	}
	inv := f.inv
	stop := func() bool { return inv.Ctx.Err() != nil }
	budget := int64(0)
	if f.closing {
		budget = min(coverBudget, f.in.cfg.Formal.StepBudget)
	}
	out, err := check.Run(check.Options{D: d, Top: top,
		Only: f.only, Budget: budget, Checks: f.checks,
		Config: f.in.cfg, Text: f.text, Jobs: inv.Env.Jobs,
		Limit: inv.Jobs, Stop: stop,
		Sim: simrun.Options{Result: f.res, Sim: f.in.cfg.Simulation,
			Generics: f.generics, Env: simrun.Env{ToolVersion: Version,
				Root: f.in.root, FS: inv.Env.FS}, Cancelled: stop},
		Kept: func(name string) []byte {
			b, err := inv.Env.FS.ReadFile(check.Path(f.in.root, name))
			if err != nil {
				return nil
			}
			return b
		}})
	if err != nil {
		f.add(r, d, ds)
		r.Diagnostics = append(r.Diagnostics,
			diag.New(diag.FormalInternal, top, err.Error()))
		return out
	}
	if f.checks {
		ds = out.Synth(ds)
		if out.Checked != "" {
			inv.Logf("synth %s: %s", top, out.Checked)
		}
	}
	f.add(r, d, ds)
	if len(out.Findings) > 0 || out.Checked != "" {
		f.initial(top, out.Initial)
		if out.Resets != "" {
			f.inv.Logf("formal %s: resets: %s", top, out.Resets)
		}
		if out.Undecided != "" {
			f.inv.Logf("formal %s: %s", top, out.Undecided)
		}
	}
	return out
}

func (f formal) write(r *diag.Report, name, path string, data []byte,
) bool {
	err := trace.WriteFile(f.inv.Env.FS, path, data)
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, diag.New(
			diag.CLIOutputFailed, name, errReason(err)))
	}
	return err == nil
}

// keep writes the files of a check and answers the covers that a
// simulation missed.
func (f formal) keep(r *diag.Report, top string, out *check.Report) {
	for _, x := range out.Files {
		if !f.write(r, x.Name, check.Path(f.in.root, x.Name), x.Data) {
			break
		}
	}
	for _, x := range out.Findings {
		f.reached(r, x)
		if x.Trace == "" {
			// A run of an earlier design would mislead. There is mostly
			// none, so the error says nothing.
			_ = f.inv.Env.FS.Remove(check.Path(f.in.root,
				check.WitnessDir+"/"+check.FileName(top, x.Name,
					".trace")))
		}
	}
}

// check decides one top and returns the number of its properties.
func (f formal) check(r *diag.Report, top string) int {
	out := f.decide(r, top)
	if out == nil {
		return 0
	}
	f.keep(r, top, out)
	r.Diagnostics = append(r.Diagnostics, out.Diagnostics()...)
	if out.Summary != "" {
		f.inv.Logf("formal %s: %s", top, out.Summary)
	}
	return len(out.Findings)
}

// reached says in the report of a simulation in the same run what is
// known about a cover directive that it missed (#96): a trace hits it,
// or nothing does.
func (f formal) reached(r *diag.Report, p check.Finding) {
	if !p.Placed {
		return
	}
	if p.Status == prove.Unreachable {
		r.Diagnostics = slices.DeleteFunc(r.Diagnostics,
			func(x diag.Diagnostic) bool { return missed(x, p.At) })
	}
	if p.Status != prove.Covered || p.Diagnostic != nil {
		return
	}
	for i, x := range r.Diagnostics {
		if missed(x, p.At) {
			x.Severity = diag.Hint
			x.Message += "; the trace " + p.Trace + " hits it"
			r.Diagnostics[i] = x
		}
	}
}

func missed(x diag.Diagnostic, at rtl.SrcLoc) bool {
	return x.Code == diag.SimCoverMiss && x.Path == at.Path &&
		x.Line == at.Line
}

// genTests writes a trace for each cover directive that can be hit to
// the folder --out: `gohard check --sim --tb TOP --replay TRACE` hits it
// again.
func (f formal) genTests(r *diag.Report, top string) {
	out := f.decide(r, top)
	if out == nil {
		return
	}
	for _, p := range out.Findings {
		if !p.Cover {
			continue
		}
		if p.Diagnostic == nil && !p.Confirmed {
			x := diag.New(diag.FormalUnknown, p.Name,
				"a simulation does not repeat the run that hits it")
			if p.Placed {
				x.Path, x.Line, x.Col = p.At.Path, p.At.Line, p.At.Col
			}
			p.Diagnostic = &x
		}
		if p.Diagnostic != nil {
			r.Diagnostics = append(r.Diagnostics, *p.Diagnostic)
			continue
		}
		path := filepath.Join(f.inv.String("out"),
			check.FileName(top, p.Name, ".trace"))
		name := filepath.ToSlash(path)
		if !f.write(r, name, path, trace.Encode(p.Witness.Trace)) {
			return
		}
		f.inv.Logf("wrote %s: gohard check --sim --tb %s --replay %[1]s",
			name, p.Witness.Trace.Header.Testbench)
	}
}
