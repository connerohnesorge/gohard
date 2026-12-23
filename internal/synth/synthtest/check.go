package synthtest

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// WarmUp is the time by which a design has left its reset: values that
// only the simulator knows are accepted until then.
const WarmUp trace.Time = 45_000_000

// Replay compares a simulation of Testbench with the IR of its design.
func Replay(tr *trace.Trace, d *rtl.Design, warm trace.Time) (
	*rtl.Agreement, error,
) {
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		return nil, err
	}
	a := &rtl.Agreement{Keep: 5}
	for i, s := range trace.Settle(tr) {
		if s.Time < warm {
			a.UnknownUntil = i + 1
		}
	}
	if err := rtltest.Replay(tr, "synth_tb.dut", p, a); err != nil {
		return a, err
	}
	return a, nil
}

// A MismatchError is a design that two parts of GoHard, or GoHard and a tool,
// see differently.
type MismatchError struct {
	// Stage is the comparison that failed: "analyze", "synth", "cycle",
	// "map", "map dsp", "rtlil", "json", or one of the caller's.
	Stage string
	Err   error
}

func (f *MismatchError) Error() string { return f.Stage + ": " + f.Err.Error() }

func (f *MismatchError) Unwrap() error { return f.Err }

func fail(stage, format string, a ...any) *MismatchError {
	return &MismatchError{stage, fmt.Errorf(format, a...)}
}

// Same reports whether g is a failure of the same kind: a design must
// not turn into another bug while it gets smaller. What GoHard says of a
// design must stay the same but for its places and numbers; the values
// of a comparison may change.
func (f *MismatchError) Same(g *MismatchError) bool {
	if f == nil || g == nil || f.Stage != g.Stage {
		return false
	}
	switch f.Stage {
	case "analyze", "synth", "panic":
		return digits.ReplaceAllString(f.Err.Error(), "") ==
			digits.ReplaceAllString(g.Err.Error(), "")
	}
	return true
}

var digits = regexp.MustCompile(`[0-9]+`)

// Counts say what a check compared.
type Counts struct {
	Equal   int // bits of the simulation that the IR has too
	Defined int // bits of the IR that the netlists have to have
	Unknown int // those of them that a netlist does not know
}

const (
	cycles      = 60  // of a simulation
	steps       = 200 // of a comparison of two netlists
	stepBudget  = 2_000_000
	testbenchVH = "synth_tb.vhd"
)

func analyze(files ...sema.Source) (*sema.Result, config.Config, error) {
	cfg := config.Defaults()
	cfg.Standard = "2008"
	cfg.Simulation.StopLevel = "failure"
	r := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: files})
	return r, cfg, firstError(r.Diagnostics)
}

func firstError(ds []diag.Diagnostic) error {
	for _, d := range ds {
		if d.Severity == diag.Error {
			return fmt.Errorf("%s:%d: %s: %s", d.Path, d.Line, d.Code,
				d.Message)
		}
	}
	return nil
}

// Lower analyzes the text of a design with the entity top and returns
// its IR.
func Lower(text string) (*rtl.Design, *MismatchError) {
	r, _, err := analyze(sema.Source{Path: "top.vhd", Text: []byte(text)})
	if err != nil {
		return nil, &MismatchError{"analyze", err}
	}
	d, ds := synth.Elaborate(r, synth.Options{Top: "top",
		StepBudget: stepBudget})
	if d == nil {
		err := firstError(ds)
		if err == nil {
			err = errors.New("no design and no error")
		}
		return nil, &MismatchError{"synth", err}
	}
	if err := rtl.Validate(d); err != nil {
		return nil, &MismatchError{"synth", err}
	}
	return d, nil
}

// Simulate runs the testbench tb of the design in text.
func Simulate(text, tb string) (*trace.Trace, error) {
	r, cfg, err := analyze(
		sema.Source{Path: "top.vhd", Text: []byte(text)},
		sema.Source{Path: testbenchVH, Text: []byte(tb)})
	if err != nil {
		return nil, err
	}
	run := simrun.Run(simrun.Options{Result: r, Sim: cfg.Simulation,
		Testbench: "synth_tb"})
	if run.Trace == nil || run.Status != sim.Quiet {
		return nil, fmt.Errorf("%v: %w", run.Status,
			firstError(run.Diagnostics))
	}
	return run.Trace, nil
}

// Check takes the design in text through everything that needs no tool:
// the simulator against the IR, and the IR against the mapped netlist
// for iCE40, without and with multiplier blocks, and against the
// exports read back. d is the IR, if there is one.
func Check(text string, seed uint64) (d *rtl.Design, c Counts,
	f *MismatchError,
) {
	d, f = Lower(text)
	if f != nil {
		return nil, c, f
	}
	// Known inputs from the start: a register without a reset would keep
	// what an unknown enable does to it, in the IR but not in VHDL.
	tb, err := Testbench(d, nil, 2*seed, cycles)
	if err != nil {
		return d, c, &MismatchError{"cycle", err}
	}
	tr, err := Simulate(text, tb)
	if err != nil {
		return d, c, &MismatchError{"cycle", err}
	}
	a, err := Replay(tr, d, WarmUp)
	if err == nil {
		err = a.Err()
	}
	if err != nil {
		return d, c, &MismatchError{"cycle", err}
	}
	c.Equal = a.Counts[rtl.Equal]
	if c.Equal == 0 {
		return d, c, fail("cycle", "nothing was compared")
	}
	for _, x := range []struct {
		stage string
		o     techmap.Options
	}{{"map", techmap.Options{}}, {"map dsp", techmap.Options{DSP: true}}} {
		m, _, err := techmap.Map(d, x.o)
		if err != nil {
			return d, c, &MismatchError{x.stage, err}
		}
		if f := c.Refines(x.stage, d, m, seed); f != nil {
			return d, c, f
		}
	}
	for _, x := range []struct {
		stage string
		write func(*rtl.Design, export.Options) ([]byte, error)
		read  func([]byte) (*export.Netlist, error)
	}{
		{"rtlil", export.RTLIL, export.ReadRTLIL},
		{"json", export.JSON, export.ReadJSON},
	} {
		text, err := x.write(d, export.Options{})
		if err != nil {
			return d, c, &MismatchError{x.stage, err}
		}
		n, err := x.read(text)
		if err != nil {
			return d, c, &MismatchError{x.stage, err}
		}
		back, err := n.Design("", export.ReadOptions{})
		if err != nil {
			return d, c, &MismatchError{x.stage, err}
		}
		if f := c.Refines(x.stage, d, back, seed); f != nil {
			return d, c, f
		}
	}
	return d, c, nil
}

// Refines counts a comparison of two netlists as a stage of a check. gate
// may have primitives of iCE40. It must know what gold knows, unless
// gold has a latch with an initial value, which an iCE40 cannot load
// (techmap.Report.InitLost).
func (c *Counts) Refines(stage string, gold, gate *rtl.Design,
	seed uint64,
) *MismatchError {
	if err := rtl.Validate(gate); err != nil {
		return &MismatchError{stage, err}
	}
	n, x, err := rtltest.RefinesClocked(gold, gate, ice40.Model, seed,
		steps)
	c.Defined, c.Unknown = c.Defined+n, c.Unknown+x
	switch {
	case errors.Is(err, rtltest.ErrClockX):
	case err != nil:
		return &MismatchError{stage, err}
	case n == 0:
		return fail(stage, "nothing was compared")
	case x > 0 && !initLatch(gold):
		return fail(stage+" unknown", "%d of %d bits are unknown", x, n)
	}
	return nil
}

func initLatch(d *rtl.Design) bool {
	for _, m := range d.Modules {
		for i := range m.Cells {
			c := &m.Cells[i]
			if c.Kind == rtl.Latch && c.Reg.Init != "" {
				return true
			}
		}
	}
	return false
}
