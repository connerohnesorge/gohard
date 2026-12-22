package cycle_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
)

// design returns a design of one module that f fills.
func design(f func(b *rtl.Builder, m *rtl.Module)) *rtl.Design {
	m := rtl.NewModule("t")
	d := &rtl.Design{Top: "t", Modules: []*rtl.Module{m}}
	f(rtl.NewBuilder(d, m), m)
	return d
}

func want(t *testing.T, m *cycle.Machine, net string, c rtl.Const) {
	t.Helper()
	if got := m.Get(m.Program().Net(net)); got != c {
		t.Errorf("%s = %s, want %s", net, got, c)
	}
}

func settle(t *testing.T, m *cycle.Machine) {
	t.Helper()
	if err := m.Settle(); err != nil {
		t.Fatal(err)
	}
}

// TestLatchPowerUp: a latch that starts closed keeps its power-up
// value, alone and in a combinational cycle.
func TestLatchPowerUp(t *testing.T) {
	d := design(func(b *rtl.Builder, m *rtl.Module) {
		en, in := b.Port("en", rtl.In, 1), b.Port("d", rtl.In, 4)
		q, r := b.Port("q", rtl.Out, 4), b.Port("r", rtl.Out, 4)
		b.Latch(q, rtl.Reg{
			D: m.Sig(in), En: m.Sig(en),
			Init: "1010", InitFrom: rtl.InitDecl,
		})
		b.Latch(r, rtl.Reg{
			D: b.Xor(m.Sig(r), m.Sig(in)), En: m.Sig(en),
			Init: "0110", InitFrom: rtl.InitDecl,
		})
	})
	p := compile(t, d, cycle.Options{})
	m := p.New()
	m.SetUint(p.Net("en"), 0)
	m.SetUint(p.Net("d"), 3)
	settle(t, m)
	want(t, m, "q", "1010")
	want(t, m, "r", "0110")
	m.SetUint(p.Net("en"), 1)
	settle(t, m)
	want(t, m, "q", "0011")
	// An enable that stays unknown keeps what D and the value share.
	m = p.New()
	m.SetUint(p.Net("d"), 3)
	settle(t, m)
	want(t, m, "q", "x01x")
}

// TestTick: the first Tick of a clock that was never set is an edge,
// and ticking something else is an error.
func TestTick(t *testing.T) {
	d := design(func(b *rtl.Builder, m *rtl.Module) {
		clk, in := b.Port("clk", rtl.In, 1), b.Port("d", rtl.In, 4)
		q := b.Port("q", rtl.Out, 4)
		b.Dff(q, rtl.Reg{D: m.Sig(in), Clock: m.Sig(clk)})
	})
	p := compile(t, d, cycle.Options{})
	m := p.New()
	m.SetUint(p.Net("d"), 3)
	if err := m.Tick(p.Net("clk")); err != nil {
		t.Fatal(err)
	}
	want(t, m, "q", "0011")
	for _, net := range []string{"q", "d", "nowhere"} {
		if m.Tick(p.Net(net)) == nil {
			t.Errorf("%s ticks", net)
		}
	}
}

// TestFreeInitRead: the output register of a read port is freed like
// any other register, whatever the memory's words are.
func TestFreeInitRead(t *testing.T) {
	d := design(func(b *rtl.Builder, m *rtl.Module) {
		clk, rst := b.Port("clk", rtl.In, 1), b.Port("rst", rtl.In, 1)
		q, r := b.Port("q", rtl.Out, 1), b.Port("r", rtl.Out, 1)
		b.Memory("mem", rtl.Memory{
			Depth: 2, Width: 1,
			Reads: []rtl.ReadPort{
				{Addr: rtl.C("0"), Data: q, Clock: m.Sig(clk), Init: "1"},
				{
					Addr: rtl.C("0"), Data: r, Clock: m.Sig(clk),
					Rst: m.Sig(rst), Value: "1", Init: "1",
				},
			},
		})
	})
	for _, x := range []struct {
		free bool
		q    rtl.Const
	}{{false, "1"}, {true, "x"}} {
		m := compile(t, d, cycle.Options{FreeInit: x.free}).New()
		settle(t, m)
		want(t, m, "q", x.q)
		want(t, m, "r", "1")
	}
}

// TestStateHasNoZ: a register or memory word reads as x where its
// power-up value is z: only tri nets float (docs/semantics.md, Q2).
func TestStateHasNoZ(t *testing.T) {
	d := design(func(b *rtl.Builder, m *rtl.Module) {
		clk := b.Port("clk", rtl.In, 1)
		q, r := b.Port("q", rtl.Out, 2), b.Port("r", rtl.Out, 2)
		b.Dff(q, rtl.Reg{
			D: m.Sig(q), Clock: m.Sig(clk),
			Init: "z1", InitFrom: rtl.InitDecl,
		})
		b.Memory("mem", rtl.Memory{
			Depth: 1, Width: 2, Reads: []rtl.ReadPort{
				{Addr: rtl.C("0"), Data: r},
			},
			Init: []rtl.Word{{Data: "0z"}}, InitFrom: rtl.InitDecl,
		})
	})
	p := compile(t, d, cycle.Options{})
	m := p.New()
	settle(t, m)
	want(t, m, "q", "x1")
	want(t, m, "r", "0x")
	m.SetState(p.Net("q"), "0z")
	m.SetWord(p.Module().FindCell("mem"), 0, "z1")
	settle(t, m)
	want(t, m, "q", "0x")
	want(t, m, "r", "x1")
}

// TestMemoryDerivedClock: a clocked read port is an asynchronous read
// and a register, also when its clock is a register that changes with
// the write.
func TestMemoryDerivedClock(t *testing.T) {
	d := design(func(b *rtl.Builder, m *rtl.Module) {
		clk, in := b.Port("clk", rtl.In, 1), b.Port("d", rtl.In, 4)
		q1, q2 := b.Port("q1", rtl.Out, 4), b.Port("q2", rtl.Out, 4)
		div, now := b.Net("div", 1), b.Net("now", 4)
		b.Dff(div, rtl.Reg{
			D: b.Not(m.Sig(div)), Clock: m.Sig(clk),
			Init: "0", InitFrom: rtl.InitDecl,
		})
		b.Memory("mem", rtl.Memory{
			Depth: 1, Width: 4,
			Init: []rtl.Word{{Data: "0001"}}, InitFrom: rtl.InitDecl,
			Writes: []rtl.WritePort{{
				Addr: rtl.C("0"), Data: m.Sig(in), En: rtl.C("1111"),
				Clock: m.Sig(clk),
			}},
			Reads: []rtl.ReadPort{
				{
					Addr: rtl.C("0"), Data: q1, Clock: m.Sig(div),
					Collide: []rtl.Collision{rtl.ReadOld},
				},
				{Addr: rtl.C("0"), Data: now},
			},
		})
		b.Dff(q2, rtl.Reg{D: m.Sig(now), Clock: m.Sig(div)})
	})
	p := compile(t, d, cycle.Options{})
	m := p.New()
	m.SetUint(p.Net("d"), 7)
	if err := m.Tick(p.Net("clk")); err != nil {
		t.Fatal(err)
	}
	want(t, m, "now", "0111")
	want(t, m, "q1", "0001")
	want(t, m, "q2", "0001")
}

// TestStorageLimit: a short text cannot ask for a lot of memory.
func TestStorageLimit(t *testing.T) {
	big := design(func(b *rtl.Builder, m *rtl.Module) {
		q := b.Port("q", rtl.Out, 1)
		b.Memory("mem", rtl.Memory{
			Depth: rtl.MaxMemBits, Width: 1,
			Reads: []rtl.ReadPort{{Addr: rtl.C("0"), Data: q}},
		})
	})
	wide := design(func(b *rtl.Builder, _ *rtl.Module) {
		b.Port("a", rtl.In, 64*100)
	})
	for _, x := range []struct {
		d     *rtl.Design
		limit int
		ok    bool
	}{{big, 0, false}, {wide, 99, false}, {wide, 100, true}} {
		if err := rtl.Validate(x.d); err != nil {
			t.Fatal(err)
		}
		_, err := cycle.Compile(x.d, "t", cycle.Options{Limit: x.limit})
		if (err == nil) != x.ok {
			t.Errorf("limit %d: %v", x.limit, err)
		}
	}
}

// TestWideLoop: a cycle that passes one bit on per evaluation settles
// if it is of a sensible width, and is cut off with x if it is not.
func TestWideLoop(t *testing.T) {
	for _, x := range []struct {
		width int
		top   rtl.Const
	}{{4096, "1"}, {rtl.MaxWidth, "x"}} {
		d := design(func(b *rtl.Builder, m *rtl.Module) {
			in, q := b.Port("d", rtl.In, 1), b.Net("q", x.width)
			b.Cell(rtl.Cell{
				Kind: rtl.Or, B: rtl.C(rtl.Fill(x.width, rtl.Zero)),
				A: rtl.Cat(m.Sig(q).Slice(0, x.width-1), m.Sig(in)),
			}, q, 0)
		})
		p := compile(t, d, cycle.Options{})
		m := p.New()
		m.SetUint(p.Net("d"), 1)
		settle(t, m)
		got := m.Get(p.Net("q"))
		if got[:1] != x.top || got[len(got)-9:] != "111111111" {
			t.Errorf("%d bits: %s...%s", x.width, got[:1],
				got[len(got)-9:])
		}
	}
}
