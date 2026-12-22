package corpus

import (
	"bytes"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/psl"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestRepeatedReports: the kernel keeps a repeated diagnostic once. For
// every corpus design, halting at the first error and running on, every
// output format and the exit code are the same bytes as from the list
// of all occurrences, which the kernel kept before.
func TestRepeatedReports(t *testing.T) {
	runs, srcs := simRuns(t)
	// The program loop of NEORV32 warns of metavalues at every clock.
	if r, src, ok := neorv32Run(t, "300 ns"); ok {
		runs, srcs = append(runs, r), append(srcs, src)
	}
	runs = append(runs, Run{Design: Design{Name: "metavalue",
		Testbench: "tb"}, Paths: []string{"tb.vhd"},
		Standard: runs[0].Standard})
	srcs = append(srcs, map[string][]byte{"tb.vhd": []byte(metavalue)})
	repeats := 0
	for i, r := range runs {
		res, cfg, err := r.Analyze(srcs[i])
		if err != nil {
			t.Fatal(err)
		}
		for _, stop := range []trace.Severity{trace.Error,
			trace.Failure + 1} {
			for _, seed := range []uint64{0, 7} {
				b := eval.NewBudget(cfg.Simulation.StepBudget)
				d, _ := elab.Elaborate(res, elab.Options{
					Top: r.Design.Testbench, Budget: b,
					Code: psl.Wrap(r.Code(srcs[i], interpreter()))})
				if d == nil || len(d.Missing) > 0 {
					continue
				}
				var all []diag.Diagnostic
				k, err := sim.New(d.Model, sim.Options{Seed: seed,
					Order: env.SeedOrder{Seed: seed}, Budget: b,
					TimeBudget:  min(sim.Time(cfg.Simulation.TimeBudget), 20e9),
					DeltaBudget: cfg.Simulation.DeltaBudget,
					StopLevel:   stop,
					Reported: func(d diag.Diagnostic) {
						all = append(all, d)
					}})
				if err != nil {
					t.Fatal(err)
				}
				k.RunAll(1024, nil)
				kept := k.Diagnostics()
				repeats += len(all) - len(kept)
				if x, y := outputs(all), outputs(kept); !bytes.Equal(x,
					y) {
					t.Errorf("%s, stop %v, seed %d:\n%s\nwant\n%s",
						r.Name(), stop, seed, y, x)
				}
			}
		}
	}
	if repeats < 1000 {
		t.Errorf("%d repeated diagnostics", repeats)
	}
	t.Logf("%d repeated diagnostics", repeats)
}

// metavalue compares an uninitialized counter at every clock, which
// numeric_std warns of each time, and checks it.
const metavalue = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity tb;

architecture sim of tb is
  signal clk : std_logic := '0';
  signal q   : unsigned(3 downto 0);
begin
  clk <= not clk after 5 ns;
  process (clk)
  begin
    if rising_edge(clk) then
      if q = 3 then
        report "three";
      end if;
      q <= q + 1;
      assert q(0) = '0' report "odd" severity error;
      assert now < 1 us report "late at " & time'image(now)
        severity warning;
    end if;
  end process;
end architecture sim;
`

// outputs is what each format makes of ds, with the exit codes.
func outputs(ds []diag.Diagnostic) []byte {
	var out []byte
	for _, strict := range []bool{false, true} {
		r := diag.Report{Tool: "gohard", Version: "0", Strict: strict,
			Diagnostics: ds, Testbenches: []diag.Testbench{{
				Name: "tb", Status: "quiet", Diagnostics: ds}}}
		out = append(out, byte('0'+r.Exit()), '\n')
		for _, f := range []diag.Format{diag.FormatText,
			diag.FormatJSON, diag.FormatSARIF, diag.FormatJUnit} {
			out = append(out, diag.Render(f, &r)...)
		}
	}
	return out
}
