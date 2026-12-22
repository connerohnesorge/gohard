package cli

import (
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/workspace"
)

func init() { lookup("synth").Run = runSynth }

// A synthFormat is a netlist format of `gohard synth --format`.
type synthFormat struct {
	Name  string
	Write func(synthOutput) ([]byte, error)
}

// A synthOutput is what a format can write: the design and the line
// indexes and texts of its files.
type synthOutput struct {
	Design *rtl.Design
	Texts  rtl.Texts
	text   func(path string) []byte
}

// source returns the text of an origin, "" if it is not at hand.
func (o synthOutput) source(s rtl.Span) string {
	x := o.Texts(s.File)
	if x == nil || s.Start < 0 || s.End < s.Start || s.End > x.Len() {
		return ""
	}
	return string(o.text(o.Design.FilePath(s.File))[s.Start:s.End])
}

// place returns the path, line and column of an origin.
func (o synthOutput) place(s rtl.Span) string {
	x := o.Texts(s.File)
	if x == nil || s.Start < 0 || s.Start > x.Len() {
		return ""
	}
	l, c := x.LineCol(s.Start)
	return o.Design.FilePath(s.File) + ":" + strconv.Itoa(l) + ":" +
		strconv.Itoa(c)
}

// synthFormats are the netlist formats; the first is the default. An
// exporter registers here and needs nothing else (#92).
var synthFormats = []synthFormat{
	{"ir", func(o synthOutput) ([]byte, error) {
		return rtl.Encode(o.Design), nil
	}},
	{"report", func(o synthOutput) ([]byte, error) {
		r, err := infer.Collect(o.Design, o.source)
		if err != nil {
			return nil, err
		}
		return r.Format(o.place), nil
	}},
}

func synthFormatNames() []string {
	var out []string
	for _, f := range synthFormats {
		out = append(out, f.Name)
	}
	return out
}

// The technology mapper (--map ice40, #107) is a pass from rtl.Design to
// rtl.Design: it belongs in runSynth, before the format is written.

// runSynth is `gohard synth [PATH...] --top NAME` (#75): it checks the
// project as `gohard check` does, lowers the top to the RTL IR and
// writes it in the chosen format to standard output or --out. With an
// error the report is the output and no netlist is written. Warnings
// go to standard error when standard output has the netlist.
func runSynth(inv *Invocation) Result {
	sub := *inv
	sub.Command = lookup("check")
	sub.values = map[string][]string{}
	for _, f := range []string{"define", "strict"} {
		if v := inv.values[f]; len(v) > 0 {
			sub.values[f] = v
		}
	}
	var out synthOutput
	sub.analyzed = func(r *diag.Report, in simInput) {
		s, ok := newSynthesis(inv, r, in)
		if !ok {
			return
		}
		top := inv.String("top")
		if top == "" {
			tops := s.tops()
			if len(tops) != 1 {
				list := strings.Join(tops, ", ")
				if list == "" {
					list = "none"
				}
				r.Diagnostics = append(r.Diagnostics, newUsage(
					"gohard synth needs --top NAME (design tops: "+
						list+")"))
				return
			}
			top = tops[0]
		}
		out = s.output(s.run(r, top))
	}
	res := runCheck(&sub)
	if out.Design == nil || res.Report.Exit() != diag.ExitClean {
		return res
	}
	name := inv.String("format")
	for _, f := range synthFormats {
		if f.Name != name {
			continue
		}
		text, err := f.Write(out)
		if err != nil {
			return inv.Fail(diag.New(diag.SynthUnsupported,
				"the format "+name+" cannot hold the design: "+
					err.Error()))
		}
		if !inv.IsSet("out") {
			if len(res.Report.Diagnostics) > 0 {
				inv.Logf("%s", strings.TrimSuffix(string(
					diag.RenderText(res.Report)), "\n"))
			}
			return Result{Stdout: text}
		}
		target := inv.String("out")
		if err := env.WriteAtomic(inv.Env.FS, target, text,
			0); err != nil {
			return inv.Fail(diag.New(diag.CLIOutputFailed,
				filepath.ToSlash(target), errReason(err)))
		}
	}
	return res
}

func synthRequested(inv *Invocation) bool {
	return inv.Command.Name == "check" && (inv.Bool("synth") ||
		inv.IsSet("top") || inv.IsSet("generic"))
}

// checkSynth is check --synth: it synthesizes the --top unit, or every
// design top, and reports the problems.
func checkSynth(inv *Invocation, r *diag.Report, in simInput) {
	s, ok := newSynthesis(inv, r, in)
	if !ok {
		return
	}
	tops := []string{inv.String("top")}
	if tops[0] == "" {
		if tops = s.tops(); len(tops) == 0 {
			// Nothing to check must not pass silently.
			r.Diagnostics = append(r.Diagnostics, newUsage(
				"--synth found no design top: an entity with ports "+
					"that is no testbench"))
			return
		}
	}
	for _, t := range tops {
		if d := s.run(r, t); d != nil {
			cells := 0
			for _, m := range d.Modules {
				cells += len(m.Cells)
			}
			inv.Logf("synthesized %s: %d modules, %d cells", t,
				len(d.Modules), cells)
		}
	}
}

// synthesis is the analysis of the project as synthesis sees it.
type synthesis struct {
	inv      *Invocation
	in       simInput
	res      *sema.Result
	generics []hier.Override
}

// newSynthesis analyzes the project without the regions its pragmas
// switch off. ok is false if the run already failed.
func newSynthesis(inv *Invocation, r *diag.Report, in simInput) (
	synthesis, bool,
) {
	s := synthesis{inv: inv, in: in, res: in.res}
	for _, g := range inv.Strings("generic") {
		n, v, ok := strings.Cut(g, "=")
		if !ok || strings.TrimSpace(n) == "" {
			r.Diagnostics = append(r.Diagnostics, newUsage(
				"--generic must be NAME=VALUE, not "+strconv.Quote(g)))
			return s, false
		}
		s.generics = append(s.generics,
			hier.Override{Name: strings.TrimSpace(n), Value: v})
	}
	if len(s.generics) > 0 && !inv.IsSet("top") {
		r.Diagnostics = append(r.Diagnostics,
			newUsage("--generic needs --top"))
		return s, false
	}
	if s.res == nil || hasErrors(r.Diagnostics) {
		return s, false
	}
	files, changed := stripped(in.files)
	context, more := stripped(in.context)
	if !changed && !more {
		return s, true
	}
	sub := &diag.Report{}
	s.res = analyzeSources(inv, sub, in.cfg, files, context, in.root)
	for _, d := range sub.Diagnostics {
		// Its warnings are about names the pragmas took away.
		if d.Severity == diag.Error {
			r.Diagnostics = append(r.Diagnostics, d)
		}
	}
	r.Incomplete = append(r.Incomplete, sub.Incomplete...)
	return s, !hasErrors(r.Diagnostics)
}

func hasErrors(ds []diag.Diagnostic) bool {
	for _, d := range ds {
		if d.Severity == diag.Error {
			return true
		}
	}
	return false
}

func stripped(srcs []workspace.Source) ([]workspace.Source, bool) {
	out := make([]workspace.Source, len(srcs))
	changed := false
	for i, s := range srcs {
		t := synth.Strip(s.Text)
		changed = changed || string(t) != string(s.Text)
		s.Text = t
		out[i] = s
	}
	return out, changed
}

func (s synthesis) tops() []string {
	return synth.Tops(s.res, s.in.cfg.Simulation.Testbenches)
}

// text is the text of a file before its pragmas applied.
func (s synthesis) text(path string) []byte {
	for _, set := range [][]workspace.Source{s.in.files, s.in.context} {
		for _, f := range set {
			if f.Path == path {
				return f.Text
			}
		}
	}
	return nil
}

// output returns what a format needs to write d.
func (s synthesis) output(d *rtl.Design) synthOutput {
	index := map[span.FileID]*span.Index{}
	return synthOutput{Design: d, text: s.text,
		Texts: func(id span.FileID) *span.Index {
			x, ok := index[id]
			if !ok {
				if t := s.text(d.FilePath(id)); t != nil {
					x = span.NewIndex(t)
				}
				index[id] = x
			}
			return x
		}}
}

// run synthesizes one top and adds its diagnostics to r.
func (s synthesis) run(r *diag.Report, top string) *rtl.Design {
	d, ds := synth.Elaborate(s.res, synth.Options{Top: top,
		BlackBoxes: s.in.cfg.Synth.BlackBoxes,
		StepBudget: s.in.cfg.Synth.StepBudget, Generics: s.generics,
		Env: simrun.Constants(simrun.Options{Result: s.res,
			Sim: s.in.cfg.Simulation, Env: simrun.Env{
				ToolVersion: Version, Root: s.in.root,
				FS: s.inv.Env.FS}}),
		Text: s.text})
	// What synthesis knows wins over the lint rules that guess it.
	r.Diagnostics = slices.DeleteFunc(r.Diagnostics,
		func(l diag.Diagnostic) bool {
			return l.Code == diag.LintLatch && slices.ContainsFunc(ds,
				func(g diag.Diagnostic) bool {
					return g.Code == diag.SynthLatch && g.Path == l.Path &&
						g.Line == l.Line && g.Col == l.Col
				})
		})
	r.Diagnostics = append(r.Diagnostics, ds...)
	return d
}
