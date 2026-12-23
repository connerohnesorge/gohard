package synth_test

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/nettrace"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/synth/synthtest"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/diff"
)

// netlistTrace runs d with the inputs of the simulation tr.
func netlistTrace(t testing.TB, tr *trace.Trace, d *rtl.Design, dut string,
	texts rtl.Texts,
) (*trace.Trace, *nettrace.Report) {
	t.Helper()
	x, rep, err := nettrace.Record(tr, d, nettrace.Options{DUT: dut,
		Models: ice40.Model, Texts: texts, Inputs: []trace.Input{
			{Kind: trace.InputIR, Name: d.Top, SHA256: d.Hash()},
		}})
	if err != nil {
		t.Fatal(err)
	}
	return x, rep
}

// compareTraces returns the pairs that were compared, and the first
// difference after a design has left its reset. An unknown bit of the
// VHDL matches anything (docs/semantics.md, Q6).
func compareTraces(t testing.TB, a, b *trace.Trace) (int, string) {
	t.Helper()
	streams := b.Header.Streams
	if len(streams) == 0 {
		streams = []trace.Stream{{}}
	}
	pairs, first := 0, ""
	for _, s := range streams {
		o := diff.Options{Mode: diff.Gold, Clock: s.Name, Max: 1 << 20}
		if s.Name != "" {
			// A stream of falling edges.
			v, _, ok := a.ValueAt(s.Name, s.Offset)
			o.Falling = ok && v.Logic() == '0'
		}
		rep, err := diff.Traces(a, b, o)
		if err != nil {
			t.Fatal(err)
		}
		pairs += rep.Signals
		for _, x := range rep.Divergences {
			if x.Time >= synthtest.WarmUp && first == "" {
				first = fmt.Sprintf("%+v", x)
			}
		}
	}
	return pairs, first
}

// TestNetlistTrace: for each corpus design and some random ones, `trace
// diff --mode gold` finds the trace of the netlist, and of the mapped
// one, the same as the simulation.
func TestNetlistTrace(t *testing.T) {
	check := func(t *testing.T, name string, p project, d *rtl.Design) {
		t.Helper()
		tr := record(t, p, d, 2, 100)
		x, _ := netlistTrace(t, tr, d, "synth_tb.dut", nil)
		pairs, bad := compareTraces(t, tr, x)
		if pairs == 0 {
			t.Error("nothing was compared")
		}
		if (bad != "") != (differs[name] != "") {
			t.Errorf("difference %q, want it: %v", bad,
				differs[name] != "")
		}
		m, _, err := techmap.Map(d, techmap.Options{})
		if err != nil {
			return // three-state logic inside, for example
		}
		x, _ = netlistTrace(t, tr, m, "synth_tb.dut", nil)
		_, bad = compareTraces(t, tr, x)
		if name == "hierarchy-ok" &&
			m.Module(m.Top).FindNet("shared_bus") > 0 {
			// An iCE40 has no bus inside that nothing drives. If the
			// bus is only in the LUTs behind it, nothing may differ.
			if !strings.Contains(bad, "shared_bus Value:ZZZZ") {
				t.Errorf("mapped: difference %q, want ZZZZ", bad)
			}
		} else if bad != "" && differs[name] == "" {
			t.Errorf("mapped: %s", bad)
		}
	}
	for _, name := range corpus(t) {
		if rejects[name] != "" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := corpusProject(t, name)
			check(t, name, p, p.lower(t, "top"))
		})
	}
	for seed := range uint64(12) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			p := file(synthtest.Design(seed))
			check(t, "", p, p.lower(t, "top"))
		})
	}
}

// TestNetlistTraceFixture: the committed trace of a corpus design with
// encoded state machines is what the IR does, and equals the simulation
// of the VHDL at the edges of its clock.
func TestNetlistTraceFixture(t *testing.T) {
	const dir = "testdata/netlist-sim"
	tb, err := os.ReadFile(dir + "/tb.vhd")
	if err != nil {
		t.Fatal(err)
	}
	p := corpusProject(t, "fsm-encoding")
	d := p.lower(t, "top")
	text := map[string]*span.Index{}
	for _, f := range p.files {
		text[f.Path] = span.NewIndex(f.Text)
	}
	p.files = append(p.files, sema.Source{Path: "tb.vhd", Text: tb})
	tr := simulateTop(t, p, "tb")
	x, rep := netlistTrace(t, tr, d, "tb.dut",
		func(id span.FileID) *span.Index { return text[d.FilePath(id)] })
	if rep.Event != "" {
		t.Fatal(rep.Event)
	}
	files := map[string]*trace.Trace{}
	for name, x := range map[string]*trace.Trace{
		"rtl.trace": tr, "netlist.trace": x,
	} {
		f := filepath.Join(dir, name)
		got := trace.Encode(x)
		if *update {
			if err := os.WriteFile(f, got, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			n, a, b, _ := trace.FirstDiff(got, want)
			t.Errorf("%s:%d: got %q, want %q (-update)", f, n, a, b)
		}
		if files[name], err = trace.Decode(want); err != nil {
			t.Fatal(err)
		}
	}
	r, err := diff.Traces(files["rtl.trace"], files["netlist.trace"],
		diff.Options{Mode: diff.Sampled, Clock: "tb.dut.clk"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Same() || r.Signals < 15 || r.SamplesA != 40 ||
		r.SamplesB != 40 || len(r.OnlyB) > 0 {
		t.Errorf("%+v", r)
	}
	for _, s := range r.OnlyA {
		if strings.HasPrefix(s, "tb.dut.") {
			t.Errorf("%s is not in the netlist's trace", s)
		}
	}
}
