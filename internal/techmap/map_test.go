package techmap_test

import (
	"errors"
	"flag"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40"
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

// stimuli is how many random stimuli a design with a race gets. A fault
// can look like a race in a few of them, but not in all that show it.
const stimuli = 50

// agree is same for a design in which changes of one instant can race
// (rtltest.Raced). If the simulator and the netlist decide a race
// differently, that one stimulus says nothing. The design then gets
// more: each must agree or race, and one must agree. raced counts those
// that race.
func agree(gold, mapped *rtl.Design, seed uint64, steps int) (
	defined, unknown, raced int, err error,
) {
	defined, unknown, err = same(gold, mapped, seed, steps)
	if err == nil || errors.Is(err, rtltest.ErrClockX) {
		return defined, unknown, 0, err
	}
	gate, bad := inlined(mapped)
	if bad != nil {
		return 0, 0, 0, err
	}
	agreed, clockX, first := false, false, err
	for i := range uint64(stimuli) {
		s := seed + i<<32
		a, b, err := same(gold, mapped, s, steps)
		switch {
		case err == nil:
			agreed = true
			defined, unknown = defined+a, unknown+b
			continue
		case errors.Is(err, rtltest.ErrClockX):
			clockX = true
			continue
		}
		if _, _, err := rtltest.Refines(gold, gold, s,
			steps); err != nil {
			continue // a loop of the design that these inputs start
		}
		if race, bad := rtltest.Raced(gold, gate, s,
			steps); bad != nil || !race {
			return defined, unknown, raced, err
		}
		raced++
	}
	if !agreed && clockX {
		return defined, unknown, raced, rtltest.ErrClockX
	}
	if !agreed {
		return defined, unknown, raced,
			fmt.Errorf("no stimulus agrees: %w", first)
	}
	return defined, unknown, raced, nil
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

// plain maps a copy of d that change has made simpler and compares it.
// Only a clock that is still x excuses a mismatch.
func plain(d *rtl.Design, o techmap.Options, seed uint64,
	change func(*rtl.Reg),
) error {
	d, err := rtl.Decode(rtl.Encode(d))
	if err != nil {
		return err
	}
	for _, m := range d.Modules {
		for i := range m.Cells {
			if r := m.Cells[i].Reg; r != nil {
				change(r)
			}
		}
	}
	out, _, err := techmap.Map(d, o)
	if err != nil {
		return err
	}
	if _, _, err = same(d, out, seed, 60); errors.Is(err,
		rtltest.ErrClockX) {
		return nil
	}
	return err
}

// started gives a register a power-up value, so that a clock it makes
// is known.
func started(r *rtl.Reg) {
	r.InitFrom = rtl.InitDecl
	r.Init = rtl.Fill(r.D.Width(), rtl.Zero)
}

// synchronous makes an asynchronous load or reset a synchronous reset.
func synchronous(r *rtl.Reg) {
	if r.Clock == nil || r.Reset != rtl.ResetAsync &&
		r.Reset != rtl.ResetLoad {
		return
	}
	if r.Reset == rtl.ResetLoad {
		r.Load, r.Value = nil, rtl.Fill(r.D.Width(), rtl.One)
		if r.InitFrom == rtl.InitReset {
			r.InitFrom = rtl.InitDecl
		}
	}
	r.Reset = rtl.ResetSync
}

func random(t *testing.T, name string, n uint64, c rtltest.Config,
	o techmap.Options,
) {
	t.Helper()

	defined, unknown, clockX, loops, skipped, blocks := 0, 0, 0, 0, 0, 0
	races := 0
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
		a, b, raced, err := agree(d, out, seed, 60)
		if raced > 0 {
			t.Logf("%s %d: %d stimuli with a race", name, seed, raced)
			races++
			// The same design without what can race has no excuse.
			err = errors.Join(err, plain(d, o, seed, synchronous))
		}
		if errors.Is(err, rtltest.ErrClockX) {
			clockX++
			// From known values, and without asynchronous loads: one
			// that makes a clock edge races with what the clock samples.
			if err := plain(d, o, seed, func(r *rtl.Reg) {
				started(r)
				synchronous(r)
			}); err != nil {
				t.Errorf("%s %d, from known values: %v", name, seed, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %d: %v", name, seed, err)
		}
		defined, unknown = defined+a, unknown+b
	}
	if uint64(races) > n/100 {
		t.Errorf("%s: %d of %d designs have a race", name, races, n)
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

// TestUnknownClock: r0 has no power-up value, loads 1 at once and clocks
// r2. The netlist starts it at 0, so that r2 sees an edge.
func TestUnknownClock(t *testing.T) {
	const seed = 353
	d := rtltest.Random(seed, rtltest.Config{Clocks: true})
	rtltest.OneWriteClock(d)
	out, _, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := same(d, out, seed, 1); !errors.Is(err,
		rtltest.ErrClockX) {
		t.Error(err)
	}
	for i := range d.Module(d.Top).Cells {
		if r := d.Module(d.Top).Cells[i].Reg; r != nil &&
			r.InitFrom == rtl.InitNone {
			r.InitFrom = rtl.InitDecl
			r.Init = rtl.Fill(r.D.Width(), rtl.Zero)
		}
	}
	if out, _, err = techmap.Map(d, techmap.Options{}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := same(d, out, seed, 1); err != nil {
		t.Errorf("with every power-up value: %v", err)
	}
}

// TestRaces: three designs in which GoHard's simulator and the netlist
// decide a race differently. Each is one in the design: a run of the
// design itself gives what the netlist gives. A netlist with a fault is
// not excused by that.
func TestRaces(t *testing.T) {
	defined := rtltest.Config{Defined: true, Hier: true}
	for _, x := range []struct {
		name string // what races
		seed uint64
		c    rtltest.Config
	}{
		{"a load feeds the release of a reset at the clock edge", 157,
			defined},
		{"the same", 182, defined},
		{"a load of its own output, chosen by another load", 364,
			defined},
	} {
		d := rtltest.Random(x.seed, x.c)
		rtltest.OneWriteClock(d)
		calm(d, false)
		out, _, err := techmap.Map(d, techmap.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := same(d, out, x.seed, 60); err == nil {
			t.Errorf("%s: seed %d has no race any more", x.name, x.seed)
		}
		if _, _, raced, err := agree(d, out, x.seed, 60); err != nil ||
			raced == 0 {
			t.Errorf("%s: seed %d: %d races, %v", x.name, x.seed, raced,
				err)
		}
		// A fault shows if it fails where the right netlist agrees.
		var agrees []uint64
		for i := range uint64(stimuli) {
			s := x.seed + i<<32
			if _, _, err := same(d, out, s, 60); err == nil {
				agrees = append(agrees, s)
			}
		}
		shown, caught := 0, 0
		for k := range 15 {
			bad, _, err := techmap.Map(d, techmap.Options{})
			if err != nil {
				t.Fatal(err)
			}
			invert(bad, k)
			if !slices.ContainsFunc(agrees, func(s uint64) bool {
				_, _, err := same(d, bad, s, 60)
				return err != nil
			}) {
				continue
			}
			shown++
			if _, _, _, err := agree(d, bad, x.seed, 60); err != nil {
				caught++
			}
		}
		t.Logf("%s: %d of %d faults found", x.name, caught, shown)
		if caught < shown/2 || shown == 0 {
			t.Errorf("%s: %d of %d faults found", x.name, caught, shown)
		}
	}
}

// TestRaceExcuse: this fault looks like a race of the design in the first
// stimuli that show it, but the right netlist agrees in all.
func TestRaceExcuse(t *testing.T) {
	const seed = 22
	d := rtltest.Random(seed, rtltest.Config{Defined: true, Hier: true})
	rtltest.OneWriteClock(d)
	calm(d, false)
	out, _, err := techmap.Map(d, techmap.Eager(techmap.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, raced, err := agree(d, out, seed, 60); raced > 0 ||
		err != nil {
		t.Fatalf("the right netlist: %d races, %v", raced, err)
	}
	invert(out, 6)
	if _, _, raced, err := agree(d, out, seed, 60); err == nil {
		t.Errorf("a fault passes as %d races", raced)
	}
}

// invert inverts the table of LUT number k, counting around.
func invert(d *rtl.Design, k int) {
	var luts []*rtl.Instance
	for _, c := range d.Module(d.Top).Cells {
		if c.Inst != nil && c.Inst.Of == "SB_LUT4" {
			luts = append(luts, c.Inst)
		}
	}
	p := &luts[k*7%len(luts)].Params[0]
	b := []byte(p.Bits)
	for i := range b {
		b[i] ^= 1
	}
	p.Bits = rtl.Const(b)
}
