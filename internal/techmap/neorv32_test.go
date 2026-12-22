package techmap_test

import (
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

func design(t testing.TB, name string) *rtl.Design {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".rtl")
	if err != nil {
		t.Fatal(err)
	}
	d, err := rtl.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// instruction makes up the n-th instruction that a core fetches. The
// first ones load every register.
func instruction(r *rtltest.Rand, n int) uint32 {
	reg := func() uint32 { return uint32(r.Intn(32)) }
	imm := uint32(r.Intn(1 << 12))
	rd, a, b, f := reg(), reg(), reg(), uint32(r.Intn(8))
	if n < 40 {
		return imm<<20 | uint32(n%32)<<7 | 0x13 // addi xn, x0, imm
	}
	switch r.Intn(12) {
	case 0, 1: // register operations
		f7 := uint32(0)
		if (f == 0 || f == 5) && r.Bool(2) {
			f7 = 0x20
		}
		return f7<<25 | b<<20 | a<<15 | f<<12 | rd<<7 | 0x33
	case 2: // immediate operations
		if f == 1 || f == 5 {
			imm &= 31
		}
		return imm<<20 | a<<15 | f<<12 | rd<<7 | 0x13
	case 3: // lui and auipc
		return uint32(r.Uint64())&^0xfff | rd<<7 |
			[]uint32{0x37, 0x17}[r.Intn(2)]
	case 4: // loads, also misaligned
		f = []uint32{0, 1, 2, 4, 5}[r.Intn(5)]
		return imm<<20 | a<<15 | f<<12 | rd<<7 | 0x03
	case 5, 6, 7: // stores show the registers on the bus
		return imm>>5<<25 | b<<20 | a<<15 | uint32(r.Intn(3))<<12 |
			imm&31<<7 | 0x23
	case 8: // branches
		f = []uint32{0, 1, 4, 5, 6, 7}[r.Intn(6)]
		return b<<20 | a<<15 | f<<12 | 8<<7 | 0x63
	case 9: // jumps
		if r.Bool(2) {
			return imm<<20 | a<<15 | rd<<7 | 0x67
		}
		return uint32(r.Uint64())&^0xfff | rd<<7 | 0x6f
	case 10: // the registers of the trap handler
		csr := []uint32{0x300, 0x304, 0x305, 0x340, 0x341, 0x342, 0x343,
			0x344}[r.Intn(8)]
		return csr<<20 | a<<15 | uint32(1+r.Intn(3))<<12 | rd<<7 | 0x73
	}
	return []uint32{
		0x73, 0x100073, 0x30200073, 0x0f, 0x100f, // ecall to fence.i
		uint32(r.Uint64()),
	}[r.Intn(6)]
}

// A core is one of two processors that run side by side.
type core struct {
	p    *cycle.Program
	m    *cycle.Machine
	outs []rtl.NetID
}

func newCore(d *rtl.Design, o cycle.Options) (*core, error) {
	p, err := cycle.Compile(d, d.Top, o)
	if err != nil {
		return nil, err
	}
	c := &core{p: p, m: p.New()}
	m := d.Module(d.Top)
	for _, x := range m.Ports {
		if x.Dir != rtl.In {
			c.outs = append(c.outs, p.Net(m.Nets[x.Net].Name))
		}
	}
	return c, nil
}

// runCores runs random instructions on neorv32_cpu and its netlist, with memories
// that answer after some cycles, as the first of the two asks, and
// compares all outputs in every cycle under the agreement law.
func runCores(gold *rtl.Design, mapped *rtl.Design, seed uint64,
	cycles int,
) (defined, unknown int, err error) {
	a, err := newCore(gold, cycle.Options{})
	if err != nil {
		return 0, 0, err
	}
	b, err := newCore(mapped, cycle.Options{Models: ice40.Model})
	if err != nil {
		return 0, 0, err
	}
	fetched, data := 0, map[uint64]uint32{}
	r := rtltest.NewRand(seed)
	set := func(name string, v rtl.Const) {
		a.m.Set(a.p.Net(name), v)
		b.m.Set(b.p.Net(name), v)
	}
	for _, n := range []string{
		"clk_i", "rstn_i", "msi_i", "mei_i", "mti_i", "dbi_i",
	} {
		set(n, "0")
	}
	set("firq_i", rtl.Fill(16, rtl.Zero))
	set("mtime_i", rtl.Fill(64, rtl.Zero))
	idle := rtl.Fill(34, rtl.Zero)
	type port struct {
		req, rsp string
		wait     int
		answer   rtl.Const
	}
	bus := []*port{
		{"ibus_req_o", "ibus_rsp_i", -1, idle},
		{"dbus_req_o", "dbus_rsp_i", -1, idle},
	}
	for _, p := range bus {
		set(p.rsp, idle)
	}
	for t := range cycles {
		switch {
		case t%600 == 5:
			set("rstn_i", "1")
		case t%600 == 0:
			// Also in the middle of what the core does.
			set("rstn_i", "0")
			bus[0].wait, bus[1].wait = -1, -1
		}
		if t > 1000 && r.Bool(200) {
			set([]string{"msi_i", "mei_i", "mti_i"}[r.Intn(3)],
				r.Const(1, "01"))
		}
		if err := errors.Join(a.m.Settle(), b.m.Settle()); err != nil {
			return 0, 0, err
		}
		for i, o := range a.outs {
			x, y := a.m.Get(o), b.m.Get(b.outs[i])
			for k := range x {
				switch {
				case x[k] == 'x':
				case y[k] == 'x':
					unknown++
				case x[k] != y[k]:
					return 0, 0, fmt.Errorf("step %d: %s is %s, want %s",
						t, a.p.Module().Nets[o].Name, y, x)
				default:
					defined++
				}
			}
		}
		for i, p := range bus {
			// meta 5, addr 32, data 32, ben 4, stb, rw, ...
			q := a.m.Get(a.p.Net(p.req))
			addr, _ := q[5:37].Uint64()
			if p.wait--; q[73] == '1' {
				p.wait = r.Intn(3) / 2
				w, ok := data[addr&0xffc]
				if !ok {
					w = uint32(r.Uint64())
					data[addr&0xffc] = w
				}
				if i == 0 {
					w = instruction(r, fetched)
					fetched++
				} else if v, ok := q[37:69].Uint64(); ok && q[74] == '1' {
					data[addr&0xffc] = uint32(v)
				}
				fault := rtl.Const("0")
				if r.Bool(50) {
					fault = "1"
				}
				p.answer = "1" + fault + rtl.Uint(32, uint64(w))
			}
		}
		for _, clk := range []rtl.Const{"1", "0"} {
			set("clk_i", clk)
			if err := errors.Join(a.m.Settle(), b.m.Settle()); err != nil {
				return 0, 0, err
			}
			for _, p := range bus {
				if p.wait == 0 {
					set(p.rsp, p.answer)
				} else {
					set(p.rsp, idle)
				}
			}
		}
	}
	return defined, unknown, nil
}

// The counts of synth_ice40 (Yosys 0.72) for the same RTLIL.
const (
	yosysLUTs = 1718
	yosysFFs  = 753
	yosysRAMs = 4
)

func TestNEORV32(t *testing.T) {
	d := design(t, "neorv32_cpu")
	out, rep, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d LUTs, %d registers, %d carries, %d RAMs, "+
		"%d logic cells, depth %d, %.1f MHz", rep.LUTs, rep.FFs,
		rep.Carries, rep.BRAMs, rep.LogicCells, rep.Timing.Depth,
		rep.Timing.MHz())
	if 100*rep.LUTs > 115*yosysLUTs || rep.FFs != yosysFFs ||
		rep.BRAMs != yosysRAMs {
		t.Error("the netlist is worse than that of Yosys")
	}
	if rep.Unsourced > 0 {
		t.Errorf("%d cells have no source", rep.Unsourced)
	}
	for _, s := range rep.Timing.Path {
		if len(s.Srcs) == 0 {
			t.Errorf("%s on the longest path has no source", s.Cell)
		}
	}
	cycles := 2500
	for seed := range *more {
		defined, unknown, err := runCores(d, out, seed, cycles)
		if err != nil || unknown > 0 {
			t.Errorf("seed %d: %d unknown, %v", seed, unknown, err)
		}
		t.Logf("seed %d: %d bits compared", seed, defined)
	}
	caught, all := 0, 20
	r := rtltest.NewRand(1)
	for i := range all {
		bad := inject(t, out, faults[i%6], r)
		if _, _, err := runCores(d, bad, uint64(i%3), 2000); err != nil {
			caught++
		}
	}
	t.Logf("%d of %d faults caught", caught, all)
	if 2*caught < all {
		t.Error("the programs find too few faults")
	}
}
