package infer

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// registers names the shapes that logic around a register spells: a
// synchronous reset and the output register of a memory. Each rewrite
// keeps the behavior, also for unknown values: a register is as before
// at every edge.
type registers struct{ *index }

// Registers infers the synchronous resets and read ports of m. The
// registers that only watch a property stay as they are: a proof knows
// them by their attributes, and what clears one is no reset of the
// design.
func Registers(m *rtl.Module) {
	f := &registers{newIndex(m)}
	for i := 1; i < len(m.Cells); i++ {
		if c := &m.Cells[i]; c.Kind == rtl.Dff && !m.Watches(c.Y) {
			f.syncReset(c.Reg)
			f.readReg(rtl.CellID(i))
		}
	}
}

// from returns the cell that drives all of s and nothing else, through
// the names of s; nil if there is none of kind k.
func (f *registers) from(s rtl.Sig, k rtl.Kind) *rtl.Cell {
	n, ok := f.net(s)
	if !ok {
		return nil
	}
	if c := f.m.Cell(f.driver[n]); f.driver[n] != 0 && c.Kind == k {
		return c
	}
	return nil
}

func (f *registers) net(s rtl.Sig) (rtl.NetID, bool) {
	n, ok := f.m.Whole(s)
	for range f.m.Nets { // an assignment loop ends too
		if !ok || f.m.Net(n).Assign == nil {
			break
		}
		n, ok = f.m.Whole(f.m.Net(n).Assign)
	}
	return n, ok
}

func (f *registers) same(a, b rtl.Sig) bool {
	x, ok := f.net(a)
	y, ok2 := f.net(b)
	return ok && ok2 && x == y ||
		slices.Equal(a.Norm(), b.Norm())
}

// syncReset turns a constant arm of the multiplexer at the data input
// into a reset at the clock edge. The enable of
//
//	if rst = '1' then q <= "0000"; elsif en = '1' then q <= d; end if;
//
// is rst or en: the reset has priority then.
func (f *registers) syncReset(r *rtl.Reg) {
	if r.Reset != rtl.ResetNone {
		return
	}
	x := f.from(r.D, rtl.Mux)
	if x == nil {
		return
	}
	value, isConst := constSig(x.B)
	d, low := x.A, false
	if !isConst {
		value, isConst = constSig(x.A)
		d, low = x.B, true
	}
	if !isConst || unknown(value) {
		return
	}
	if _, all := constSig(d); all {
		return // a register of two constants: logic
	}
	r.Reset, r.Value, r.D = rtl.ResetSync, value, d
	r.Rst, r.RstLow = x.S, low
	if len(r.En) > 0 {
		r.EnGatesReset = true
		if or := f.from(r.En, rtl.Or); or != nil && !low {
			switch {
			case f.same(or.A, x.S):
				r.En, r.EnGatesReset = or.B, false
			case f.same(or.B, x.S):
				r.En, r.EnGatesReset = or.A, false
			}
		}
	}
	if r.InitFrom != rtl.InitNone && r.Init == value {
		r.InitFrom = rtl.InitReset
	}
}

func unknown(c rtl.Const) bool {
	return strings.Trim(string(c), "x") == ""
}

func constSig(s rtl.Sig) (rtl.Const, bool) {
	s = s.Norm()
	if len(s) != 1 || s[0].Net != 0 {
		return "", false
	}
	return s[0].Const, true
}

// readReg makes the register id the output register of the read port at
// its data input, which nothing else reads.
func (f *registers) readReg(id rtl.CellID) {
	reg := f.m.Cell(id)
	r := reg.Reg
	if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad ||
		r.RstLow || r.EnGatesReset {
		return
	}
	data := r.D
	collide := rtl.ReadOld
	var forward *rtl.Cell
	c := f.from(data, rtl.Mem)
	if c == nil {
		// The register behind a variable: the word just written passes
		// the memory.
		if forward = f.from(data, rtl.Mux); forward == nil {
			return
		}
		data, collide = forward.A, rtl.ReadNew
		if c = f.from(data, rtl.Mem); c == nil {
			return
		}
	}
	n, ok := f.m.Whole(data)
	if !ok || f.uses[n] != 1 || f.m.Net(n).Assign != nil {
		return
	}
	if forward != nil {
		y, ok := f.m.Whole(r.D)
		if !ok || f.uses[y] != 1 || !f.forwards(forward, c.Mem, n, r) {
			return
		}
	}
	for i := range c.Mem.Reads {
		p := &c.Mem.Reads[i]
		if p.Data != n {
			continue
		}
		p.Data, p.Clock, p.ClockNeg = reg.Y, r.Clock, r.ClockNeg
		p.En, p.Rst, p.Value, p.Init = r.En, r.Rst, r.Value, r.Init
		p.Srcs = append(p.Srcs, reg.Srcs...)
		p.Collide = make([]rtl.Collision, len(c.Mem.Writes))
		for k := range p.Collide {
			p.Collide[k] = collide
		}
		f.driver[reg.Y], f.driver[n] = f.driver[n], 0
		f.m.RemoveCell(id)
		return
	}
}

// forwards reports whether x picks the word that the memory's only write
// port writes at the clock edge of r, if it is the one read into n.
func (f *registers) forwards(x *rtl.Cell, m *rtl.Memory, n rtl.NetID,
	r *rtl.Reg,
) bool {
	if len(m.Writes) != 1 {
		return false
	}
	w := &m.Writes[0]
	if !f.same(w.Clock, r.Clock) || w.ClockNeg != r.ClockNeg ||
		!f.same(w.Data, x.B) {
		return false
	}
	en := w.En.Slice(0, 1)
	for i := 1; i < w.En.Width(); i++ {
		if !slices.Equal(w.En.Slice(i, 1).Norm(), en.Norm()) {
			return false
		}
	}
	hit := x.S
	if and := f.from(x.S, rtl.And); and != nil {
		switch {
		case f.same(and.A, en):
			hit = and.B
		case f.same(and.B, en):
			hit = and.A
		default:
			return false
		}
	} else if e, ok := constSig(en); !ok || e != "1" {
		return false
	}
	eq := f.from(hit, rtl.Eq)
	if eq == nil {
		return false
	}
	for _, p := range m.Reads {
		if p.Data == n {
			return f.same(eq.A, w.Addr) && f.same(eq.B, p.Addr) ||
				f.same(eq.B, w.Addr) && f.same(eq.A, p.Addr)
		}
	}
	return false
}

// OwnReset reports whether the synchronous reset of the register id
// depends on the register: "if cnt = 9 then cnt <= 0" is one for the
// hardware, but the VHDL has no reset there.
func OwnReset(m *rtl.Module, id rtl.CellID) bool {
	return newIndex(m).ownReset(id)
}

func (x *index) ownReset(id rtl.CellID) bool {
	c := x.m.Cell(id)
	if c.Kind != rtl.Dff || c.Reg.Reset != rtl.ResetSync {
		return false
	}
	seen := map[rtl.NetID]bool{}
	var work []rtl.NetID
	add := func(s rtl.Sig) {
		for _, k := range x.r.Sig(s) {
			if k.Net != 0 && !seen[k.Net] {
				seen[k.Net] = true
				work = append(work, k.Net)
			}
		}
	}
	for add(c.Reg.Rst); len(work) > 0; {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		if n == c.Y {
			return true
		}
		if d := x.driver[n]; d != 0 && x.m.Cell(d).Kind.Comb() {
			x.m.Cell(d).Inputs(func(_ string, s *rtl.Sig) { add(*s) })
		}
	}
	return false
}

// NamedReset reports whether the net s is called a reset. A register has
// a synchronous reset for any condition that gives it a constant, such
// as "if start = '1' then cnt <= last".
func NamedReset(m *rtl.Module, s rtl.Sig) bool {
	for _, b := range []rtl.SigBit{s.Bits()[0],
		rtl.NewResolver(m).Bit(s.Bits()[0])} {
		if b.Net == 0 {
			continue
		}
		n := strings.ToLower(m.Net(b.Net).Name)
		if strings.Contains(n, "rst") || strings.Contains(n, "reset") {
			return true
		}
	}
	return false
}

// Starts reports which of the registers ids get a constant from a net
// that is called a reset, of whichever level: by their reset, or by
// their logic, into which a reset of one bit disappears. steps bounds
// the work; a register that it does not suffice for counts as started.
func Starts(m *rtl.Module, ids []rtl.CellID, steps int) map[rtl.CellID]bool {
	out := map[rtl.CellID]bool{}
	var left []rtl.CellID
	for _, id := range ids {
		r := m.Cell(id).Reg
		if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad ||
			r.Reset == rtl.ResetSync && NamedReset(m, r.Rst) {
			out[id] = true
		} else {
			left = append(left, id)
		}
	}
	if len(left) == 0 {
		return out
	}
	x := newIndex(m)
	for i := 1; i < len(m.Nets) && len(left) > 0; i++ {
		s := m.Sig(rtl.NetID(i))
		if m.Nets[i].Name == "" || m.Nets[i].Width != 1 ||
			x.r.Sig(s).Bits()[0].Net == 0 || !NamedReset(m, s) {
			continue
		}
		for _, on := range []tri{tri1, tri0} {
			c := &cofactor{x: x, fixed: map[rtl.SigBit]tri{},
				memo: map[rtl.SigBit]value{}, steps: &steps}
			c.fix(s.Bits()[0], on)
			for _, id := range left {
				r := m.Cell(id).Reg
				loads := len(r.En) == 0 || c.sig(r.En)[0].v == tri1
				for _, v := range c.sig(r.D) {
					loads = loads && (v.v == tri0 || v.v == tri1)
				}
				if loads || steps <= 0 {
					out[id] = true
				}
			}
		}
	}
	return out
}
