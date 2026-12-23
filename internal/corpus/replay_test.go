package corpus

import (
	"fmt"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/replay"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/diff"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
)

// TestSelfReplay (#100): a run of every corpus design, replayed into
// each unit its test bench instantiates, without the test bench, gives
// every signal of the unit the values it had, at seeds 0 to 3. The nets
// the test bench forces from outside are stimulus as well, so a map
// names them. A design that races by design depends on the order of all
// processes, those of the test bench too: only declaration order, seed
// 0, carries over.
func TestSelfReplay(t *testing.T) {
	m, _ := loadManifest(t)
	units := 0
	for _, d := range m.Designs {
		if !selectedDesign(d.Name) {
			continue
		}
		t.Run(d.Name, func(t *testing.T) {
			o := simOptions(t, d.Name)
			h := hier.Build(o.Result, hier.Options{
				Tops: []string{o.Testbench}})
			for _, in := range h.Tops[0].Children {
				if in.Kind != hier.KindEntity {
					continue
				}
				units++
				n := uint64(4)
				if d.Has("races_by_design") {
					n = 1
				}
				for seed := range n {
					t.Run(fmt.Sprintf("%s/%d", in.Path, seed),
						func(t *testing.T) { selfReplay(t, o, in, seed) })
				}
			}
		})
	}
	t.Logf("%d units", units)
}

// forcedNets are the nets below a unit that its test bench forces.
var forcedNets = map[string][]string{
	"force_ext_tb.dut": {"mid"}, "force_out_tb.dut": {"y"},
}

func selfReplay(t *testing.T, o simrun.Options, in *hier.Instance,
	seed uint64,
) {
	t.Helper()

	o.Seed = seed
	was := simrun.Run(o)
	if was.Trace == nil {
		t.Fatalf("no trace: %v", was.Diagnostics)
	}
	r, err := trace.TraceReader(was.Trace)
	if err != nil {
		t.Fatal(err)
	}
	top := string(in.Entity.Name)
	mp := &tracemap.Map{Scopes: []tracemap.Scope{
		{From: in.Path, To: top}}}
	for _, n := range forcedNets[in.Path] {
		mp.Names = append(mp.Names, tracemap.Name{NameMap: trace.NameMap{
			Signal: in.Path + "." + n, RTL: top + "." + n}})
	}
	o.Testbench = top
	for _, g := range in.Generics {
		if g.Known {
			o.Generics = append(o.Generics, hier.Override{
				Name: g.Decl.Text, Value: g.Value.Image()})
		}
	}
	o.Replay = &replay.Source{Trace: r, Name: "was.trace", Map: mp,
		Gaps: replay.Keep}
	now := simrun.Run(o)
	if now.Trace == nil {
		t.Fatalf("no replay: %v", now.Diagnostics)
	}
	if len(now.Trace.Signals) == 0 {
		return
	}
	rep, err := diff.Traces(now.Trace, was.Trace, diff.Options{
		Mode: diff.Settled, Map: mp, Max: 5})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range rep.Divergences {
		t.Errorf("%d: %s %+v\n\t%+v", x.Time, x.Kind, x.A, x.B)
	}
	if len(rep.OnlyA) > 0 {
		t.Errorf("not compared: %v", rep.OnlyA)
	}
	if rep.Signals != len(now.Trace.Signals) {
		t.Errorf("%d of %d signals compared", rep.Signals,
			len(now.Trace.Signals))
	}
	if t.Failed() {
		t.Logf("driven: %v; %v", now.Replay.Driven(), now.Diagnostics)
	}
}
