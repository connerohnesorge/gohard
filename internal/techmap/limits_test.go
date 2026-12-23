package techmap_test

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40"
)

// TestDeterministic: the netlist depends neither on the run nor on the
// order of the cells, and the design stays as it was.
func TestDeterministic(t *testing.T) {
	d := design(t, "neorv32_cpu")
	before := rtl.Encode(d)
	var first []byte
	r := rtltest.NewRand(7)
	for i := range 3 {
		out, _, err := techmap.Map(d, techmap.Options{})
		if err != nil {
			t.Fatal(err)
		}
		b := rtl.Encode(out)
		if i == 0 {
			if !bytes.Equal(rtl.Encode(d), before) {
				t.Error("Map changed its argument")
			}
			first = b
		} else if !bytes.Equal(b, first) {
			t.Errorf("run %d gives another netlist", i)
		}
		for _, m := range d.Modules {
			cs := m.Cells[1:]
			for k := range cs {
				j := k + r.Intn(len(cs)-k)
				cs[k], cs[j] = cs[j], cs[k]
			}
		}
	}
}

func TestErrors(t *testing.T) {
	cpu := design(t, "neorv32_cpu")
	for _, n := range []int{1, 100, 1000} {
		_, _, err := techmap.Map(cpu, techmap.Options{Limit: n})
		if err == nil {
			t.Errorf("limit %d: no error", n)
		}
	}
	m := rtl.NewModule("top")
	loop := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(loop, m)
	a, q := m.Sig(b.Port("a", rtl.In, 1)), b.Port("q", rtl.Out, 1)
	b.Assign(q, b.Not(b.And(a, m.Sig(q))))
	if err := rtl.Validate(loop); err != nil {
		t.Fatal(err)
	}
	if _, _, err := techmap.Map(loop, techmap.Options{}); err == nil ||
		!strings.Contains(err.Error(), "loop") {
		t.Errorf("a loop: %v", err)
	}
	if _, _, err := techmap.Map(&rtl.Design{Top: "none"},
		techmap.Options{}); err == nil {
		t.Error("no top module: no error")
	}
	if _, err := techmap.Estimate(&rtl.Design{Top: "none"},
		techmap.UP5K); err == nil {
		t.Error("estimate without a top module: no error")
	}
}

// TestEstimate checks a path against the sum of its delays.
func TestEstimate(t *testing.T) {
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	in := m.Sig(b.Port("in", rtl.In, 6))
	out := b.Port("out", rtl.Out, 1)
	x := b.Net("x", 6)
	b.Dff(x, rtl.Reg{Clock: clk, D: in})
	b.Dff(out, rtl.Reg{Clock: clk, D: b.Unary(rtl.ReduceXor, m.Sig(x))})
	for _, dev := range []techmap.Device{techmap.UP5K, techmap.HX1K} {
		_, rep, err := techmap.Map(d, techmap.Options{Device: dev})
		if err != nil {
			t.Fatal(err)
		}
		tm := rep.Timing
		if rep.LUTs != 2 || rep.FFs != 7 || tm.Depth != 2 || tm.Routed {
			t.Fatalf("%s: %+v", dev, rep)
		}
		get := func(from, to string) int {
			v, ok := ice40.Delay(dev.String(), "LogicCell40", from, to)
			if !ok {
				t.Fatalf("no delay from %s", from)
			}
			return v
		}
		logic := get("posedge:clk", "lcout")
		for i, s := range tm.Path[1:] {
			if s.Of == "SB_LUT4" {
				logic += get("in"+s.In[1:], "lcout")
			}
			if s.At != tm.Path[i].At+s.Wire+s.Logic {
				t.Errorf("%s: the steps do not add up at %s", dev, s.Cell)
			}
		}
		if tm.Period != logic+tm.Wire || tm.Wire <= 0 ||
			math.Abs(tm.MHz()*float64(tm.Period)-1e6) > 1 {
			t.Errorf("%s: period %d, logic %d, wires %d", dev, tm.Period,
				logic, tm.Wire)
		}
		if n := len(tm.Path); n != 4 || tm.Path[3].Of != "SB_DFF" ||
			tm.Path[3].At != tm.Period {
			t.Errorf("%s: path %+v", dev, tm.Path)
		}
		if len(tm.Ends) == 0 {
			t.Errorf("%s: no ends", dev)
		}
	}
}

// FuzzMap leaves derived clocks to TestRandom: a clock that is gated by
// a register of the same clock has a race in any netlist. So has a
// register that loads, without a clock, what it holds itself.
func FuzzMap(f *testing.F) {
	f.Add(uint64(1), uint8(0), uint8(0))
	f.Add(uint64(2), uint8(0xff), uint8(1))
	f.Add(uint64(3), uint8(0x24), uint8(7))
	f.Fuzz(func(t *testing.T, seed uint64, c, how uint8) {
		d := rtltest.Random(seed, rtltest.Config{
			Mems: c&1 != 0, Tri: c&2 != 0, Hier: c&4 != 0,
			Defined: c&16 != 0, Cells: int(c>>5) * 4,
		})
		rtltest.OneWriteClock(d)
		calm(d, true)
		if _, _, err := rtltest.Refines(d, d, seed, 40); err != nil {
			return
		}
		o := techmap.Options{DSP: how&1 != 0, Rounds: int(how >> 4)}
		if how&2 != 0 {
			o = techmap.Eager(o)
		}
		if how&4 != 0 {
			o.Device, o.DSP = techmap.HX1K, false
		}
		out, _, err := techmap.Map(d, o)
		if err != nil {
			if c&2 != 0 && strings.Contains(err.Error(), "loop") {
				return // a driver of a bus that reads the bus
			}
			t.Fatal(err)
		}
		if _, _, err := same(d, out, seed, 40); err != nil &&
			!errors.Is(err, rtltest.ErrClockX) {
			t.Fatal(err)
		}
	})
}

// TestBlackBox: an instance that the mapper does not know stays, with its
// pins on the same nets.
func TestBlackBox(t *testing.T) {
	core := rtl.NewModule("core")
	core.Kind = rtl.BlackBox
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{core, m}}
	c := rtl.NewBuilder(d, core)
	c.Port("a", rtl.In, 2)
	c.Port("y", rtl.Out, 2)
	b := rtl.NewBuilder(d, m)
	a := m.Sig(b.Port("a", rtl.In, 2))
	y, z := b.Port("y", rtl.Out, 2), b.Port("z", rtl.Out, 1)
	b.Instance("u", rtl.Instance{Of: "core", Conns: []rtl.Conn{
		{Port: "a", Sig: b.Not(a)}, {Port: "y", Dir: rtl.Out, Sig: m.Sig(y)},
	}})
	b.Assign(z, b.Unary(rtl.ReduceAnd, m.Sig(y)))
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	out, rep, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rtl.Validate(out); err != nil {
		t.Fatal(err)
	}
	if rep.LUTs != 3 || out.Module("core") == nil {
		t.Errorf("%d LUTs, want 3, or no black box", rep.LUTs)
	}
	// With a model in its place both must do the same.
	for _, x := range []*rtl.Design{d, out} {
		k := *x.Module("core")
		k.Kind = rtl.Logic
		k.Nets = append([]rtl.Net(nil), k.Nets...)
		k.Nets[k.FindNet("y")].Assign = k.Sig(k.FindNet("a"))
		for i := range x.Modules {
			if x.Modules[i].Name == "core" {
				x.Modules[i] = &k
			}
		}
	}
	if n, unknown, err := same(d, out, 1, 50); err != nil || unknown > 0 ||
		n == 0 {
		t.Errorf("%d bits, %d unknown: %v", n, unknown, err)
	}
}

// TestBlackBoxPorts: an output of a black box may drive a port, several
// ports, a part of one, or nothing. Every bit has one driver after it.
func TestBlackBoxPorts(t *testing.T) {
	core := rtl.NewModule("core")
	core.Kind = rtl.BlackBox
	c := rtl.NewBuilder(&rtl.Design{}, core)
	c.Port("a", rtl.In, 2)
	for _, n := range []string{"one", "two", "part", "none", "left"} {
		c.Port(n, rtl.Out, 2)
	}
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{core, m}}
	b := rtl.NewBuilder(d, m)
	a := m.Sig(b.Port("a", rtl.In, 2))
	one, x := b.Port("one", rtl.Out, 2), b.Port("x", rtl.Out, 2)
	y, part := b.Port("y", rtl.Out, 2), b.Port("part", rtl.Out, 4)
	two, some := b.Net("two", 2), b.Net("some", 2)
	none := b.Net("none", 2)
	out := func(port string, s rtl.Sig) rtl.Conn {
		return rtl.Conn{Port: port, Dir: rtl.Out, Sig: s}
	}
	b.Instance("u", rtl.Instance{Of: "core", Conns: []rtl.Conn{
		{Port: "a", Sig: a}, out("none", m.Sig(none)), out("one", m.Sig(one)),
		out("part", m.Sig(some)), out("two", m.Sig(two)),
	}})
	b.Assign(x, m.Sig(two))
	b.Assign(y, m.Sig(two))
	b.Assign(part, rtl.Cat(b.Not(a), m.Sig(some)))
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	got, _, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := rtl.Validate(got); err != nil {
		t.Fatal(err)
	}
	json, err := export.JSON(got, export.Options{Mapped: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range export.CheckJSON(json) {
		t.Error(bad)
	}
}
