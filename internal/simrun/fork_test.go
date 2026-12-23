package simrun_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
)

const forkTB = `library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity tb;

architecture sim of tb is
  type rec_t is record
    a : natural range 0 to 9;
    b : std_logic_vector(3 downto 0);
  end record;
  signal r   : rec_t := (0, "0000");
  signal q   : std_logic_vector(3 downto 0);
  signal st  : boolean := false;
begin
  q <= not r.b;
  process
  begin
    for i in 1 to 5 loop
      wait for 10 ns;
      r.a <= i;
      st  <= not st;
    end loop;
    wait;
  end process;
end architecture sim;
`

func forkRun(t *testing.T, seed uint64, fs ...simrun.Force,
) simrun.Outcome {
	t.Helper()
	cfg := config.Defaults()
	res := sema.Analyze(sema.Input{Config: cfg, Files: []sema.Source{{
		Path: "tb.vhd", Text: []byte(forkTB)}}})
	return simrun.Run(simrun.Options{Result: res, Sim: cfg.Simulation,
		Testbench: "tb", Seed: seed, Forces: fs})
}

// TestForces: a force takes effect in the delta after its point, holds
// against the design's drivers, reaches what reads the signal, and
// leaves the run before it as it was.
func TestForces(t *testing.T) {
	plain := forkRun(t, 0)
	out := forkRun(t, 0,
		simrun.Force{At: 20e6, Delta: 1, Signal: "tb.r.b",
			Value: "1100"},
		simrun.Force{At: 20e6, Delta: 1, Signal: "tb.r.a", Value: "7"},
		simrun.Force{At: 35e6, Signal: "tb.q(0)", Value: "X"},
		simrun.Force{At: 35e6, Signal: "tb.st", Value: "true"})
	if late := forkRun(t, 0, simrun.Force{At: 20e6, Signal: "tb.st",
		Value: "true"}, simrun.Force{At: 60e6, Signal: "tb.st",
		Value: "false"}); late.Unforced != 1 || out.Unforced != 0 {
		t.Errorf("%d and %d forces were not made, want 1 and 0",
			late.Unforced, out.Unforced)
	}
	if out.Status != plain.Status {
		t.Fatalf("%v: %v", out.Status, out.Diagnostics)
	}
	for _, c := range []struct {
		path string
		at   uint64
		want string
	}{{"tb.r.b", 20e6, "1100"}, {"tb.q", 20e6, "0011"},
		{"tb.q", 40e6, "001X"}, {"tb.r.a", 19e6, "1"},
		{"tb.r.a", 50e6, "7"}, {"tb.st", 30e6, "true"},
		{"tb.st", 50e6, "true"}} {
		v, _, ok := out.Trace.ValueAt(c.path, sim.Time(c.at))
		i, _ := out.Trace.Lookup(c.path)
		if got := out.Trace.FormatValue(out.Trace.SignalType(i), v); !ok ||
			got != c.want {
			t.Errorf("%s at %d: %s, want %s", c.path, c.at, got, c.want)
		}
	}
	for i, c := range plain.Trace.Changes {
		if c.Time > 20e6 {
			break
		}
		if d := out.Trace.Changes[i]; d.Time != c.Time ||
			d.Signal != c.Signal || !d.Value.Equal(c.Value) {
			if c.Time == 20e6 && c.Delta > 1 {
				break
			}
			t.Fatalf("change %d before the force: %+v, want %+v", i, d,
				c)
		}
	}
	for _, c := range []struct{ sig, val, want string }{
		{"tb.zz", "1", "no such signal"}, {"tb.q(9)", "1", "no element"},
		{"tb.q", "01", "length"}, {"tb.r.a", "77", "range"},
		{"tb.st", "maybe", "not a literal"}} {
		out := forkRun(t, 0, simrun.Force{At: 10e6, Signal: c.sig,
			Value: c.val})
		if out.Status != sim.Failed || len(out.Diagnostics) != 1 ||
			!strings.Contains(strings.ToLower(
				out.Diagnostics[0].Message), c.want) {
			t.Errorf("force %s to %s: %v %v, want %q", c.sig, c.val,
				out.Status, out.Diagnostics, c.want)
		}
	}
}

// TestForcesCheckpoint: a run resumed from a checkpoint makes the
// forces still to come, and not the past ones again.
func TestForcesCheckpoint(t *testing.T) {
	cfg := config.Defaults()
	res := sema.Analyze(sema.Input{Config: cfg, Files: []sema.Source{{
		Path: "tb.vhd", Text: []byte(forkTB)}}})
	r := simrun.Start(simrun.Options{Result: res, Sim: cfg.Simulation,
		Testbench: "tb", Forces: []simrun.Force{
			{At: 15e6, Signal: "tb.r.b", Value: "1100"},
			{At: 35e6, Signal: "tb.r.b", Value: "1111"}}})
	var cps []*simrun.Checkpoint
	var want [][]byte
	for !r.Done() {
		cps = append(cps, r.Checkpoint())
		r.Step(1)
		want = append(want, r.AppendState(nil))
	}
	for i, cp := range cps {
		x := cp.Resume()
		for range want[i:] {
			x.Step(1)
		}
		if !x.Done() || x.Now() != r.Now() {
			t.Fatalf("resumed after %d cycles: done %v at %d", i,
				x.Done(), x.Now())
		}
		x.Kernel().SetSteps(r.Kernel().Steps())
		if !bytes.Equal(x.AppendState(nil), want[len(want)-1]) {
			t.Fatalf("resumed after %d cycles ends elsewhere", i)
		}
	}
}
