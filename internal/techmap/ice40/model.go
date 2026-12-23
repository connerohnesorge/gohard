package ice40

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// Model returns the behaviour of an instance of a cell, for
// cycle.Options.Models. It is an error if the cell has a setting that
// the model does not cover, and nil for a module that is no iCE40 cell.
func Model(n *rtl.Instance) (*rtl.Module, error) {
	name := n.Of
	if cells[name] == nil {
		return nil, nil
	}
	m, b := newModule(name)
	x := model{b: b, n: n}
	if name == "SB_IO" {
		// Pins may be open: the model reads only those of Pad.
		m = Pad()
		m.Kind = rtl.Logic
		b = rtl.NewBuilder(&rtl.Design{}, m)
		x.b = b
		for _, c := range n.Conns {
			if m.FindNet(c.Port) == 0 {
				p := slices.IndexFunc(cells[name],
					func(p port) bool { return p.name == c.Port })
				if p < 0 {
					return nil, fmt.Errorf("SB_IO has no pin %s", c.Port)
				}
				b.Port(c.Port, cells[name][p].dir, 1)
			}
		}
	}
	switch {
	case name == "SB_LUT4":
		x.lut()
	case name == "SB_CARRY":
		a, c, ci := x.in("I0"), x.in("I1"), x.in("CI")
		x.drive("CO", b.Or(b.And(a, c), b.And(ci, b.Or(a, c))))
	case name == "SB_GB":
		x.drive("GLOBAL_BUFFER_OUTPUT",
			x.in("USER_SIGNAL_TO_GLOBAL_BUFFER"))
	case name == "SB_IO":
		x.io()
	case name == "SB_MAC16":
		x.mac()
	case strings.HasPrefix(name, "SB_RAM40_4K"):
		x.ram(ramKinds[strings.TrimPrefix(name, "SB_RAM40_4K")])
	default:
		x.dff(dffShape(name))
	}
	if x.err != nil {
		return nil, fmt.Errorf("%s: %w", name, x.err)
	}
	return m, nil
}

type model struct {
	b   *rtl.Builder
	n   *rtl.Instance
	err error
}

func (x *model) in(name string) rtl.Sig {
	return x.b.M.Sig(x.b.M.FindNet(name))
}

func (x *model) drive(name string, s rtl.Sig) {
	x.b.Assign(x.b.M.FindNet(name), s)
}

func (x *model) failf(format string, a ...any) {
	if x.err == nil {
		x.err = fmt.Errorf(format, a...)
	}
}

// param returns a parameter in w bits, 0 if it is not set.
func (x *model) param(name string, w int) rtl.Const {
	p, ok := x.n.Param(name)
	switch {
	case !ok:
		return rtl.Fill(w, rtl.Zero)
	case p.Kind == rtl.ParamInt:
		return rtl.Uint(w, uint64(p.Int))
	case p.Kind == rtl.ParamBits:
		c, _ := rtl.C(p.Bits).Extend(w, false).Const()
		return c
	}
	x.failf("parameter %s is a string", name)
	return rtl.Fill(w, rtl.Zero)
}

func (x *model) flag(name string) bool { return x.param(name, 1) == "1" }

func (x *model) number(name string, w int) int {
	v, _ := x.param(name, w).Uint64()
	return int(v)
}

// lut is a table, or the latch that a table makes with one of its
// inputs on its own output.
func (x *model) lut() {
	b := x.b
	var pins [4]rtl.Sig
	own := -1
	out := rtl.NetID(0)
	for _, c := range x.n.Conns {
		if c.Port == "O" {
			out = c.Sig[0].Net
		}
	}
	for i := range pins {
		name := "I" + string(rune('0'+i))
		pins[i] = x.in(name)
		for _, c := range x.n.Conns {
			if c.Port == name && out != 0 && c.Sig[0].Net == out {
				own = i
			}
		}
	}
	table := rtl.C(x.param("LUT_INIT", 16))
	read := func() rtl.Sig {
		return b.Bmux(1, table, rtl.Cat(pins[3], pins[2], pins[1],
			pins[0]))
	}
	if own < 0 {
		x.drive("O", read())
		return
	}
	pins[own] = rtl.C("0")
	f0 := read()
	pins[own] = rtl.C("1")
	hold := b.And(read(), b.Not(f0))
	b.Latch(b.M.FindNet("O"), rtl.Reg{D: f0, En: b.Not(hold)})
}

func (x *model) dff(s shape) {
	r := rtl.Reg{
		Clock: x.in("C"), ClockNeg: s.neg, D: x.in("D"), Reset: s.kind,
		Init: "0", InitFrom: rtl.InitDecl,
	}
	if s.en {
		r.En = x.in("E")
	}
	if s.kind != rtl.ResetNone {
		r.Rst, r.Value = x.in(s.pin), "0"
		if s.value {
			r.Value = "1"
		}
		r.EnGatesReset = s.en && s.kind == rtl.ResetSync
	}
	x.b.Dff(x.b.M.FindNet("Q"), r)
}

// io covers the pin types that the mapper uses: an input without a
// register and no output, an output, or a tri-state output.
func (x *model) io() {
	b, t := x.b, x.param("PIN_TYPE", 6)
	pin := b.M.FindNet("PACKAGE_PIN")
	if n := b.M.FindNet("D_IN_1"); n != 0 {
		b.Assign(n, rtl.C("x"))
	}
	if t.Slice(0, 2) != "01" || x.flag("NEG_TRIGGER") {
		x.failf("PIN_TYPE %s has no model", t)
	}
	x.drive("D_IN_0", b.M.Sig(pin))
	switch t.Slice(2, 4) {
	case "0000":
	case "0110":
		b.Tribuf(b.M.Sig(pin), x.in("D_OUT_0"), rtl.C("1"))
	case "1010":
		b.Tribuf(b.M.Sig(pin), x.in("D_OUT_0"), x.in("OUTPUT_ENABLE"))
	default:
		x.failf("PIN_TYPE %s has no model", t)
	}
}

// ram is the block of 256 words of 16 bits. In the narrow modes the
// address bits above the eighth choose one bit of every group of 2, 4
// or 8. A word that is read and written at one edge reads as x: the
// data sheet promises nothing, though cells_sim.v gives the old data.
func (x *model) ram(neg [2]bool) {
	b := x.b
	clock := func(name string, neg bool) rtl.Sig {
		if neg {
			name += "N"
		}
		return x.in(name)
	}
	wmode, rmode := x.number("WRITE_MODE", 32), x.number("READ_MODE", 32)
	if wmode > 3 || rmode > 3 {
		x.failf("a mode above 3")
		return
	}
	waddr, raddr := x.in("WADDR"), x.in("RADDR")
	group := 1 << wmode
	wdata, mask := x.in("WDATA"), x.in("MASK")
	if wmode > 0 {
		on := b.Demux(rtl.C("1"), waddr.Slice(8, wmode))
		mask = rtl.Repeat(b.Not(on), 16/group)
		var data rtl.Sig
		for i := 0; i < 16; i += group {
			// The data pin of a group: 0, 1 or 3.
			data = rtl.Cat(rtl.Repeat(
				wdata.Slice(i+group/2-1, 1), group), data)
		}
		wdata = data
	}
	we := b.And(x.in("WE"), x.in("WCLKE"))
	re := b.And(x.in("RE"), x.in("RCLKE"))
	q := b.Net("q", 16)
	mem := rtl.Memory{
		Depth: 256, Width: 16, InitFrom: rtl.InitDecl,
		Writes: []rtl.WritePort{{
			Addr: waddr.Slice(0, 8), Data: wdata,
			En:    b.And(rtl.Repeat(we, 16), b.Not(mask)),
			Clock: clock("WCLK", neg[1]), ClockNeg: neg[1],
		}},
		Reads: []rtl.ReadPort{{
			Addr: raddr.Slice(0, 8), Data: q, En: re,
			Clock: clock("RCLK", neg[0]), ClockNeg: neg[0],
			Collide: []rtl.Collision{rtl.ReadX},
		}},
	}
	for i := range 16 {
		c := x.param("INIT_"+string("0123456789ABCDEF"[i]), 256)
		for k := range 16 {
			mem.Init = append(mem.Init, rtl.Word{
				Addr: 16*i + k, Data: c.Slice(16*k, 16),
			})
		}
	}
	b.Memory("mem", mem)
	data := b.M.Sig(q)
	if rmode > 0 {
		// cells_sim.v masks the word before its output register.
		on := b.Net("on", 1<<rmode)
		b.Dff(on, rtl.Reg{
			Clock: clock("RCLK", neg[0]), ClockNeg: neg[0],
			D:  b.Demux(rtl.C("1"), raddr.Slice(8, rmode)),
			En: re,
		})
		n := 1 << rmode
		var all rtl.Sig
		for i := 0; i < 16; i += n {
			bit := b.Unary(rtl.ReduceOr,
				b.And(data.Slice(i, n), b.M.Sig(on)))
			all = rtl.Cat(rtl.C(rtl.Fill(n-n/2, rtl.Zero)), bit,
				rtl.C(rtl.Fill(n/2-1, rtl.Zero)), all)
		}
		data = all
	}
	x.drive("RDATA", data)
}
