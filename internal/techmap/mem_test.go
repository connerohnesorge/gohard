package techmap_test

import (
	"errors"
	"fmt"
	"strconv"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// randomMemory returns a design with one memory whose shape, ports and
// contents are a function of the seed.
func randomMemory(seed uint64) *rtl.Design {
	r := rtltest.NewRand(seed)
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	aw := 1 + r.Intn(4)
	if r.Bool(3) {
		aw = 8 + r.Intn(4)
	}
	depth := 1 << aw
	if r.Bool(3) {
		depth -= r.Intn(depth / 2)
	}
	w := 1 + r.Intn(20)
	// Few address bits change, so that ports meet.
	addr := func(name string) rtl.Sig {
		n := min(aw, 2)
		s := m.Sig(b.Port(name, rtl.In, n))
		hi := rtl.C(r.Const(aw-n, "01"))
		if aw > n && r.Bool(2) {
			hi = rtl.Cat(m.Sig(b.Port(name+"h", rtl.In, 1)),
				rtl.C(rtl.Fill(aw-n-1, rtl.Zero)))
		}
		return rtl.Cat(hi, s)
	}
	bit := func(name string) rtl.Sig {
		return m.Sig(b.Port(name, rtl.In, 1))
	}
	x := rtl.Memory{Depth: depth, Width: w}
	wa := addr("wa")
	for i := range r.Intn(3) {
		en := rtl.Repeat(bit(fmt.Sprintf("we%d", i)), w)
		if r.Bool(2) && w > 1 {
			en = rtl.Cat(rtl.Repeat(bit(fmt.Sprintf("wf%d", i)), w-1),
				en.Slice(0, 1))
		}
		if r.Bool(4) { // some bits are always written, or never
			en = rtl.Cat(rtl.C(r.Const(1, "01")), en.Slice(0, w-1))
		}
		x.Writes = append(x.Writes, rtl.WritePort{
			Addr: wa, Data: m.Sig(b.Port(fmt.Sprintf("wd%d", i), rtl.In, w)),
			En: en, Clock: clk,
		})
	}
	kind := rtl.Collision(r.Intn(3))
	for i := range 1 + r.Intn(2) {
		n := strconv.Itoa(i)
		q := b.Port("q"+n, rtl.Out, w)
		p := rtl.ReadPort{Addr: addr("ra" + n), Data: q}
		switch r.Intn(3) {
		case 0: // a register behind a combinational port
			p.Data = b.Net("raw"+n, w)
			y := b.Net("reg"+n, w)
			reg := rtl.Reg{Clock: clk, D: m.Sig(p.Data)}
			if r.Bool(2) {
				reg.En = bit("re" + n)
			}
			if r.Bool(2) {
				reg.Reset, reg.Rst = rtl.ResetSync, bit("rr"+n)
				reg.Value = r.Const(w, "01")
				reg.RstLow = r.Bool(2)
				reg.EnGatesReset = len(reg.En) > 0 && r.Bool(2)
			}
			if r.Bool(2) {
				reg.Init, reg.InitFrom = r.Const(w, "01"), rtl.InitDecl
			}
			b.Dff(y, reg)
			b.Assign(q, m.Sig(y))
		case 1: // a registered address
			next := p.Addr
			a := b.Net("ar"+n, aw)
			reg := rtl.Reg{Clock: clk, D: next}
			if r.Bool(2) {
				reg.Init, reg.InitFrom = r.Const(aw, "01"), rtl.InitDecl
			}
			b.Dff(a, reg)
			p.Addr = m.Sig(a)
		default:
			p.Clock = clk
			if r.Bool(2) {
				p.En = bit("re" + n)
			}
			if r.Bool(2) {
				p.Rst, p.Value = bit("rr"+n), r.Const(w, "01")
			}
			if r.Bool(3) {
				p.Init = r.Const(w, "01")
			}
			for range x.Writes {
				p.Collide = append(p.Collide, kind)
			}
		}
		x.Reads = append(x.Reads, p)
	}
	if r.Bool(2) || len(x.Writes) == 0 {
		x.InitFrom = rtl.InitDecl
		for a := range depth {
			if !r.Bool(8) {
				x.Init = append(x.Init, rtl.Word{
					Addr: a, Data: r.Const(w, "01"),
				})
			}
		}
		if len(x.Init) == 0 {
			x.InitFrom = rtl.InitNone
		}
	}
	b.Memory("mem", x)
	return d
}

func TestMemories(t *testing.T) {
	blocks, defined, unknown := 0, 0, 0
	for seed := range 200 * *more {
		d := randomMemory(seed)
		if err := rtl.Validate(d); err != nil {
			t.Fatalf("%d: %v", seed, err)
		}
		for _, o := range []techmap.Options{
			techmap.Eager(techmap.Options{}), {}, // small ones: registers
		} {
			out, rep, err := techmap.Map(d, o)
			if err != nil {
				t.Errorf("%d: %v", seed, err)
				continue
			}
			if rep.BRAMs > 0 {
				blocks++
			}
			a, b, err := same(d, out, seed, 150)
			if err != nil {
				t.Errorf("%d: %v", seed, err)
			}
			defined, unknown = defined+a, unknown+b
		}
	}
	t.Logf("%d designs with blocks, %d bits defined, %d unknown",
		blocks, defined, unknown)
	if blocks < 250 || unknown > 0 {
		t.Error("too few blocks, or unknown bits")
	}
}

// TestMemoryTooLarge: a memory that must become more registers than the
// device has is an error at its source, not a netlist nobody can place.
func TestMemoryTooLarge(t *testing.T) {
	for _, depth := range []int{128, 256} {
		m := rtl.NewModule("top")
		d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
		b := rtl.NewBuilder(d, m)
		in := func(name string, w int) rtl.Sig {
			return m.Sig(b.Port(name, rtl.In, w))
		}
		b.Srcs = []rtl.Span{{File: 1, Start: 3, End: 4}}
		d.Files = []rtl.File{{Path: "a.vhd"}}
		a := in("a", 8)
		b.Memory("mem", rtl.Memory{
			Depth: depth, Width: 8,
			Writes: []rtl.WritePort{{
				Addr: a, Data: in("d", 8), Clock: in("clk", 1),
				En: rtl.Repeat(in("we", 1), 8),
			}},
			Reads: []rtl.ReadPort{{Addr: a, Data: b.Port("q", rtl.Out, 8)}},
		})
		out, rep, err := techmap.Map(d, techmap.Options{
			Device: techmap.HX1K,
		})
		if depth == 256 {
			var at *techmap.SourceError
			if !errors.As(err, &at) || len(at.Srcs) != 1 {
				t.Errorf("%d words: %v", depth, err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if x := rep.Memories; len(x) != 1 || x[0].Small || x[0].Why == "" {
			t.Errorf("%d words: %+v", depth, x)
		}
		if _, _, err := same(d, out, 1, 40); err != nil {
			t.Error(err)
		}
	}
}
