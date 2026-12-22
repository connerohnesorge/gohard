package synth_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
)

// TestInferExport: the netlists of a design with state machines,
// multiply-adds and counters read back as the same hardware, and tell
// Yosys to keep the codes of every state register.
func TestInferExport(t *testing.T) {
	compared, machines := 0, 0
	for _, name := range corpus(t) {
		if rejects[name] != "" {
			continue
		}
		p := corpusProject(t, name)
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		if _, _, err := rtltest.Refines(d, d, 1, 100); err != nil {
			continue // a race of its own
		}
		for _, f := range []struct {
			name  string
			write func(*rtl.Design, export.Options) ([]byte, error)
			read  func([]byte) (*export.Netlist, error)
		}{
			{"rtlil", export.RTLIL, export.ReadRTLIL},
			{"json", export.JSON, export.ReadJSON},
		} {
			text, err := f.write(d, export.Options{})
			if err != nil {
				t.Fatalf("%s %s: %v", name, f.name, err)
			}
			n, err := f.read(text)
			if err != nil {
				t.Fatalf("%s %s: %v", name, f.name, err)
			}
			back, err := n.Design("", export.ReadOptions{})
			if err != nil {
				t.Fatalf("%s %s: %v", name, f.name, err)
			}
			if _, _, err := rtltest.Refines(d, back, 1, 200); err != nil {
				t.Errorf("%s %s: %v", name, f.name, err)
			}
			compared++
			if f.name != "rtlil" {
				continue
			}
			nets := map[string]bool{}
			for _, m := range d.Modules {
				for _, x := range m.Notes {
					if x.Kind == infer.NoteFSM {
						// A record is one wire.
						s, _, _ := strings.Cut(x.Subject, ".")
						nets[m.Name+" "+s] = true
					}
				}
			}
			got := strings.Count(string(text),
				`attribute \fsm_encoding "none"`)
			if got != len(nets) {
				t.Errorf("%s: %d wires keep their codes, want %d", name,
					got, len(nets))
			}
			machines += got
		}
	}
	if compared < 30 || machines < 10 {
		t.Errorf("%d netlists, %d state machines", compared, machines)
	}
}

// TestInferMapped: a design maps to no more hardware with the shapes
// than without them. That it maps to the same function is TestCorpus of
// package techmap, which reads the IR of the same examples.
func TestInferMapped(t *testing.T) {
	check := func(name string, prj project, top string) {
		prev := analyze(t, prj)
		plain, ds := synth.Elaborate(prev, synth.Plain(prj.options(top)))
		if plain == nil {
			t.Fatal(show(ds))
		}
		d, ds := synth.Elaborate(prev, prj.options(top))
		if d == nil {
			t.Fatal(show(ds))
		}
		for _, dsp := range []bool{false, true} {
			o := techmap.Options{DSP: dsp}
			_, was, err := techmap.Map(plain, o)
			if err != nil {
				if !strings.Contains(err.Error(), "different clocks") {
					t.Errorf("%s: %v", name, err)
				}
				continue
			}
			_, now, err := techmap.Map(d, o)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			sum := func(r *techmap.Report) string {
				return fmt.Sprintf("%d LUT4, %d FF, %d carries, %d RAMs, "+
					"%d DSPs, %d cells, depth %d, %.1f MHz", r.LUTs, r.FFs,
					r.Carries, r.BRAMs, r.DSPs, r.LogicCells, r.Timing.Depth,
					r.Timing.MHz())
			}
			if a, b := sum(was), sum(now); a != b {
				t.Logf("%s dsp=%v: %s; with shapes %s", name, dsp, a, b)
			}
			// The one more may be an address that starts at another
			// word with the same contents.
			if now.LogicCells > was.LogicCells+1 ||
				now.BRAMs < was.BRAMs || now.DSPs < was.DSPs ||
				now.Timing.Depth > was.Timing.Depth {
				t.Errorf("%s dsp=%v: the shapes cost hardware", name, dsp)
			}
		}
	}
	for _, name := range corpus(t) {
		if rejects[name] == "" {
			check(name, corpusProject(t, name), "top")
		}
	}
	p := neorv32(t)
	check("neorv32_cpu", p, "neorv32.neorv32_cpu")
	p.generics = generics(up5k)
	check("neorv32_top", p, "neorv32.neorv32_top")
}
