package simdbg_test

import (
	"bytes"
	"flag"
	"fmt"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
)

// travelSeed, when set, runs only that walk of TestReverseIsForward:
// the seed a failure prints.
var travelSeed = flag.Uint64("simdbg.travel", 0,
	"run only this walk seed of TestReverseIsForward")

var granularities = []simdbg.Granularity{simdbg.ByStatement,
	simdbg.ByProcess, simdbg.ByDelta, simdbg.ByTime}

// where names a stop's point.
func where(s *simdbg.Stop) string {
	if s == nil {
		return "no stop"
	}
	return fmt.Sprintf("cycle %d statement %d boundary %v at %d+%d",
		s.Cycle, s.Event, s.Boundary, s.Time, s.Delta)
}

// diffState describes the first difference of two canonical states.
func diffState(a, b []byte) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	return fmt.Sprintf("%d and %d bytes differ at %d", len(a), len(b), i)
}

// TestReverseIsForward is the first property of #74: on every corpus
// design that simulates, for random run seeds, step counts and
// granularities, stepping back k units from a state gives the state,
// in the canonical encoding of the whole run (sim.Kernel.AppendState:
// nets, drivers, queue, process variables, call stacks, heap,
// protected objects, files), that a new session running forward from
// time 0 to that point has, and, between two cycles, the one a plain
// run without a debugger has there. A step back restores one checkpoint
// of the grid and replays at most Interval whole cycles, and, for a
// step by statement, the cycle it searches. Every other walk has a
// budget of a few checkpoints instead.
func TestReverseIsForward(t *testing.T) {
	for i, d := range designs(t) {
		t.Run(d.Name, func(t *testing.T) {
			t.Parallel()
			for w := range uint64(2) {
				walk := uint64(i)*2 + w + 1
				if *travelSeed != 0 && walk != *travelSeed {
					continue
				}
				rng := &env.SplitMix64{State: walk ^ 0x74}
				o, ok := options(t, d, w*(1+uint64(env.Intn(rng, 1e6))))
				if !ok {
					t.Skip("does not simulate")
				}
				budget := int64(simdbg.DefaultBudget)
				if w == 1 {
					budget = 1 << (15 + env.Intn(rng, 6))
				}
				travel(t, o, walk, rng, budget)
			}
		})
	}
}

func travel(t *testing.T, o simrun.Options, walk uint64,
	rng *env.SplitMix64, budget int64,
) {
	t.Helper()
	fail := func(format string, args ...any) {
		t.Helper()
		t.Fatalf("walk %d (-simdbg.travel=%d): %s", walk, walk,
			fmt.Sprintf(format, args...))
	}
	s := simdbg.StartBudget(o, budget)
	s.Encode()
	r := s.Entry()
	if r.Stop == nil {
		t.Skip("never starts")
	}
	// plain is the run without a debugger, for the ends of cycles.
	plain := simrun.Start(o)
	ran := int64(0)
	checked, backs, most := 0, 0, int64(0)
	check := func(st *simdbg.Stop) {
		t.Helper()
		f := simdbg.Start(o)
		f.Encode()
		g := f.GotoStop(st)
		if g.Stop == nil || where(g.Stop) != where(st) {
			fail("a new session at %s stops at %s", where(st),
				where(g.Stop))
		}
		if !bytes.Equal(g.Stop.State(), st.State()) {
			fail("at %s: the state is not the one running forward "+
				"gives: %s", where(st), diffState(g.Stop.State(),
				st.State()))
		}
		if stopText(g.Stop) != stopText(st) && !st.Boundary {
			fail("at %s: the stop is not the one running forward "+
				"gives:\n%s\n%s", where(st), stopText(st),
				stopText(g.Stop))
		}
		if st.Boundary {
			if st.Cycle < ran {
				plain, ran = simrun.Start(o), 0
			}
			for ; ran < st.Cycle; ran++ {
				plain.Step(1)
			}
			if p := plain.AppendState(nil); !bytes.Equal(p,
				st.State()) {
				fail("at %s: the state is not the one of a plain "+
					"run: %s", where(st), diffState(p, st.State()))
			}
		}
		checked++
	}
	for range 6 {
		// Forward by k units of one granularity, or far ahead.
		g := granularities[env.Intn(rng, len(granularities))]
		if env.Intn(rng, 3) == 0 {
			n := s.Stop().Event + 1 + int64(env.Intn(rng, 3000))
			r = s.Goto(n)
		} else {
			for range 1 + env.Intn(rng, 12) {
				if r = s.Step(simdbg.Next, g); r.Ended {
					break
				}
			}
		}
		if r.Ended {
			if r = s.Last(); r.Stop == nil {
				fail("no last stop: %+v", r)
			}
		}
		check(r.Stop)
		// Back by k units of another.
		g = granularities[env.Intn(rng, len(granularities))]
		for range 1 + env.Intn(rng, 12) {
			at := s.Stop()
			r = s.Step(simdbg.StepBack, g)
			if r.Stop == nil {
				fail("back by %s from %s: %+v", g, where(at), r)
			}
			if c := s.Cost(); budget == simdbg.DefaultBudget {
				most = max(most, c.Replayed)
				if c.Replayed > simdbg.Interval+2 || c.Halted > 2 ||
					c.Advanced > 0 {
					fail("back by %s from %s to %s ran %+v", g,
						where(at), where(r.Stop), c)
				}
			}
			backs++
			if r.Reason == simdbg.ReasonEntry {
				break
			}
			if r.Stop.Cycle > at.Cycle || r.Stop.Cycle == at.Cycle &&
				!at.Boundary && r.Stop.Event >= at.Event {
				fail("back by %s from %s went to %s", g, where(at),
					where(r.Stop))
			}
		}
		check(r.Stop)
	}
	t.Logf("walk %d: %d states, %d steps back, at most %d cycles "+
		"replayed by one", walk, checked, backs, most)
}

// TestStepsUndo: at the end of a cycle, k steps forward by delta cycle
// or time step and k back return to it.
func TestStepsUndo(t *testing.T) {
	for _, name := range []string{"wait_forms", "delayed_attrs",
		"gc_heap", "postponed_attrs", "ports"} {
		o, ok := inline(t, portsTB, "tb"), true
		if name != "ports" {
			o, ok = options(t, design(t, name), 0)
		}
		if !ok {
			t.Fatal(name + " does not simulate")
		}
		for _, g := range []simdbg.Granularity{simdbg.ByDelta,
			simdbg.ByTime} {
			s := simdbg.Start(o)
			s.Encode()
			s.Entry()
			s.Step(simdbg.Next, simdbg.ByTime)
			var path []*simdbg.Stop
			for range 9 {
				path = append(path, s.Stop())
				if r := s.Step(simdbg.Next, g); r.Ended {
					t.Fatalf("%s ended by %s after %s", name, g,
						where(path[len(path)-1]))
				}
			}
			for i := len(path) - 1; i >= 0; i-- {
				r := s.Step(simdbg.StepBack, g)
				if where(r.Stop) != where(path[i]) ||
					!bytes.Equal(r.Stop.State(), path[i].State()) {
					t.Fatalf("%s: back by %s to %s, want %s", name, g,
						where(r.Stop), where(path[i]))
				}
			}
		}
	}
}
