package simdbg_test

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestReverseContinueMeetsEveryStop: with a random mix of line
// breakpoints, watches, conditions and alarms, reverseContinue from
// the end of the run meets exactly the stops continue met, in reverse
// order and for the same reasons, also when few checkpoints are kept.
func TestReverseContinueMeetsEveryStop(t *testing.T) {
	const most = 60
	var total atomic.Int64
	t.Cleanup(func() {
		if n := total.Load(); n < 300 && !t.Failed() {
			t.Errorf("only %d stops on the whole corpus", n)
		}
	})
	for i, d := range designs(t) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			rng := &env.SplitMix64{State: uint64(i) + 4242}
			o, ok := options(t, d, 0)
			if !ok {
				t.Skip("does not simulate")
			}
			plain := simrun.Run(o).Trace
			if plain == nil || len(plain.Signals) == 0 {
				t.Skip("no signal")
			}
			s := simdbg.StartBudget(o, 1<<(15+env.Intn(rng, 6)))
			var ws []*simdbg.Watch
			for id := range 2 {
				p := plain.Signals[env.Intn(rng,
					len(plain.Signals))].Path
				name, cond := p, ""
				if id == 1 {
					name, cond = "", "is_x("+p+")"
				}
				if w, err := s.NewWatch(id, name, cond,
					nil); err == nil {
					ws = append(ws, w)
				}
			}
			s.SetWatches(ws)
			s.SetAlarms(simdbg.Alarms{Severity: trace.Note,
				Glitch: true})
			for _, p := range d.Runs()[0].Paths {
				var on []int
				for _, l := range s.Lines(p) {
					if env.Intn(rng, 10) == 0 {
						on = append(on, l)
					}
				}
				s.SetBreakpoints(p, on)
			}
			run := func(m simdbg.Move) (out []string) {
				for len(out) < most {
					r := s.Move(m)
					if r.Stop == nil || r.Reason ==
						simdbg.ReasonEntry {
						return out
					}
					out = append(out, fmt.Sprint(where(r.Stop), " ",
						r.Reason, " ", r.Text, r.Watches))
				}
				return out
			}
			want := run(simdbg.Continue)
			total.Add(int64(len(want)))
			if len(want) == most {
				want = want[:most-1] // the session is on the last
			}
			slices.Reverse(want)
			got := run(simdbg.ReverseContinue)
			if !slices.Equal(got, want) {
				for i := range max(len(got), len(want)) {
					a, b := "none", "none"
					if i < len(got) {
						a = got[i]
					}
					if i < len(want) {
						b = want[i]
					}
					if a != b {
						t.Fatalf("stop %d back: %s, want %s", i, a, b)
					}
				}
			}
		})
	}
}

// TestBudgetEnds: a run a budget ends in the middle of a cycle ends
// the same under the debugger, which can go back from there and on
// again.
func TestBudgetEnds(t *testing.T) {
	for _, name := range []string{"wait_forms", "gc_heap",
		"md_resolve", "postponed_attrs"} {
		o, ok := options(t, design(t, name), 0)
		if !ok {
			t.Fatal(name)
		}
		for steps := int64(100); steps < 9000; steps += 613 {
			o.Sim.StepBudget = steps
			plain := simrun.Run(o)
			if plain.Trace == nil {
				continue // elaboration ended
			}
			s := simdbg.Start(o)
			for !s.Move(simdbg.Continue).Ended {
			}
			got, _ := s.Outcome()
			compareOutcomes(t, 0, plain, got)
			for _, g := range granularities {
				s.Last()
				for range 3 {
					if r := s.Step(simdbg.StepBack, g); r.Stop == nil {
						t.Fatalf("%s: %+v", name, r)
					}
				}
				for range 4 {
					s.Step(simdbg.StepIn, g)
				}
			}
		}
	}
}

// TestInputsStay: a project file the design read keeps its content for
// the session, so a replay after someone edited it is still the run
// that was recorded.
func TestInputsStay(t *testing.T) {
	o := inline(t, `use std.textio.all;

entity tb is
end entity tb;

architecture sim of tb is
  signal s : integer := 0;
begin
  process
    file f     : text;
    variable l : line;
    variable v : integer;
  begin
    file_open(f, "in.txt", read_mode);
    while not endfile(f) loop
      readline(f, l);
      read(l, v);
      s <= v;
      wait for 1 ns;
    end loop;
    file_close(f);
    wait;
  end process;
end architecture sim;
`, "tb")
	name := filepath.Join(o.Env.Root, "in.txt")
	write := func(s string) {
		if err := o.Env.FS.WriteFile(name, []byte(s),
			0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("5\n6\n7\n8\n")
	s := simdbg.Start(o)
	s.Encode()
	s.Entry()
	var path []*simdbg.Stop
	for {
		path = append(path, s.Stop())
		if s.Step(simdbg.StepIn, simdbg.ByStatement).Ended {
			break
		}
	}
	write("9\n")
	for i := len(path) - 1; i >= 0; i-- {
		r := s.Step(simdbg.StepBack, simdbg.ByStatement)
		if where(r.Stop) != where(path[i]) ||
			!bytes.Equal(r.Stop.State(), path[i].State()) {
			t.Fatalf("back to %s, want %s", where(r.Stop),
				where(path[i]))
		}
	}
}
