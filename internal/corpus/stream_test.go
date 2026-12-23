package corpus

import (
	"bytes"
	"reflect"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// simOptions are the simrun options of the main run of design name.
func simOptions(t *testing.T, name string) simrun.Options {
	t.Helper()
	m, read := loadManifest(t)
	d, ok := m.Design(name)
	if !ok {
		t.Fatalf("no design %s", name)
	}
	r := d.Runs()[0]
	src, err := r.Sources(read)
	if err != nil {
		t.Fatal(err)
	}
	res, cfg, err := r.Analyze(src)
	if err != nil {
		t.Fatal(err)
	}
	return simrun.Options{Result: res, Sim: cfg.Simulation,
		Testbench: r.Design.Testbench,
		Code:      r.Code(src, simrun.DefaultCode)}
}

// TestStreamBudgetHang (#73): budget_hang at 10 times its time budget
// records through the streaming writer with a bounded number of open
// entries, and its chunks answer every sampled lookup as the trace of
// the same run in memory does.
func TestStreamBudgetHang(t *testing.T) {
	o := simOptions(t, "budget_hang")
	o.Sim.TimeBudget *= 10
	want := simrun.Run(o).Trace
	fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
	w := trace.NewFileWriter(fsys, "/w/t.trace", trace.StreamOptions{})
	o.Stream = w.StreamWriter
	out := simrun.Run(o)
	if want == nil || !out.Recorded || out.Trace != nil {
		t.Fatalf("no trace: %v", out.Diagnostics)
	}
	// The chunk policy plus one delta cycle, where each signal changes
	// at most once.
	bound := trace.DefaultChunkEntries + len(want.Signals)
	if n := w.MaxOpen(); n > bound || len(want.Changes) <= bound {
		t.Errorf("%d of %d entries open, bound %d", n,
			len(want.Changes), bound)
	}
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	r, err := trace.Open(fsys, "/w/t.trace")
	if err != nil {
		t.Fatal(err)
	}
	if root, err := trace.Root(want); err != nil || root != r.Root() {
		t.Errorf("root %s, in memory %s (%v)", r.Root(), root, err)
	}
	rng := &env.SplitMix64{State: 73}
	for range 300 {
		p := want.Signals[env.Intn(rng, len(want.Signals))].Path
		at := trace.Time(env.Intn(rng, int(want.Header.End/1e6)+1)) * 1e6
		v, c, ok := want.ValueAt(p, at)
		gv, gc, gok, err := r.ValueAt(p, at)
		if err != nil || ok != gok || !gv.Equal(v) ||
			!reflect.DeepEqual(gc, c) {
			t.Fatalf("%s at %d: %v %v %v, want %v %v", p, at, gv, gok,
				err, v, ok)
		}
	}
	back, err := r.Trace()
	if err != nil || !bytes.Equal(trace.Encode(back),
		trace.Encode(want)) {
		t.Errorf("the chunks hold another trace (%v)", err)
	}
}

// TestChunkMemory (#73): the index of a trace and one full chunk take
// less than 64 MB.
func TestChunkMemory(t *testing.T) {
	o := simOptions(t, "budget_hang")
	o.Sim.TimeBudget = 200 * config.Microsecond
	fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
	w := trace.NewFileWriter(fsys, "/w/t.trace", trace.StreamOptions{})
	o.Stream = w.StreamWriter
	simrun.Run(o)
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	// Everything allocated to open the trace and load a chunk bounds
	// what stays live.
	res := testing.Benchmark(func(b *testing.B) {
		b.Helper()

		b.ReportAllocs()
		for range b.N {
			r, err := trace.Open(fsys, "/w/t.trace")
			if err != nil {
				b.Fatal(err)
			}
			if n := r.Chunks()[0].Changes; n <
				trace.DefaultChunkEntries {
				b.Fatalf("chunk of %d changes", n)
			}
			if _, _, ok, err := r.ValueAt("budget_hang_tb.clk",
				1); !ok || err != nil {
				b.Fatal(ok, err)
			}
		}
	})
	if n := res.AllocedBytesPerOp(); n == 0 || n > 64<<20 {
		t.Errorf("%d bytes allocated", n)
	} else {
		t.Logf("%d bytes allocated", n)
	}
}

// TestSeedsShareChunks (#73): a race-free design at 64 seeds stores each
// chunk once, and no seed differs from seed 0.
func TestSeedsShareChunks(t *testing.T) {
	o := simOptions(t, "gc_heap")
	fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
	chunks := 0
	for seed := range uint64(64) {
		w := trace.NewFileWriter(fsys, "/w/"+trace.FileName("tb", seed),
			trace.StreamOptions{ChunkEntries: 200, Inline: -1})
		o.Seed, o.Stream = seed, w.StreamWriter
		if out := simrun.Run(o); !out.Recorded {
			t.Fatalf("seed %d: %v", seed, out.Diagnostics)
		}
		if err := w.Commit(); err != nil {
			t.Fatal(err)
		}
		chunks = len(w.Chunks())
		es, err := fsys.ReadDir("/w/.gohard/traces/objects")
		if err != nil || len(es) != chunks || chunks < 5 {
			t.Fatalf("seed %d: %d objects of %d chunks (%v)", seed,
				len(es), chunks, err)
		}
	}
	t.Logf("%d chunks stored once for 64 seeds", chunks)
}

// TestStreamRaces: the race check of a streamed run reports what the
// check in memory reports, and nothing for a race-free design.
func TestStreamRaces(t *testing.T) {
	for _, name := range []string{"race_order", "wait_forms"} {
		o := simOptions(t, name)
		found := 0
		for seed := uint64(1); seed < 8; seed++ {
			o.Seed = seed
			o.Stream = trace.NewStreamWriter(trace.StreamOptions{})
			got := simrun.StreamRaces(o, simrun.Run(o))
			want := simrun.Races(o, []uint64{0, seed})
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s seed %d: %v, want %v", name, seed, got,
					want)
			}
			found += len(got)
		}
		if (found > 0) != (name == "race_order") {
			t.Errorf("%s: %d races", name, found)
		}
	}
	o := simOptions(t, "race_order")
	o.Seed = 1
	if ds := simrun.StreamRaces(o, simrun.Outcome{Seed: 1,
		Status: sim.Failed}); ds != nil {
		t.Errorf("a run without a trace: %v", ds)
	}
}

// TestStreamCoverage: a streamed run counts the coverage, PSL cover
// hits included, of the run in memory.
func TestStreamCoverage(t *testing.T) {
	for _, name := range []string{"psl_simple", "psl_named"} {
		o := simOptions(t, name)
		o.Coverage = true
		want := simrun.Run(o)
		o.Stream = trace.NewStreamWriter(trace.StreamOptions{})
		got := simrun.Run(o)
		if want.Coverage == nil ||
			!reflect.DeepEqual(got.Coverage, want.Coverage) {
			t.Errorf("%s: coverage differs", name)
		}
	}
}
