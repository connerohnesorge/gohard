package corpus

import (
	"path/filepath"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/diff"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
)

// firstClock is a std_logic-like scalar of t with a rising edge.
func firstClock(t *trace.Trace) string {
	level := make([]byte, len(t.Signals))
	for i := range t.Changes {
		c := &t.Changes[i]
		ty := t.SignalType(c.Signal)
		bits := tracemap.BitsOf(ty, t.ElemType(ty))
		if ty.Kind == trace.Array || bits == "" {
			continue
		}
		now := tracemap.Strong(bits[c.Value.Int])
		if level[c.Signal] == '0' && now == '1' && c.Time > 0 {
			return t.Signals[c.Signal].Path
		}
		level[c.Signal] = now
	}
	return ""
}

// TestDiffGoldens (#76): no golden trace of the corpus differs from
// itself, in any mode; one without signals is an error where only values
// are compared.
func TestDiffGoldens(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(repoRoot(t),
		"testdata/corpus/*/golden/trace.txt"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no goldens: %v", err)
	}
	read, clocks := reader(""), 0
	for _, p := range paths {
		data, err := read(p)
		if err != nil {
			t.Fatal(err)
		}
		x, err := trace.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		clk := firstClock(x)
		for _, o := range []diff.Options{{Mode: diff.Exact},
			{Mode: diff.Settled}, {Mode: diff.Gold}, {Mode: diff.Gate},
			{Mode: diff.Sampled, Clock: clk},
			{Mode: diff.Gold, Clock: clk},
			{Mode: diff.Gate, Clock: clk}} {
			if o.Mode == diff.Sampled && clk == "" {
				continue
			}
			if o.Mode == diff.Sampled {
				clocks++
			}
			o.Max = -1
			r, err := diff.Traces(x, x, o)
			if len(x.Signals) == 0 && o.Mode != diff.Exact {
				// prot_cond has only variables: no value to compare.
				if err == nil {
					t.Errorf("%s, %s: compared nothing, %+v", p, o.Mode, r)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s, %s: %v", p, o.Mode, err)
				continue
			}
			if !r.Same() || r.Signals != len(x.Signals) {
				t.Errorf("%s, %s: %+v", p, o.Mode, r)
			}
		}
	}
	if clocks < 10 {
		t.Errorf("only %d goldens have a clock", clocks)
	}
	t.Logf("%d goldens, %d with a clock", len(paths), clocks)
}

// TestDiffRace (#76): for each corpus design that races, the first
// divergence of two seeds in exact mode is at the entry FindRace starts
// from.
func TestDiffRace(t *testing.T) {
	m, _ := loadManifest(t)
	races := 0
	for _, d := range m.Designs {
		if !d.Has("races_by_design") {
			continue
		}
		o := simOptions(t, d.Name)
		run := func(seed uint64) (simrun.Outcome, sim.RaceRun) {
			o.Seed, o.Orders = seed, &sim.OrderLog{}
			out := simrun.Run(o)
			if out.Trace == nil {
				t.Fatalf("no trace: %v", out.Diagnostics)
			}
			return out, sim.RaceRun{Seed: seed, Trace: out.Trace,
				Orders: o.Orders.Orders}
		}
		first, a := run(0)
		for seed := uint64(1); seed < 8; seed++ {
			_, b := run(seed)
			race, found := sim.FindRace(first.Model, a, b)
			r, err := diff.Traces(a.Trace, b.Trace,
				diff.Options{Mode: diff.Exact})
			if err != nil {
				t.Fatal(err)
			}
			if found == r.Same() {
				t.Fatalf("%s, seed %d: race %v, diff %+v", d.Name, seed,
					found, r)
			}
			if !found {
				continue
			}
			races++
			x := r.Divergences[0]
			if x.Time != race.Now || x.Delta != race.Delta {
				t.Errorf("%s, seed %d: race at %d/%d, diff at %d/%d",
					d.Name, seed, race.Now, race.Delta, x.Time, x.Delta)
			}
		}
	}
	if races == 0 {
		t.Error("no race")
	}
}
