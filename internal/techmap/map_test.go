package techmap_test

import (
	"errors"
	"flag"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

// more multiplies the number of random designs and programs. Nightly
// runs have more (scripts/ci/techmap-seeds.sh); the named designs are in
// every run.
var more = flag.Uint64("techmap.more", 1,
	"times the usual number of random designs")

// inlined replaces the primitives of a mapped design by their models, so
// that rtltest.Refines can run it.
func inlined(d *rtl.Design) (*rtl.Design, error) {
	out := *d
	out.Modules = nil
	models := map[string]*rtl.Module{}
	for _, m := range d.Modules {
		if m.Kind != rtl.Logic {
			if !strings.HasPrefix(m.Name, "SB_") {
				out.Modules = append(out.Modules, m)
			}
			continue
		}
		n := *m
		n.Cells = append([]rtl.Cell(nil), m.Cells...)
		for i := range n.Cells {
			x := n.Cells[i].Inst
			if x == nil {
				continue
			}
			own := ""
			for _, c := range x.Conns {
				if x.Of == "SB_LUT4" && c.Port != "O" &&
					c.Sig.Same(x.Conns[4].Sig) {
					own = c.Port
				}
			}
			key := fmt.Sprint(x.Of, own, x.Params)
			if models[key] == nil {
				b, err := ice40.Model(x)
				if err != nil {
					return nil, err
				}
				if b == nil {
					continue
				}
				b.Name = fmt.Sprintf("%s#%d", x.Of, len(models))
				models[key] = b
				out.Modules = append(out.Modules, b)
			}
			y := *x
			y.Of, y.Params = models[key].Name, nil
			n.Cells[i].Inst = &y
		}
		out.Modules = append(out.Modules, &n)
	}
	return &out, nil
}

// same checks the agreement law between a design and its netlist.
func same(gold, mapped *rtl.Design, seed uint64, steps int) (
	defined, unknown int, err error,
) {
	if err := rtl.Validate(mapped); err != nil {
		return 0, 0, err
	}
	gate, err := inlined(mapped)
	if err != nil {
		return 0, 0, err
	}
	if err := rtl.Validate(gate); err != nil {
		return 0, 0, fmt.Errorf("with models: %w", err)
	}
	return rtltest.Refines(gold, gate, seed, steps)
}

func TestSingle(t *testing.T) {
	for _, k := range rtl.Kinds() {
		if !k.Comb() {
			continue
		}
		for seed := range 6 * *more {
			d := rtltest.Single(seed, k)
			out, _, err := techmap.Map(d, techmap.Options{})
			if err != nil {
				t.Fatalf("%s %d: %v", k, seed, err)
			}
			_, unknown, err := same(d, out, seed, 40)
			if err != nil || unknown > 0 {
				t.Errorf("%s %d: %d unknown, %v", k, seed, unknown, err)
				break
			}
		}
	}
}

// calm turns every asynchronous load into a reset if there are latches,
// or latch is true.
// The load becomes a latch too, so that if the inputs of both change at
// one instant the order of the changes can differ.
func calm(d *rtl.Design, latch bool) {
	for _, m := range d.Modules {
		for i := range m.Cells {
			latch = latch || m.Cells[i].Kind == rtl.Latch
		}
	}
	for _, m := range d.Modules {
		for i := range m.Cells {
			r := m.Cells[i].Reg
			if latch && r != nil && r.Reset == rtl.ResetLoad {
				r.Reset, r.Load = rtl.ResetAsync, nil
				r.Value = rtl.Fill(r.D.Width(), rtl.Zero)
				if r.InitFrom == rtl.InitReset {
					r.InitFrom = rtl.InitDecl
				}
			}
		}
	}
}

func random(t *testing.T, name string, n uint64, c rtltest.Config,
	o techmap.Options,
) {
	defined, unknown, clockX, loops, skipped, blocks := 0, 0, 0, 0, 0, 0
	for seed := range n {
		d := rtltest.Random(seed, c)
		rtltest.OneWriteClock(d)
		calm(d, false)
		if err := rtl.Validate(d); err != nil {
			t.Fatal(err)
		}
		if _, _, err := rtltest.Refines(d, d, seed, 60); err != nil {
			skipped++ // nothing to compare with
			continue
		}
		out, rep, err := techmap.Map(d, o)
		if err != nil {
			if c.Loops && strings.Contains(err.Error(), "loop") {
				loops++
				continue
			}
			t.Errorf("%s %d: %v", name, seed, err)
			continue
		}
		for _, x := range rep.Memories {
			if x.Why == "" {
				blocks++
			}
		}
		a, b, err := same(d, out, seed, 60)
		if errors.Is(err, rtltest.ErrClockX) {
			clockX++
			continue
		}
		if err != nil {
			t.Errorf("%s %d: %v", name, seed, err)
		}
		defined, unknown = defined+a, unknown+b
	}
	t.Logf("%s: %d designs, %d bits defined, %d unknown, "+
		"%d with an unknown clock, %d with a loop, "+
		"%d skipped, %d memories in blocks",
		name, n, defined, unknown, clockX, loops, skipped, blocks)
}

func TestRandom(t *testing.T) {
	for _, x := range []struct {
		name string
		n    uint64
		c    rtltest.Config
	}{
		{"logic", 50, rtltest.Config{}},
		{"defined", 50, rtltest.Config{Defined: true, Hier: true}},
		{"clocks", 35, rtltest.Config{Clocks: true}},
		{"mems", 50, rtltest.Config{Mems: true}},
		{"latches", 30, rtltest.Config{Latches: true}},
		{"tri", 30, rtltest.Config{Tri: true}},
		{"loops", 30, rtltest.Config{Loops: true}},
		{"all", 35, rtltest.All},
	} {
		random(t, x.name, x.n**more, x.c, techmap.Options{})
		random(t, x.name+" eager", x.n**more, x.c,
			techmap.Eager(techmap.Options{}))
		random(t, x.name+" folded", x.n/2**more, x.c,
			techmap.Folded(techmap.Options{}))
	}
}
