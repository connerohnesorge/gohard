package cli

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/span"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
	"github.com/connerohnesorge/gohard/v3/internal/workspace"
)

func init() { lookup("synth").Run = runSynth }

// A synthFormat is a netlist format of `gohard synth --format`.
type synthFormat struct {
	Name  string
	Write func(synthOutput, export.Options) ([]byte, error)
}

// A synthOutput is what a format can write: the design and the line
// indexes and texts of its files. Mapped is the design in the
// primitives of a device with --map, else Design.
type synthOutput struct {
	Design *rtl.Design
	Mapped *rtl.Design
	Texts  rtl.Texts
	text   func(path string) []byte
	// stimulus is for --format trace.
	stimulus *stimulus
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
	{"ir", func(o synthOutput, _ export.Options) ([]byte, error) {
		return rtl.Encode(o.Mapped), nil
	}},
	{"report", func(o synthOutput, _ export.Options) ([]byte, error) {
		// What was inferred, which the primitives do not say.
		r, err := infer.Collect(o.Design, o.source)
		if err != nil {
			return nil, err
		}
		return r.Format(o.place), nil
	}},
	{"rtlil", netlist(export.RTLIL)},
	{"json", netlist(export.JSON)},
	{"blif", netlist(export.BLIF)},
	{traceFormat, nil}, // netlistTrace, which needs a stimulus
}

// netlist is the Write of a format of package export.
func netlist(write func(*rtl.Design, export.Options) ([]byte, error),
) func(synthOutput, export.Options) ([]byte, error) {
	return func(o synthOutput, x export.Options) ([]byte, error) {
		return write(o.Mapped, x)
	}
}

func synthFormatNames() []string {
	var out []string
	for _, f := range synthFormats {
		out = append(out, f.Name)
	}
	return out
}

// synthDevices are the parts --device chooses from (#99).
var synthDevices = []techmap.Device{techmap.UP5K, techmap.HX1K,
	techmap.HX8K}

func synthDeviceNames() []string {
	var out []string
	for _, d := range synthDevices {
		out = append(out, d.String())
	}
	return out
}

// mapOptions are --device and --dsp.
func mapOptions(inv *Invocation) techmap.Options {
	o := techmap.Options{DSP: inv.Bool("dsp")}
	for _, v := range synthDevices {
		if v.String() == inv.String("device") {
			o.Device = v
		}
	}
	return o
}

// mapSynth is --map ice40 and the gohard front end of gohard impl: it
// returns the netlist of iCE40 primitives of the design, nil with an
// error in r, and logs what it is made of (#99). What the parts cannot
// do as written becomes a diagnostic.
func (s synthesis) mapSynth(r *diag.Report, d *rtl.Design,
	o techmap.Options,
) *rtl.Design {
	inv := s.inv
	texts := s.texts(d)
	report := func(srcs []rtl.Span, g diag.Diagnostic) {
		if len(srcs) > 0 {
			if x := texts(srcs[0].File); x != nil {
				l, c := x.LineCol(srcs[0].Start)
				el, ec := x.LineCol(srcs[0].End)
				g = g.At(d.FilePath(srcs[0].File), l, c).To(el, ec)
			}
		}
		r.Diagnostics = append(r.Diagnostics, g)
	}
	out, m, err := techmap.Map(d, o)
	if err != nil {
		var srcs []rtl.Span
		if at, ok := errors.AsType[*techmap.SourceError](err); ok {
			srcs = at.Srcs
		}
		report(srcs, diag.New(diag.SynthUnsupported, err.Error()))
		return nil
	}
	inv.Logf("mapped to %s: %d LUT4, %d registers, %d carries, %d RAMs, "+
		"%d DSPs, %d logic cells", m.Device, m.LUTs, m.FFs, m.Carries,
		m.BRAMs, m.DSPs, m.LogicCells)
	if m.Timing.Period > 0 {
		inv.Logf("estimated %.1f MHz, %d LUTs deep; "+
			"the delay of the wires is a guess before routing",
			m.Timing.MHz(), m.Timing.Depth)
	}
	for _, x := range m.Memories {
		size := fmt.Sprintf("%d by %d", x.Depth, x.Width)
		switch {
		case x.Small:
			inv.Logf("memory %s, %s bits, became %s: %s", x.Name, size,
				x.As, x.Why)
		case x.Why != "":
			report(x.Srcs, diag.New(diag.SynthMemoryLogic, x.Name, size,
				x.Why))
		}
	}
	for _, x := range m.InitLost {
		report(x.Srcs, diag.New(diag.SynthInitIgnored, x.Name,
			"a latch of the "+m.Device.String()+
				" powers up at any value"))
	}
	return out
}

// runSynth is `gohard synth [PATH...] --top NAME` (#75): it checks the
// project as `gohard check` does, lowers the top to the RTL IR and
// writes it in the chosen format to standard output or --out. With an
// error the report is the output and no netlist is written. Warnings
// go to standard error when standard output has the netlist.
func runSynth(inv *Invocation) Result {
	if !inv.IsSet("map") && (inv.IsSet("device") || inv.IsSet("dsp")) {
		return inv.Fail(newUsage("--device and --dsp need --map"))
	}
	if inv.Bool("dsp") && inv.String("device") != "up5k" {
		return inv.Fail(newUsage("--dsp needs --device up5k: the " +
			inv.String("device") + " has no multiplier blocks"))
	}
	if g, ok := checkStimulus(inv); !ok {
		return inv.Fail(g)
	}
	sub := *inv
	sub.Command = lookup("check")
	sub.values = map[string][]string{}
	for _, f := range []string{"define", "strict"} {
		if v := inv.values[f]; len(v) > 0 {
			sub.values[f] = v
		}
	}
	mapped := inv.IsSet("map")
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
		if out.Design != nil && mapped && !blocked(r.Diagnostics) {
			out.Mapped = s.mapSynth(r, out.Design, mapOptions(inv))
		}
		if out.Mapped != nil && !anyError(r.Diagnostics) &&
			inv.String("format") == traceFormat {
			out.stimulus = s.stimulus(r)
		}
	}
	res := runCheck(&sub)
	if out.Mapped == nil || res.Report.Exit() != diag.ExitClean {
		return res
	}
	name := inv.String("format")
	for _, f := range synthFormats {
		if f.Name != name {
			continue
		}
		var text []byte
		if name == traceFormat {
			t, g, ok := netlistTrace(inv, out)
			if !ok {
				return inv.Fail(g)
			}
			text = t
		} else {
			t, err := f.Write(out, export.Options{
				Texts: out.Texts, Mapped: mapped,
			})
			if err != nil {
				return inv.Fail(diag.New(diag.SynthUnsupported,
					"the format "+name+" cannot hold the design: "+
						err.Error()))
			}
			text = t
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
	// check --formal synthesizes too.
	if inv.Command.Name != "check" || formalRequested(inv) {
		return false
	}
	// The generics of a replay are not for synthesis.
	generic := inv.IsSet("generic") && !inv.IsSet("replay") &&
		!inv.IsSet("repro")
	return inv.Bool("synth") || inv.IsSet("top") || generic
}

// checkSynth is check --synth: it synthesizes the --top unit, or every
// design top, and reports the problems.
func checkSynth(inv *Invocation, r *diag.Report, in simInput) {
	if inv.IsSet("generic") &&
		(inv.IsSet("replay") || inv.IsSet("repro")) {
		return // refused by loadReplay
	}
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
	// properties, antecedents and checks: see synth.Options.
	properties, antecedents, checks bool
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
	// impl has one top anyway.
	if len(s.generics) > 0 && !inv.IsSet("top") &&
		inv.Command.Name != "impl" && !inv.IsSet("replay") {
		r.Diagnostics = append(r.Diagnostics,
			newUsage("--generic needs --top"))
		return s, false
	}
	if s.res == nil || blocked(r.Diagnostics) {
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
	return s, !blocked(r.Diagnostics)
}

func anyError(ds []diag.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
		return d.Severity == diag.Error
	})
}

// blocked reports whether an error keeps the design from being
// synthesized: one of a simulation in the same run does not.
func blocked(ds []diag.Diagnostic) bool {
	return slices.ContainsFunc(ds, func(d diag.Diagnostic) bool {
		return d.Severity == diag.Error &&
			!strings.HasPrefix(string(d.Code), "sim/")
	})
}

func stripped(srcs []workspace.Source) ([]workspace.Source, bool) {
	out := make([]workspace.Source, len(srcs))
	changed := false
	for i, s := range srcs {
		t := synth.Strip(s.Text)
		changed = changed || !bytes.Equal(t, s.Text)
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
	return synthOutput{Design: d, Mapped: d, Texts: s.texts(d),
		text: s.text}
}

// texts gives the exporters the text of the files of d, for lines and
// columns.
func (s synthesis) texts(d *rtl.Design) rtl.Texts {
	index := map[span.FileID]*span.Index{}
	return func(id span.FileID) *span.Index {
		x, ok := index[id]
		if !ok {
			if t := s.text(d.FilePath(id)); t != nil {
				x = span.NewIndex(t)
			}
			index[id] = x
		}
		return x
	}
}

// run synthesizes one top and adds its diagnostics to r.
func (s synthesis) run(r *diag.Report, top string) *rtl.Design {
	d, ds := s.elaborate(top)
	s.add(r, d, ds)
	return d
}

func (s synthesis) elaborate(top string) (*rtl.Design, []diag.Diagnostic) {
	return synth.Elaborate(s.res, synth.Options{Top: top,
		Properties:  s.properties,
		Antecedents: s.antecedents,
		Checks:      s.checks,
		BlackBoxes:  s.in.cfg.Synth.BlackBoxes,
		StepBudget:  s.in.cfg.Synth.StepBudget, Generics: s.generics,
		Env: simrun.Constants(simrun.Options{Result: s.res,
			Sim: s.in.cfg.Simulation, Env: simrun.Env{
				ToolVersion: Version, Root: s.in.root,
				FS: s.inv.Env.FS}}),
		Text: s.text})
}

// add adds the diagnostics ds of the design d to r.
func (s synthesis) add(r *diag.Report, d *rtl.Design,
	ds []diag.Diagnostic,
) {
	r.Diagnostics = synth.Supersedes(r.Diagnostics, ds,
		synth.Covers(s.res, d))
	for _, g := range ds {
		// Tops share units: each finding once.
		if !slices.ContainsFunc(r.Diagnostics,
			func(h diag.Diagnostic) bool {
				return reflect.DeepEqual(g, h)
			}) {
			r.Diagnostics = append(r.Diagnostics, g)
		}
	}
}
