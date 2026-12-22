package cli

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/export"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

func init() { lookup("formal").Run = runFormal }

// The folders of what check --formal keeps, below the project root.
const (
	proofDir   = ".gohard/proofs"
	witnessDir = ".gohard/traces"
)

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
}

func newFormal(inv *Invocation, r *diag.Report, in simInput) (
	formal, bool,
) {
	s, ok := newSynthesis(inv, r, in)
	s.properties = true
	return formal{s}, ok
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

// texts returns the line index of the files as synthesis sees them.
// Stripping keeps every line where it was.
func (f formal) texts(d *rtl.Design) rtl.Texts {
	known := map[span.FileID]*span.Index{}
	return func(id span.FileID) *span.Index {
		x, ok := known[id]
		if !ok {
			if t := f.text(d.FilePath(id)); t != nil {
				x = span.NewIndex(t)
			}
			known[id] = x
		}
		return x
	}
}

func (f formal) model() model.Options {
	c := f.in.cfg.Formal
	o := model.Options{KeepInit: c.InitialValues == "declared"}
	switch c.Reset {
	case "once":
		o.Reset = model.ResetOnce
	case "free":
		o.Reset = model.ResetFree
	}
	return o
}

func (f formal) export(r *diag.Report, top string) []byte {
	d := f.run(r, top)
	if d == nil || blocked(r.Diagnostics) {
		return nil
	}
	m, err := model.Build(d, d.Top, f.model())
	var out []byte
	name := f.inv.String("format")
	if err == nil {
		i := slices.IndexFunc(formalFormats,
			func(x formalFormat) bool { return x.Name == name })
		out, err = formalFormats[i].Write(m,
			export.Options{Texts: f.texts(d)})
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
	l, ok := prove.Place(d, srcs, f.texts(d))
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
	f, ok := newFormal(inv, r, in)
	if !ok {
		return
	}
	found := 0
	tops := f.pick(r)
	for _, t := range tops {
		found += f.check(r, t)
	}
	if len(tops) > 0 && found == 0 && !blocked(r.Diagnostics) {
		r.Diagnostics = append(r.Diagnostics, newUsage(
			"--formal found no assertion or PSL directive in "+
				strings.Join(tops, ", ")))
	}
}

// decide runs the engines on one top. The design is nil after an error.
func (f formal) decide(r *diag.Report, top string) (*rtl.Design,
	*prove.Result,
) {
	d := f.run(r, top)
	if d == nil || blocked(r.Diagnostics) {
		return nil, nil
	}
	c := f.in.cfg.Formal
	inv := f.inv
	res, err := prove.Run(d, prove.Options{Model: f.model(),
		Depth: int(c.Depth), Budget: c.StepBudget, Jobs: inv.Env.Jobs,
		Limit: inv.Jobs,
		Stop:  func() bool { return inv.Ctx.Err() != nil },
		Known: func(name string) []byte {
			data, err := inv.Env.FS.ReadFile(f.path(proofDir, top, name,
				".proof"))
			if err != nil {
				return nil
			}
			return data
		}})
	if err != nil {
		r.Diagnostics = append(r.Diagnostics,
			diag.New(diag.FormalInternal, top, err.Error()))
		return nil, nil
	}
	return d, res
}

// fileName is the name of the file about a property of a top. A name
// that had to change gets a hash, so that no two are the same.
func (f formal) fileName(top, prop, ext string) string {
	name := strings.TrimPrefix(strings.ToLower(top), "work.") + "-" +
		prop
	clean := strings.Map(func(c rune) rune {
		if c < 0x80 && (c == '-' || c == '_' || c == '.' ||
			'0' <= c && c <= '9' || 'a' <= c && c <= 'z') {
			return c
		}
		return '_'
	}, name)
	if clean != name || len(name) > 100 {
		clean = fmt.Sprintf("%.100s-%x", clean,
			sha256.Sum256([]byte(name)))
		clean = clean[:len(clean)-56]
	}
	return clean + ext
}

func (f formal) path(dir, top, prop, ext string) string {
	return filepath.Join(f.in.root, filepath.FromSlash(dir),
		f.fileName(top, prop, ext))
}

func (f formal) write(r *diag.Report, dir, top, prop, ext string,
	data []byte,
) {
	if err := trace.WriteFile(f.inv.Env.FS, f.path(dir, top, prop, ext),
		data); err != nil {
		r.Diagnostics = append(r.Diagnostics, diag.New(
			diag.CLIOutputFailed, dir+"/"+f.fileName(top, prop, ext),
			errReason(err)))
	}
}

// check decides one top and returns the number of its properties.
func (f formal) check(r *diag.Report, top string) int {
	d, res := f.decide(r, top)
	if res == nil {
		return 0
	}
	count := map[prove.Status]int{}
	var ds []diag.Diagnostic
	for i := range res.Props {
		p := &res.Props[i]
		count[p.Status]++
		if p.Proof != nil {
			f.write(r, proofDir, top, p.Name, ".proof", p.Proof)
		}
		if p.Live != nil {
			f.write(r, proofDir, top, p.Name+prove.LiveSuffix, ".proof",
				p.Live)
		}
		if x, ok := f.report(r, d, res, p, top); ok {
			f.place(&x, d, p.Srcs)
			ds = append(ds, x)
		}
	}
	slices.SortStableFunc(ds, func(a, b diag.Diagnostic) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col))
	})
	r.Diagnostics = append(r.Diagnostics, ds...)
	var parts []string
	for s := prove.Proved; s <= prove.Covered; s++ {
		if count[s] > 0 {
			parts = append(parts, strconv.Itoa(count[s])+" "+s.String())
		}
	}
	if n := count[prove.Unknown]; n > 0 {
		parts = append(parts, strconv.Itoa(n)+" unknown")
	}
	if len(parts) > 0 {
		f.inv.Logf("formal %s: %s", top, strings.Join(parts, ", "))
	}
	return len(res.Props)
}

// report returns the diagnostic of a property, if it has one, and
// writes and confirms its run.
func (f formal) report(r *diag.Report, d *rtl.Design,
	res *prove.Result, p *prove.Property, top string,
) (diag.Diagnostic, bool) {
	switch p.Status {
	case prove.Unknown:
		why := p.Reason
		if !p.Missing && p.Safe > 0 {
			why += "; it does not happen in the first " +
				strconv.Itoa(p.Safe) + " steps"
		}
		return diag.New(diag.FormalUnknown, p.Name, why), true
	case prove.Unreachable:
		f.reached(r, d, p, "")
		return diag.New(diag.FormalCoverUnreachable, p.Name), true
	case prove.Proved:
		return diag.Diagnostic{}, false
	}
	w, c, err := f.replay(d, res, p)
	if err != nil {
		return diag.New(diag.FormalInternal, top, err.Error()), true
	}
	f.write(r, witnessDir, top, p.Name, ".trace", trace.Encode(w.Trace))
	name := witnessDir + "/" + f.fileName(top, p.Name, ".trace")
	if !c.OK && !c.Excused {
		return diag.New(diag.FormalReplayMismatch, p.Name, name, c.Why),
			true
	}
	if p.Cover {
		f.reached(r, d, p, name)
		return diag.Diagnostic{}, false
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
	x := diag.New(diag.FormalRefuted, p.Name, when, name)
	if p.Assumed {
		x.Message += "; an instance assumes this of its inputs"
	}
	if !c.OK {
		x.Message += "; a simulation does not show it: " + c.Why
		if len(w.Hidden) > 0 {
			x.Message += "; it cannot set " + w.Hidden[0]
		}
	}
	return x, true
}

// reached says in the report of a simulation in the same run what is
// known about a cover directive that it missed (#96): the trace name
// hits it, or nothing does.
func (f formal) reached(r *diag.Report, d *rtl.Design,
	p *prove.Property, name string,
) {
	at, ok := prove.Place(d, p.Srcs, f.texts(d))
	if !ok {
		return
	}
	r.Diagnostics = slices.DeleteFunc(r.Diagnostics,
		func(x diag.Diagnostic) bool {
			return name == "" && missed(x, at)
		})
	for i, x := range r.Diagnostics {
		if missed(x, at) {
			x.Severity = diag.Hint
			x.Message += "; the trace " + name + " hits it"
			r.Diagnostics[i] = x
		}
	}
}

func missed(x diag.Diagnostic, at rtl.SrcLoc) bool {
	return x.Code == diag.SimCoverMiss && x.Path == at.Path &&
		x.Line == at.Line
}

// replay makes the trace of a run and repeats it in the simulator.
func (f formal) replay(d *rtl.Design, res *prove.Result,
	p *prove.Property,
) (*prove.Witness, *prove.Confirmation, error) {
	job := fmt.Sprintf("%x", sha256.Sum256([]byte("gohard-formal 1\n"+
		proof.ModelHash(res.Bits.Graph)+"\n"+p.Name+"\n")))
	w, err := res.Witness(p, job, f.texts(d))
	if err != nil {
		return nil, nil, err
	}
	c, err := res.Confirm(p, w, simrun.Options{Result: f.res,
		Sim: f.in.cfg.Simulation, Generics: f.generics,
		Env: simrun.Env{ToolVersion: Version, Root: f.in.root,
			FS: f.inv.Env.FS},
		Cancelled: func() bool { return f.inv.Ctx.Err() != nil },
	}, f.texts(d))
	return w, c, err
}

// genTests writes a trace for each cover directive that can be hit to
// the folder --out: `gohard check --sim --tb TOP --replay TRACE` hits it
// again.
func (f formal) genTests(r *diag.Report, top string) {
	d, res := f.decide(r, top)
	if res == nil {
		return
	}
	dir := f.inv.String("out")
	for i := range res.Props {
		p := &res.Props[i]
		if !p.Cover {
			continue
		}
		if p.Status != prove.Covered {
			x, _ := f.report(r, d, res, p, top)
			f.place(&x, d, p.Srcs)
			r.Diagnostics = append(r.Diagnostics, x)
			continue
		}
		w, c, err := f.replay(d, res, p)
		if err != nil {
			r.Diagnostics = append(r.Diagnostics,
				diag.New(diag.FormalInternal, top, err.Error()))
			return
		}
		file := f.fileName(top, p.Name, ".trace")
		if !c.OK {
			x := diag.New(diag.FormalReplayMismatch, p.Name, file, c.Why)
			if c.Excused {
				x = diag.New(diag.FormalUnknown, p.Name,
					"a simulation does not repeat the run found: "+c.Why)
			}
			f.place(&x, d, p.Srcs)
			r.Diagnostics = append(r.Diagnostics, x)
			continue
		}
		name := filepath.Join(dir, file)
		if err := trace.WriteFile(f.inv.Env.FS, name,
			trace.Encode(w.Trace)); err != nil {
			r.Diagnostics = append(r.Diagnostics, diag.New(
				diag.CLIOutputFailed, filepath.ToSlash(name),
				errReason(err)))
			return
		}
		f.inv.Logf("wrote %s: gohard check --sim --tb %s --replay %[1]s",
			filepath.ToSlash(name), w.Trace.Header.Testbench)
	}
}
