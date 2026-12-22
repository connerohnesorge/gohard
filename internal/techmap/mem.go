package techmap

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/gates"
)

const (
	ramWidth  = 16      // of the widest mode, which has 256 words
	softLimit = 1 << 20 // gates that small memories may become
)

// library40 collects the primitives that a design uses.
type library40 struct{ used map[string]bool }

func (l *library40) use(name string) string {
	l.used[name] = true
	return name
}

// ffUse is one place where a register loads a net's bit.
type ffUse struct {
	cell rtl.CellID
	bit  int
}

// A memMapper turns the memories of a flat module into block RAMs, or
// into registers.
type memMapper struct {
	d    *rtl.Design
	m    *rtl.Module
	b    *rtl.Builder
	lib  *library40
	res  *rtl.Resolver
	rep  *Report
	tune tune
	load map[rtl.SigBit][]ffUse // registers that load a bit
	read map[rtl.SigBit]bool    // bits that something else reads
	ff   map[rtl.SigBit]ffUse   // the register that drives a bit
}

// memories maps every memory of the flat design d, which it changes.
func memories(d *rtl.Design, lib *library40, rep *Report, t tune) (
	*rtl.Design, error,
) {
	x := memMapper{
		d: d, m: d.Module(d.Top), lib: lib, rep: rep, tune: t,
	}
	any := false
	for _, id := range gates.ByName(x.m) {
		if x.m.Cells[id].Kind != rtl.Mem {
			continue
		}
		any = true
		if err := x.memory(id); err != nil {
			return nil, fmt.Errorf("%s: %w", x.m.Cells[id].Name, err)
		}
	}
	if !any {
		return d, nil
	}
	return gates.Memories(d, softLimit)
}

// index finds what drives and reads the bits. Every merge changes it.
func (x *memMapper) index() {
	m := x.m
	x.res = rtl.NewResolver(m)
	x.load = map[rtl.SigBit][]ffUse{}
	x.read = map[rtl.SigBit]bool{}
	x.ff = map[rtl.SigBit]ffUse{}
	other := func(s rtl.Sig) {
		for _, b := range s.Bits() {
			x.read[x.res.Bit(b)] = true
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Kind != rtl.Dff {
			c.Inputs(func(_ string, s *rtl.Sig) { other(*s) })
			continue
		}
		for k, b := range c.Reg.D.Bits() {
			b = x.res.Bit(b)
			u := ffUse{rtl.CellID(i), k}
			x.load[b] = append(x.load[b], u)
			x.ff[rtl.SigBit{Net: c.Y, Bit: k}] = u
		}
		for _, s := range []rtl.Sig{
			c.Reg.Clock, c.Reg.En, c.Reg.Rst, c.Reg.Load,
		} {
			other(s)
		}
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.Out {
			other(m.Sig(p.Net))
		}
	}
}

func (x *memMapper) memory(id rtl.CellID) error {
	old := x.m.Cells[id].Mem
	mem := *old
	mem.Reads = slices.Clone(old.Reads)
	mem.Writes = slices.Clone(old.Writes)
	x.b = rtl.NewBuilder(x.d, x.m)
	c := x.m.Cells[id]
	x.b.Scope, x.b.Hint, x.b.Srcs = c.Scope, c.Name, c.Srcs
	x.joinWrites(&mem)
	x.res = rtl.NewResolver(x.m)
	note := func(as string, why string) {
		x.rep.Memories = append(x.rep.Memories, MemoryUse{
			Name: c.Name, Depth: mem.Depth, Width: mem.Width, As: as,
			Why: why, Srcs: c.Srcs,
		})
	}
	x.m.Cells[id].Mem = &mem
	bits := mem.Depth * mem.Width
	soft := func(why string) error {
		x.holdAddresses(&mem)
		note("registers", why)
		have := x.rep.Device.registers()
		if len(mem.Writes) == 0 || bits <= have {
			return nil
		}
		return &SourceError{c.Srcs, fmt.Errorf("%d by %d bits cannot "+
			"be in block RAM, because %s, and the %s has only %d "+
			"registers", mem.Depth, mem.Width, why, x.rep.Device, have)}
	}
	if len(mem.Writes) > 1 {
		return soft("it has more than one write port")
	}
	blocks := x.layout(&mem).blocks()
	switch {
	case len(mem.Writes) > 0 && bits <= x.tune.ramSmall*blocks,
		len(mem.Writes) == 0 && bits <= x.tune.romSmall:
		err := soft("it is small")
		uses := x.rep.Memories
		uses[len(uses)-1].Small = true
		return err
	}
	for i := range mem.Reads {
		if len(mem.Reads[i].Clock) > 0 {
			continue
		}
		if x.index(); !x.outputReg(&mem, i) && !x.addressReg(&mem, i) {
			return soft("a read port has no register")
		}
	}
	if len(mem.Writes) > 0 {
		x.collisions(&mem)
	}
	x.m.RemoveCell(id)
	n := 0
	for i := range mem.Reads {
		n += x.port(&mem, i)
	}
	note(fmt.Sprintf("%d SB_RAM40_4K", n), "")
	return nil
}

func (x *memMapper) same(a, b rtl.Sig) bool {
	return x.res.Sig(a).Same(x.res.Sig(b))
}

// joinWrites makes one write port of those with the same clock and
// address, such as one for every byte.
func (x *memMapper) joinWrites(m *rtl.Memory) {
	x.res = rtl.NewResolver(x.m)
	var out []rtl.WritePort
	from := make([]int, len(m.Writes))
	for i, w := range m.Writes {
		// Only the port before keeps the order of the writes.
		n := len(out) - 1
		if n < 0 || !x.same(w.Addr, out[n].Addr) ||
			!x.same(w.Clock, out[n].Clock) ||
			w.ClockNeg != out[n].ClockNeg {
			from[i], out = len(out), append(out, w)
			continue
		}
		p := &out[n]
		from[i] = n
		a, b := p.En.Bits(), w.En.Bits()
		da, db := p.Data.Bits(), w.Data.Bits()
		zero := rtl.SigBit{Const: rtl.Zero}
		for k := range a {
			switch {
			case x.res.Bit(b[k]) == zero:
			case x.res.Bit(a[k]) == zero:
				a[k], da[k] = b[k], db[k]
			default:
				one := func(b rtl.SigBit) rtl.Sig {
					return rtl.FromBits([]rtl.SigBit{b})
				}
				da[k] = x.b.Mux(one(b[k]), one(db[k]), one(da[k])).Bits()[0]
				a[k] = x.b.Or(one(a[k]), one(b[k])).Bits()[0]
			}
		}
		p.En, p.Data = rtl.FromBits(a), rtl.FromBits(da)
		p.Srcs = rtl.MergeSrcs(p.Srcs, w.Srcs)
	}
	if len(out) == len(m.Writes) {
		return
	}
	// A read port may see old data of one port and new data of another
	// that is now the same: then leave them apart.
	all := make([][]rtl.Collision, len(m.Reads))
	for i, r := range m.Reads {
		if len(r.Clock) == 0 {
			continue
		}
		c := slices.Repeat([]rtl.Collision{rtl.ReadX}, len(out))
		for k, j := range from {
			if v := r.Collide[k]; v != rtl.ReadX {
				if c[j] != rtl.ReadX && c[j] != v {
					return
				}
				c[j] = v
			}
		}
		all[i] = c
	}
	for i := range m.Reads {
		m.Reads[i].Collide = all[i]
	}
	m.Writes = out
}

// split takes the given bits away from a register, which keeps the
// rest. What drives them then is by.
func (x *memMapper) split(uses []ffUse, by rtl.Sig) {
	m := x.m
	take := map[ffUse]rtl.SigBit{}
	bits := by.Bits()
	var cells []rtl.CellID
	for i, u := range uses {
		if u.cell == 0 {
			continue
		}
		take[u] = bits[i]
		if !slices.Contains(cells, u.cell) {
			cells = append(cells, u.cell)
		}
	}
	for _, id := range cells {
		c := m.Cells[id]
		n := m.Nets[c.Y]
		out := make([]rtl.SigBit, n.Width)
		var keep []int
		for k := range out {
			b, ok := take[ffUse{id, k}]
			if out[k] = b; !ok {
				keep = append(keep, k)
			}
		}
		if len(keep) > 0 {
			q := m.AddNet(rtl.Net{
				Name: x.b.Name(n.Name + "$rest"), Width: len(keep),
				Meta: n.Meta,
			})
			r := *c.Reg
			pick := func(c rtl.Const) rtl.Const {
				if c == "" {
					return ""
				}
				w := make([]byte, len(keep))
				for i, k := range keep {
					w[len(w)-1-i] = c.Bit(k).String()[0]
				}
				return rtl.Const(w)
			}
			gather := func(s rtl.Sig) rtl.Sig {
				if len(s) == 0 {
					return nil
				}
				all, w := s.Bits(), []rtl.SigBit(nil)
				for _, k := range keep {
					w = append(w, all[k])
				}
				return rtl.FromBits(w)
			}
			r.D, r.Load = gather(r.D), gather(r.Load)
			r.Value, r.Init = pick(r.Value), pick(r.Init)
			for i, k := range keep {
				out[k] = rtl.SigBit{Net: q, Bit: i}
			}
			m.Cells[id].Reg, m.Cells[id].Y = &r, q
		} else {
			m.RemoveCell(id)
		}
		m.Nets[c.Y].Assign = rtl.FromBits(out)
	}
}

// outputReg moves the register behind the combinational read port i into
// the port, if nothing else reads the data.
func (x *memMapper) outputReg(mem *rtl.Memory, i int) bool {
	p := &mem.Reads[i]
	uses := make([]ffUse, mem.Width)
	var reg *rtl.Reg
	value, init := make([]byte, mem.Width), make([]byte, mem.Width)
	hasInit := false
	for k := range uses {
		b := rtl.SigBit{Net: p.Data, Bit: k}
		us := x.load[b]
		value[len(value)-1-k], init[len(init)-1-k] = '0', 'x'
		if x.read[b] || len(us) > 1 {
			return false
		}
		if len(us) == 0 {
			continue
		}
		uses[k] = us[0]
		r := x.m.Cells[us[0].cell].Reg
		if r.Reset != rtl.ResetNone && r.Reset != rtl.ResetSync {
			return false
		}
		if reg == nil {
			reg = r
		}
		if r.Reset != reg.Reset || r.RstLow != reg.RstLow ||
			r.ClockNeg != reg.ClockNeg || !x.same(r.Clock, reg.Clock) ||
			r.EnGatesReset != reg.EnGatesReset ||
			!x.same(r.En, reg.En) || !x.same(r.Rst, reg.Rst) {
			return false
		}
		if v := r.Value.Bit(us[0].bit); r.Value != "" && v.Defined() {
			value[len(value)-1-k] = v.String()[0]
		}
		if v := r.Init.Bit(us[0].bit); r.InitFrom != rtl.InitNone &&
			v.Defined() {
			init[len(init)-1-k], hasInit = v.String()[0], true
		}
	}
	if reg == nil {
		return false
	}
	name := x.m.Nets[p.Data].Name
	q := x.b.Net(name+"$q", mem.Width)
	p.Clock, p.ClockNeg, p.En = reg.Clock, reg.ClockNeg, reg.En
	if reg.Reset == rtl.ResetSync {
		p.Rst, p.Value = reg.Rst, rtl.Const(value)
		if reg.RstLow {
			p.Rst = x.b.Not(p.Rst)
		}
		if reg.EnGatesReset {
			p.Rst = x.b.And(p.Rst, p.En)
		}
	}
	if hasInit {
		p.Init = rtl.Const(init)
	}
	p.Collide = slices.Repeat([]rtl.Collision{rtl.ReadOld},
		len(mem.Writes))
	x.split(uses, x.m.Sig(q))
	// Only the registers read the old data net.
	x.m.Nets[p.Data].Assign = rtl.C(rtl.Fill(mem.Width, rtl.X))
	p.Data = q
	return true
}

// holdAddresses moves the register of the data of a read port to the
// address if that is narrower, for a memory that becomes registers.
func (x *memMapper) holdAddresses(mem *rtl.Memory) {
	regs := make([]*rtl.Reg, len(mem.Reads))
	for i := range regs {
		regs[i] = x.heldAddress(mem, &mem.Reads[i])
	}
	for i, reg := range regs {
		if reg == nil {
			continue
		}
		// A port that stays as it is shares the choice of the word with
		// this one if it has the same address.
		p, shared := &mem.Reads[i], false
		for k, r := range mem.Reads {
			shared = shared || regs[k] == nil && x.same(r.Addr, reg.D)
		}
		if shared {
			continue
		}
		q := x.b.Net(x.m.Nets[p.Data].Name+"$addr", p.Addr.Width())
		srcs := x.b.Srcs
		x.b.Srcs = rtl.MergeSrcs(p.Srcs, srcs)
		x.b.Dff(q, *reg)
		x.b.Srcs = srcs
		p.Addr, p.Clock, p.ClockNeg = x.m.Sig(q), nil, false
		p.En, p.Init, p.Collide = nil, "", nil
	}
}

// heldAddress returns the register for the address of p, or nil. The
// port must show new words and read at every edge, or never see a write:
// then the word at the held address is always the data.
func (x *memMapper) heldAddress(mem *rtl.Memory, p *rtl.ReadPort) *rtl.Reg {
	bits := 0
	for _, b := range p.Addr.Bits() {
		if x.res.Bit(b).Net != 0 {
			bits++
		}
	}
	if len(p.Clock) == 0 || len(p.Rst) > 0 || bits >= mem.Width ||
		len(p.En) > 0 && len(mem.Writes) > 0 {
		return nil
	}
	for k, w := range mem.Writes {
		if p.Collide[k] != rtl.ReadNew || !x.same(w.Clock, p.Clock) ||
			w.ClockNeg != p.ClockNeg {
			return nil
		}
	}
	reg := &rtl.Reg{Clock: p.Clock, ClockNeg: p.ClockNeg, D: p.Addr,
		En: p.En}
	if p.Init == "" {
		return reg
	}
	n := p.Addr.Width()
	for _, w := range mem.Init {
		if w.Data == p.Init && (n > 62 || w.Addr>>n == 0) {
			reg.Init = rtl.Uint(n, uint64(w.Addr))
			reg.InitFrom = rtl.InitDecl
			return reg
		}
	}
	return nil
}

// addressReg uses the registers of the address of the combinational read
// port i as those of the port. They stay for whatever else reads them.
func (x *memMapper) addressReg(mem *rtl.Memory, i int) bool {
	p := &mem.Reads[i]
	addr := p.Addr.Bits()
	next := make([]rtl.SigBit, len(addr))
	var reg *rtl.Reg
	start, known := uint64(0), true
	for k, b := range addr {
		b = x.res.Bit(b)
		if b.Net == 0 {
			next[k] = b
			if k < 64 && b.Const == rtl.One {
				start |= 1 << k
			}
			continue
		}
		u, ok := x.ff[b]
		if !ok {
			return false
		}
		r := x.m.Cells[u.cell].Reg
		if reg == nil {
			reg = r
		}
		if r.Reset != rtl.ResetNone || !x.same(r.Clock, reg.Clock) ||
			r.ClockNeg != reg.ClockNeg || !x.same(r.En, reg.En) ||
			len(r.En) > 0 && len(mem.Writes) > 0 {
			return false
		}
		next[k] = r.D.Bits()[u.bit]
		switch r.Init.Bit(u.bit) {
		case rtl.One:
			start |= 1 << min(k, 63)
		case rtl.Zero:
		default:
			known = false
		}
		known = known && r.InitFrom != rtl.InitNone
	}
	if reg == nil {
		return false
	}
	for k := range mem.Writes {
		w := &mem.Writes[k]
		if !x.same(w.Clock, reg.Clock) || w.ClockNeg != reg.ClockNeg {
			// The other clock could change the word that is read.
			return false
		}
		p.Collide = append(p.Collide, rtl.ReadNew)
	}
	p.Addr, p.En = rtl.FromBits(next), reg.En
	p.Clock, p.ClockNeg = reg.Clock, reg.ClockNeg
	if known {
		for _, w := range mem.Init {
			if uint64(w.Addr) == start {
				p.Init = w.Data
			}
		}
	}
	return true
}

// collisions gives every read port its own answer to a write of the same
// word at the same edge, for which the data sheet of the block promises
// nothing. It is the scheme of Yosys: a port that must see the old word
// gets its writes one edge later, and a multiplexer that puts the
// waiting word in front of the memory.
func (x *memMapper) collisions(mem *rtl.Memory) {
	w := &mem.Writes[0]
	x.res = rtl.NewResolver(x.m)
	for i := range mem.Reads {
		r := &mem.Reads[i]
		if len(r.Clock) == 0 || r.ClockNeg != w.ClockNeg ||
			!x.same(r.Clock, w.Clock) || x.apart(r, w) {
			r.Collide = nil
		}
	}
}

// apart reports whether a read and a write can never meet: the address
// differs in a constant bit, or the one enable is the inverse of the
// other.
func (x *memMapper) apart(r *rtl.ReadPort, w *rtl.WritePort) bool {
	a, b := r.Addr.Bits(), w.Addr.Bits()
	for i := range min(len(a), len(b)) {
		p, q := x.res.Bit(a[i]), x.res.Bit(b[i])
		if p.Net == 0 && q.Net == 0 && p.Const.Defined() &&
			q.Const.Defined() && p.Const != q.Const {
			return true
		}
	}
	if len(r.En) == 0 {
		return false
	}
	re := x.res.Bit(r.En.Bits()[0])
	inverse := func(p, q rtl.SigBit) bool {
		for i := range x.m.Cells {
			c := &x.m.Cells[i]
			if c.Kind == rtl.Not && c.Y == p.Net && p.Net != 0 {
				return x.res.Bit(c.A.Bits()[p.Bit]) == q
			}
		}
		return false
	}
	for _, e := range w.En.Bits() {
		e = x.res.Bit(e)
		if e != (rtl.SigBit{Const: rtl.Zero}) && !inverse(re, e) &&
			!inverse(e, re) {
			return false
		}
	}
	return true
}

// port builds the blocks of read port i and returns their number.
func (x *memMapper) port(mem *rtl.Memory, i int) int {
	b := x.b
	m := *mem
	r := mem.Reads[i]
	b.Srcs = rtl.MergeSrcs(r.Srcs, b.Srcs)
	name := b.Hint
	var hold func(s rtl.Sig, en rtl.Sig, init rtl.Const) rtl.Sig
	hold = func(s, en rtl.Sig, init rtl.Const) rtl.Sig {
		q := b.Net(name+"$hold", s.Width())
		reg := rtl.Reg{Clock: r.Clock, ClockNeg: r.ClockNeg, D: s, En: en}
		if init != "" {
			reg.Init, reg.InitFrom = init, rtl.InitDecl
		}
		b.Dff(q, reg)
		return b.M.Sig(q)
	}
	word := b.Net(name+"$word", mem.Width)
	out := b.M.Sig(word)
	if len(m.Writes) > 0 {
		w := m.Writes[0]
		kind := rtl.ReadX
		if len(r.Collide) > 0 {
			kind = r.Collide[0]
		}
		n := max(w.Addr.Width(), r.Addr.Width())
		w.Addr, r.Addr = w.Addr.Extend(n, false), r.Addr.Extend(n, false)
		if kind == rtl.ReadOld {
			w.Addr = hold(w.Addr, nil, "")
			w.Data = hold(w.Data, nil, "")
			w.En = x.perGroup(w.En, func(e rtl.Sig) rtl.Sig {
				return hold(e, nil, "0")
			})
			kind = rtl.ReadNew
		}
		if kind == rtl.ReadNew {
			hit := b.Eq(w.Addr, r.Addr)
			sel := x.perGroup(w.En, func(e rtl.Sig) rtl.Sig {
				return hold(b.And(hit, e), r.En, "")
			}).Bits()
			data := hold(w.Data, r.En, "")
			var all rtl.Sig
			for lo := 0; lo < mem.Width; {
				k := 1
				for lo+k < mem.Width && sel[lo+k] == sel[lo] {
					k++
				}
				all = rtl.Cat(b.Mux(rtl.FromBits(sel[lo:lo+1]),
					data.Slice(lo, k), out.Slice(lo, k)), all)
				lo += k
			}
			out = all
		}
		m.Writes = []rtl.WritePort{w}
	}
	n := x.blocks(&m, &r, word)
	x.b.Srcs = mem.Reads[i].Srcs
	load := r.En
	if len(r.Rst) > 0 && len(load) > 0 {
		load = b.Or(load, r.Rst)
	}
	flag := func(on rtl.Sig, init, value rtl.Const) {
		if len(on) == 0 {
			on = rtl.C("0")
		}
		out = b.Mux(hold(on, load, init), rtl.C(value), out)
	}
	switch {
	case len(r.Rst) > 0 && (r.Init == "" || r.Init == r.Value):
		init := rtl.Const("")
		if r.Init != "" {
			init = "1"
		}
		flag(r.Rst, init, r.Value)
	case len(r.Rst) > 0:
		flag(r.Rst, "0", r.Value)
		flag(nil, "1", r.Init)
	case r.Init != "":
		flag(nil, "1", r.Init)
	}
	b.Assign(r.Data, out)
	return n
}

// perGroup applies f once to every different bit of the enable en that is
// not constantly 0.
func (x *memMapper) perGroup(en rtl.Sig, f func(rtl.Sig) rtl.Sig) rtl.Sig {
	bits := x.res.Sig(en).Bits()
	done := map[rtl.SigBit]rtl.SigBit{}
	for i, b := range bits {
		if _, ok := done[b]; !ok && b == (rtl.SigBit{Const: rtl.Zero}) {
			done[b] = b
		} else if !ok {
			done[b] = f(rtl.FromBits(bits[i : i+1])).Bits()[0]
		}
		bits[i] = done[b]
	}
	return rtl.FromBits(bits)
}

// A layout says how a memory is cut into blocks.
type layout struct {
	mode int     // of the data pins: 256<<mode words
	rows int     // blocks above each other
	cols [][]int // the bits of the word in each block beside another
}

func (l layout) blocks() int { return l.rows * len(l.cols) }

// layout chooses the fewest blocks for one read port, and of those the
// ones with the least logic around them.
func (x *memMapper) layout(m *rtl.Memory) layout {
	var best layout
	for mode := 3; mode >= 0; mode-- {
		width := ramWidth >> mode
		l := layout{mode: mode}
		l.rows = (m.Depth + 256<<mode - 1) / (256 << mode)
		// Only the widest mode has a write mask.
		var groups [][]int
		var ens []rtl.SigBit
		for k := range m.Width {
			g := 0
			if len(m.Writes) > 0 && mode > 0 {
				e := x.res.Sig(m.Writes[0].En.Slice(k, 1)).Bits()[0]
				if g = slices.Index(ens, e); g < 0 {
					g, ens = len(ens), append(ens, e)
				}
			}
			if g == len(groups) {
				groups = append(groups, nil)
			}
			groups[g] = append(groups[g], k)
		}
		for _, g := range groups {
			l.cols = append(l.cols, slices.Collect(
				slices.Chunk(g, width))...)
		}
		if best.rows == 0 || l.blocks() < best.blocks() {
			best = l
		}
	}
	return best
}

// blocks builds the block RAMs that drive the net word.
func (x *memMapper) blocks(m *rtl.Memory, r *rtl.ReadPort, word rtl.NetID,
) int {
	b := x.b
	l := x.layout(m)
	mode, abits := l.mode, 8+l.mode
	init := make([]rtl.Const, m.Depth)
	for _, w := range m.Init {
		init[w.Addr] = w.Data
	}
	raddr := r.Addr.Extend(max(abits, r.Addr.Width()), false)
	hibits := rtl.IntWidth(0, int64(l.rows-1))
	var rowOut []rtl.Sig
	one := rtl.C("1")
	group := 1 << mode
	pin := func(k int) int { return k*group + group/2 - b2i(mode > 0) }
	perRow := make([][]rtl.SigBit, l.rows)
	for row := range perRow {
		perRow[row] = make([]rtl.SigBit, m.Width)
	}
	neg := [2]bool{r.ClockNeg, false}
	for row := range l.rows {
		for _, col := range l.cols {
			wclk, waddr := rtl.C("0"), rtl.C(rtl.Fill(11, rtl.Zero))
			we, wen := rtl.C("0"), rtl.C("0")
			wdata := slices.Repeat([]rtl.SigBit{{Const: rtl.Zero}}, 16)
			mask := slices.Clone(wdata)
			if len(m.Writes) > 0 {
				w := &m.Writes[0]
				neg[1], wclk = w.ClockNeg, w.Clock
				all := w.Addr.Extend(max(abits, w.Addr.Width()), false)
				waddr = all.Slice(0, abits).Extend(11, false)
				we = one
				if n := all.Width() - abits; n > 0 {
					// Also keeps writes above the depth out.
					we = b.Eq(all.Slice(abits, n),
						rtl.C(rtl.Uint(n, uint64(row))))
				}
				data := w.Data.Bits()
				en := x.res.Sig(w.En).Bits()
				var ens []rtl.SigBit
				for k, bit := range col {
					wdata[pin(k)] = data[bit]
					if !slices.Contains(ens, en[bit]) {
						ens = append(ens, en[bit])
					}
				}
				wen = rtl.FromBits(ens)
				if len(ens) > 1 {
					wen = b.Unary(rtl.ReduceOr, wen)
					for k := range mask {
						mask[k].Const = rtl.One
					}
					for k, bit := range col {
						mask[k] = b.Not(
							rtl.FromBits(en[bit : bit+1])).Bits()[0]
					}
				}
			}
			ren := r.En
			if len(ren) == 0 {
				ren = one
			}
			rname, wname := "RCLK", "WCLK"
			kind := "SB_RAM40_4K"
			if neg[0] {
				kind, rname = kind+"NR", "RCLKN"
			}
			if neg[1] {
				kind, wname = kind+"NW", "WCLKN"
			}
			q := b.Net(b.Hint+"$ram", 16)
			conns := []rtl.Conn{
				{Port: "MASK", Sig: rtl.FromBits(mask)},
				{Port: "RADDR",
					Sig: raddr.Slice(0, abits).Extend(11, false)},
				{Port: rname, Sig: r.Clock},
				{Port: "RCLKE", Sig: ren},
				{Port: "RDATA", Dir: rtl.Out, Sig: b.M.Sig(q)},
				{Port: "RE", Sig: one},
				{Port: "WADDR", Sig: waddr},
				{Port: wname, Sig: wclk},
				{Port: "WCLKE", Sig: wen},
				{Port: "WDATA", Sig: rtl.FromBits(wdata)},
				{Port: "WE", Sig: we},
			}
			slices.SortFunc(conns, func(a, b rtl.Conn) int {
				return strings.Compare(a.Port, b.Port)
			})
			b.Instance(b.Hint+"$block", rtl.Instance{
				Of: x.lib.use(kind), Conns: conns,
				Params: ramInit(init, row*256<<mode, mode, col),
			})
			for k, bit := range col {
				perRow[row][bit] = rtl.SigBit{Net: q, Bit: pin(k)}
			}
		}
		rowOut = append(rowOut, rtl.FromBits(perRow[row]))
	}
	if l.rows == 1 {
		b.Assign(word, rowOut[0])
		return l.blocks()
	}
	hi := b.Net(b.Hint+"$row", hibits)
	b.Dff(hi, rtl.Reg{
		Clock: r.Clock, ClockNeg: r.ClockNeg, En: r.En,
		D: raddr.Extend(max(raddr.Width(), abits+hibits), false).
			Slice(abits, hibits),
	})
	for len(rowOut) < 1<<hibits {
		rowOut = append(rowOut, rtl.C(rtl.Fill(m.Width, rtl.X)))
	}
	slices.Reverse(rowOut)
	b.Assign(word, b.Bmux(m.Width, rtl.Cat(rowOut...), b.M.Sig(hi)))
	return l.blocks()
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ramInit returns the parameters of the block that holds the bits col
// of the words from base on.
func ramInit(words []rtl.Const, base, mode int, col []int) []rtl.Param {
	var ps []rtl.Param
	bits := make([][]byte, 16)
	for i := range bits {
		bits[i] = []byte(rtl.Fill(256, rtl.Zero))
	}
	group := 1 << mode
	for a := range 256 << mode {
		if base+a >= len(words) || words[base+a] == "" {
			continue
		}
		row, sub := a&255, a>>8
		for k, bit := range col {
			if words[base+a].Bit(bit) == rtl.One {
				at := row&15*16 + k*group + sub
				bits[row>>4][255-at] = '1'
			}
		}
	}
	for i := range bits {
		ps = append(ps, rtl.Param{
			Name: "INIT_" + string("0123456789ABCDEF"[i]),
			Kind: rtl.ParamBits, Bits: rtl.Const(bits[i]),
		})
	}
	for _, n := range []string{"READ_MODE", "WRITE_MODE"} {
		ps = append(ps, rtl.Param{
			Name: n, Kind: rtl.ParamBits, Bits: rtl.Uint(32, uint64(mode)),
		})
	}
	return ps
}
