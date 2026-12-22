package infer

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// readAddresses merges the register in front of the address of a
// combinational read port into the port: q <= mem(addr) with addr a
// register becomes a clocked read of what the register loads. The port
// then shows a word written at the same edge, as mem(addr) did.
//
// The word at addr also changes when it is written later, so the port
// must read again at every edge: the register may have no enable unless
// the memory is a ROM, and every write must be at the same clock edge.
// An asynchronous reset of the address has no equivalent.
func readAddresses(m *rtl.Module) {
	x := newIndex(m)
	for i := 1; i < len(m.Cells); i++ {
		if m.Cells[i].Mem == nil {
			continue
		}
		for k := range m.Cells[i].Mem.Reads {
			x.readAddress(rtl.CellID(i), k)
		}
	}
}

func (x *index) readAddress(id rtl.CellID, k int) {
	mem := x.m.Cell(id).Mem
	p := &mem.Reads[k]
	if len(p.Clock) > 0 {
		return
	}
	// The address may be the register with constant bits around it.
	addr := x.r.Sig(p.Addr)
	reg := rtl.CellID(0)
	for _, c := range addr {
		if c.Net == 0 {
			continue
		}
		d := x.driver[c.Net]
		if d == 0 || x.m.Cell(d).Kind != rtl.Dff || reg != 0 && d != reg ||
			x.m.Watches(c.Net) {
			return
		}
		reg = d
	}
	if reg == 0 {
		return
	}
	r := *x.m.Cell(reg).Reg
	if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad ||
		len(r.En) > 0 && (len(mem.Writes) > 0 ||
			r.Reset != rtl.ResetNone) {
		return
	}
	for _, w := range mem.Writes {
		if !x.same(w.Clock, r.Clock) || w.ClockNeg != r.ClockNeg {
			return
		}
	}
	y := x.m.Cell(reg).Y
	// at replaces the bits of the register in the address by those of s.
	at := func(s rtl.Sig) rtl.Sig {
		var parts []rtl.Sig
		for _, c := range addr {
			if c.Net == y {
				parts = append(parts, s.Slice(c.Lo, c.Width))
			} else {
				parts = append(parts, rtl.Sig{c})
			}
		}
		slices.Reverse(parts)
		return rtl.Cat(parts...)
	}
	next := at(r.D)
	if r.Reset == rtl.ResetSync {
		b := rtl.NewBuilder(nil, x.m)
		b.Srcs, b.Scope = x.m.Cell(reg).Srcs, x.m.Cell(reg).Scope
		b.Hint = x.m.Net(p.Data).Name
		rst, zero := at(rtl.C(r.Value)), next
		if r.RstLow {
			rst, zero = zero, rst
		}
		next = b.Mux(r.Rst, rst, zero)
		x.driver = append(x.driver, make([]rtl.CellID,
			len(x.m.Nets)-len(x.driver))...)
	}
	p.Addr, p.Clock, p.ClockNeg, p.En = next, r.Clock, r.ClockNeg, r.En
	p.Srcs = rtl.MergeSrcs(p.Srcs, x.m.Cell(reg).Srcs)
	p.Collide = make([]rtl.Collision, len(mem.Writes))
	for i := range p.Collide {
		p.Collide[i] = rtl.ReadNew
	}
	if r.InitFrom == rtl.InitNone {
		return
	}
	first, _ := at(rtl.C(r.Init)).Const()
	if a, ok := first.Uint64(); ok {
		for _, w := range mem.Init {
			if uint64(w.Addr) == a && w.Data.Defined() {
				p.Init = w.Data
			}
		}
	}
}
