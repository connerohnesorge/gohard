package synth

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// infer names the hardware shapes that logic around a register spells
// (#77): a synchronous reset and the output register of a memory. Each
// rewrite keeps the behavior, also for unknown values: a register is as
// before at every edge.
type infer struct {
	m      *rtl.Module
	driver []rtl.CellID // of each net: the cell whose Y or read port
	uses   []int        // of each net
}

func inferRegs(m *rtl.Module) {
	f := &infer{m: m, driver: make([]rtl.CellID, len(m.Nets)),
		uses: make([]int, len(m.Nets))}
	use := func(s rtl.Sig) {
		for _, c := range s {
			f.uses[c.Net]++
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		use(m.Nets[i].Assign)
	}
	for _, p := range m.Ports {
		f.uses[p.Net]++
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Y != 0 {
			f.driver[c.Y] = rtl.CellID(i)
		}
		for _, s := range []rtl.Sig{c.A, c.B, c.C, c.S, c.Bus} {
			use(s)
		}
		if r := c.Reg; r != nil {
			for _, s := range []rtl.Sig{r.Clock, r.D, r.En, r.Rst,
				r.Load} {
				use(s)
			}
		}
		if c.Mem != nil {
			for _, r := range c.Mem.Reads {
				f.driver[r.Data] = rtl.CellID(i)
				use(r.Addr)
			}
			for _, w := range c.Mem.Writes {
				for _, s := range []rtl.Sig{w.Addr, w.Data, w.En,
					w.Clock} {
					use(s)
				}
			}
		}
		if c.Inst != nil {
			for _, x := range c.Inst.Conns {
				use(x.Sig)
			}
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		if c := &m.Cells[i]; c.Kind == rtl.Dff {
			f.syncReset(c.Reg)
			f.readReg(rtl.CellID(i))
		}
	}
}

// from returns the cell that drives all of s and nothing else, through
// the names of s; nil if there is none of kind k.
func (f *infer) from(s rtl.Sig, k rtl.Kind) *rtl.Cell {
	n, ok := f.net(s)
	if !ok {
		return nil
	}
	if c := f.m.Cell(f.driver[n]); f.driver[n] != 0 && c.Kind == k {
		return c
	}
	return nil
}

func (f *infer) net(s rtl.Sig) (rtl.NetID, bool) {
	n, ok := f.m.Whole(s)
	for range f.m.Nets { // an assignment loop ends too
		if !ok || f.m.Net(n).Assign == nil {
			break
		}
		n, ok = f.m.Whole(f.m.Net(n).Assign)
	}
	return n, ok
}

func (f *infer) same(a, b rtl.Sig) bool {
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
func (f *infer) syncReset(r *rtl.Reg) {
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

func constSig(s rtl.Sig) (rtl.Const, bool) {
	s = s.Norm()
	if len(s) != 1 || s[0].Net != 0 {
		return "", false
	}
	return s[0].Const, true
}

// readReg makes the register id the output register of the read port at
// its data input, which nothing else reads.
func (f *infer) readReg(id rtl.CellID) {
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
func (f *infer) forwards(x *rtl.Cell, m *rtl.Memory, n rtl.NetID,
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
