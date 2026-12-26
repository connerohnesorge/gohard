package cli

import (
	"path"
	"path/filepath"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/nettrace"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

const traceFormat = "trace"

// A stimulus is the simulation whose inputs drive the netlist for
// `gohard synth --format trace` (#75).
type stimulus struct {
	name  string
	trace *trace.Trace
}

// checkStimulus checks the flags of --format trace.
func checkStimulus(inv *Invocation) (diag.Diagnostic, bool) {
	file, tb := inv.IsSet("stimulus"), inv.IsSet("tb")
	switch {
	case inv.String("format") != traceFormat:
		if file || tb || inv.IsSet("dut") {
			return newUsage("--stimulus, --tb and --dut need " +
				"--format trace"), false
		}
	case file == tb:
		return newUsage("--format trace needs --stimulus TRACE or " +
			"--tb NAME, which give the inputs"), false
	}
	return diag.Diagnostic{}, true
}

// stimulus reads the trace of --stimulus, or simulates the testbench of
// --tb. It returns nil with an error in r.
func (s synthesis) stimulus(r *diag.Report) *stimulus {
	inv := s.inv
	if arg := inv.String("stimulus"); arg != "" {
		x, ds := openTrace(inv, arg)
		if len(ds) == 0 {
			t, err := x.Trace()
			if err == nil {
				return &stimulus{path.Base(filepath.ToSlash(arg)), t}
			}
			ds = append(ds, diag.New(diag.TraceInvalid,
				filepath.ToSlash(arg), errReason(err)))
		}
		r.Diagnostics = append(r.Diagnostics, ds...)
		return nil
	}
	in := s.in
	tbs, ds := testbenches(inv, in)
	r.Diagnostics = append(r.Diagnostics, ds...)
	if anyError(ds) {
		return nil
	}
	tb := tbs[0]
	run := simrun.Run(simrun.Options{Result: in.res,
		Sim: in.cfg.Simulation, Testbench: tb,
		Env: simrun.Env{ToolVersion: Version, Root: in.root,
			FS: inv.Env.FS},
		Cancelled: func() bool { return inv.Ctx.Err() != nil }})
	r.Diagnostics = append(r.Diagnostics, run.Diagnostics...)
	if anyError(run.Diagnostics) {
		return nil
	}
	if run.Trace == nil {
		r.Diagnostics = append(r.Diagnostics, newUsage(
			"the simulation of "+tb+" gave no trace"))
		return nil
	}
	return &stimulus{path.Base(trace.FileName(tb, 0)), run.Trace}
}

// netlistTrace is --format trace: what the netlist in o does with the
// inputs of the stimulus.
func netlistTrace(inv *Invocation, o synthOutput) ([]byte,
	diag.Diagnostic, bool,
) {
	fail := func(s string) ([]byte, diag.Diagnostic, bool) {
		return nil, newUsage(s), false
	}
	t := o.stimulus.trace
	dut := strings.ToLower(inv.String("dut"))
	if dut == "" {
		ent := o.Design.Module(o.Design.Top).Entity
		var found []string
		for _, s := range t.Scopes {
			unit, _, _ := strings.Cut(s.Unit, "(")
			if s.Kind == trace.Instance && strings.EqualFold(unit, ent) {
				found = append(found, s.Path)
			}
		}
		if len(found) != 1 {
			list := strings.Join(found, ", ")
			if list == "" {
				list = "none"
			}
			return fail("--format trace needs --dut PATH (instances of " +
				ent + " in the stimulus: " + list + ")")
		}
		dut = found[0]
	}
	x := nettrace.Options{DUT: dut, Texts: o.Texts,
		Models: ice40.Model}
	root, err := trace.Root(t)
	if err != nil {
		return fail("the stimulus: " + err.Error())
	}
	x.Inputs = []trace.Input{
		{Kind: trace.InputIR, Name: o.Design.Top,
			SHA256: o.Design.Hash()},
		{Kind: trace.InputTrace, Name: o.stimulus.name, SHA256: root},
	}
	if o.Mapped != o.Design {
		x.Inputs = append(x.Inputs, trace.Input{
			Kind: trace.InputNetlist, Name: o.Mapped.Top,
			SHA256: o.Mapped.Hash()})
	}
	for _, f := range o.Design.Files {
		if f.Hash != "" {
			x.Inputs = append(x.Inputs, trace.Input{
				Kind: trace.InputSource, Name: f.Path, SHA256: f.Hash})
		}
	}
	out, rep, err := nettrace.Record(t, o.Mapped, x)
	if err != nil {
		return fail("--format trace: " + err.Error())
	}
	if rep.Event != "" {
		inv.Logf("the trace has event times: %s; compare it without "+
			"--clock", rep.Event)
	} else {
		for _, s := range out.Header.Streams {
			inv.Logf("sampled at the edges of %s", s.Name)
		}
	}
	if rep.Quiet > 0 {
		inv.Logf("no signal of the stimulus changes from %s to its end "+
			"at %s; a trace file that was cut off looks the same",
			config.Time(rep.Quiet), config.Time(t.Header.End))
	}
	if len(rep.Together) > 0 {
		inv.Logf("these change together with a clock edge, which the "+
			"registers of the netlist do not see and those of the VHDL "+
			"may: %s", strings.Join(rep.Together, ", "))
	}
	if len(rep.Skipped) > 0 {
		inv.Logf("not in the trace, as arrays of more than bits: %s",
			strings.Join(rep.Skipped, ", "))
	}
	return trace.Encode(out), diag.Diagnostic{}, true
}
