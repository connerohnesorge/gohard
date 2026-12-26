package cycle_test

import (
	"maps"
	"math/big"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// ref is the reference model of the cycle semantics (P4): bit by bit,
// no scheduling, everything recomputed from x until nothing changes. It
// follows the rules of package cycle's documentation literally.
type ref struct {
	m    *rtl.Module
	val  [][]rtl.Bit             // per net, least significant first
	ext  map[rtl.NetID][]rtl.Bit // outside drivers of inout ports
	mem  map[rtl.CellID][][]rtl.Bit
	free bool
}

func all(w int, b rtl.Bit) []rtl.Bit {
	out := make([]rtl.Bit, w)
	for i := range out {
		out[i] = b
	}
	return out
}

func toBits(c rtl.Const) []rtl.Bit {
	out := make([]rtl.Bit, len(c))
	for i := range out {
		if out[i] = c.Bit(i); out[i] == rtl.Dash {
			out[i] = rtl.X
		}
	}
	return out
}

func toConst(b []rtl.Bit) rtl.Const {
	out := make([]byte, len(b))
	for i, x := range b {
		out[len(b)-1-i] = x.String()[0]
	}
	return rtl.Const(out)
}

func newRef(m *rtl.Module, free bool) *ref {
	r := &ref{
		m: m, val: make([][]rtl.Bit, len(m.Nets)),
		ext: map[rtl.NetID][]rtl.Bit{},
		mem: map[rtl.CellID][][]rtl.Bit{}, free: free,
	}
	for i := range m.Nets {
		r.val[i] = all(m.Nets[i].Width, rtl.X)
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.InOut {
			r.ext[p.Net] = all(m.Nets[p.Net].Width, rtl.Z)
		}
	}
	init := func(n rtl.NetID, c rtl.Const, from rtl.InitFrom) {
		if c != "" && !(free && from == rtl.InitDecl) {
			r.val[n] = toBits(c)
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg != nil {
			init(c.Y, c.Reg.Init, c.Reg.InitFrom)
		}
		if c.Mem == nil {
			continue
		}
		words := make([][]rtl.Bit, c.Mem.Depth)
		for a := range words {
			words[a] = all(c.Mem.Width, rtl.X)
		}
		for _, w := range c.Mem.Init {
			if !free || c.Mem.InitFrom != rtl.InitDecl {
				words[w.Addr] = toBits(w.Data)
			}
		}
		r.mem[rtl.CellID(i)] = words
		for _, p := range c.Mem.Reads {
			init(p.Data, p.Init, p.InitFrom())
		}
	}
	r.settleComb(true)
	return r
}

type nets = [][]rtl.Bit

func sigOf(v nets, s rtl.Sig) []rtl.Bit {
	var out []rtl.Bit
	for _, b := range s.Bits() {
		x := b.Const
		if b.Net != 0 {
			x = v[b.Net][b.Bit]
		}
		if x == rtl.Dash {
			x = rtl.X
		}
		out = append(out, x)
	}
	return out
}

// in reads a signal as an operand: z is x.
func in(v nets, s rtl.Sig) []rtl.Bit {
	out := sigOf(v, s)
	for i := range out {
		if out[i] == rtl.Z {
			out[i] = rtl.X
		}
	}
	return out
}

func mergeRef(a, b []rtl.Bit) []rtl.Bit {
	out := make([]rtl.Bit, len(a))
	for i := range a {
		out[i] = rtl.X
		if a[i] == b[i] && a[i].Defined() {
			out[i] = a[i]
		}
	}
	return out
}

// pick is a if s is 1, b if 0 and what they share if x.
func pick(s rtl.Bit, a, b []rtl.Bit) []rtl.Bit {
	switch s {
	case rtl.One:
		return a
	case rtl.Zero:
		return b
	}
	return mergeRef(a, b)
}

func number(b []rtl.Bit, signed bool) (*big.Int, bool) {
	v := new(big.Int)
	for i, x := range b {
		if !x.Defined() {
			return nil, false
		}
		if x == rtl.One {
			p := new(big.Int).Lsh(big.NewInt(1), uint(i))
			if signed && i == len(b)-1 {
				p.Neg(p)
			}
			v.Add(v, p)
		}
	}
	return v, true
}

func fromNumber(v *big.Int, w int) []rtl.Bit {
	m := new(big.Int).Lsh(big.NewInt(1), uint(w))
	v = new(big.Int).Mod(v, m) // Euclidean: never negative
	out := make([]rtl.Bit, w)
	for i := range out {
		out[i] = rtl.Bit(v.Bit(i))
	}
	return out
}

func not(b rtl.Bit) rtl.Bit {
	if b.Defined() {
		return b ^ 1
	}
	return rtl.X
}

func and(a, b rtl.Bit) rtl.Bit {
	if a == rtl.Zero || b == rtl.Zero {
		return rtl.Zero
	}
	if a == rtl.One && b == rtl.One {
		return rtl.One
	}
	return rtl.X
}

func or(a, b rtl.Bit) rtl.Bit { return not(and(not(a), not(b))) }

func xor(a, b rtl.Bit) rtl.Bit {
	if !a.Defined() || !b.Defined() {
		return rtl.X
	}
	return a ^ b
}

// comb is the value of a combinational cell.
func comb(v nets, c *rtl.Cell, w int) []rtl.Bit {
	a, b, s := in(v, c.A), in(v, c.B), in(v, c.S)
	out := all(w, rtl.X)
	fold := func(f func(x, y rtl.Bit) rtl.Bit) []rtl.Bit {
		x := a[0]
		for _, y := range a[1:] {
			x = f(x, y)
		}
		return []rtl.Bit{x}
	}
	each := func(f func(x, y rtl.Bit) rtl.Bit) []rtl.Bit {
		for i := range out {
			out[i] = f(a[i], b[i])
		}
		return out
	}
	switch c.Kind {
	case rtl.Not:
		for i := range out {
			out[i] = not(a[i])
		}
		return out
	case rtl.ReduceAnd:
		return fold(and)
	case rtl.ReduceOr:
		return fold(or)
	case rtl.ReduceXor:
		return fold(xor)
	case rtl.And:
		return each(and)
	case rtl.Or:
		return each(or)
	case rtl.Xor:
		return each(xor)
	case rtl.Xnor:
		return each(func(x, y rtl.Bit) rtl.Bit { return not(xor(x, y)) })
	case rtl.Eq, rtl.Ne:
		eq := rtl.One
		for i := range a {
			eq = and(eq, not(xor(a[i], b[i])))
		}
		if c.Kind == rtl.Ne {
			eq = not(eq)
		}
		return []rtl.Bit{eq}
	case rtl.Mux:
		return pick(s[0], b, a)
	case rtl.Pmux:
		// Every completion of s; two hot bits give x.
		var res []rtl.Bit
		for n := range 1 << len(s) {
			hot, ok := []int(nil), true
			for i := range s {
				bit := rtl.Bit(n >> i & 1)
				ok = ok && (s[i] == rtl.X || s[i] == bit)
				if bit == rtl.One {
					hot = append(hot, i)
				}
			}
			if !ok {
				continue
			}
			x := a
			if len(hot) == 1 {
				x = b[hot[0]*w : hot[0]*w+w]
			} else if len(hot) > 1 {
				x = all(w, rtl.X)
			}
			if res == nil {
				res = x
			} else {
				res = mergeRef(res, x)
			}
		}
		return res
	case rtl.Bmux:
		return bmux(a, s)
	case rtl.Demux:
		for i := range out {
			hit := rtl.One
			for j := range s {
				hit = and(hit, not(xor(s[j], rtl.Bit(i/len(a)>>j&1))))
			}
			out[i] = and(hit, a[i%len(a)])
		}
		return out
	}
	switch c.Kind {
	case rtl.Neg, rtl.Add, rtl.Sub, rtl.Mul, rtl.Macc:
		// Bit i depends on the operand bits up to i only.
		z := in(v, c.C)
		for i := range out {
			ok := true
			low := func(b []rtl.Bit) *big.Int {
				n, defined := number(b[:min(i+1, len(b))], false)
				if !defined {
					ok = false
					return new(big.Int)
				}
				if i >= len(b) && c.Signed {
					n, _ = number(b, true)
				}
				return n
			}
			r, s := low(a), low(z)
			switch c.Kind {
			case rtl.Neg:
				r.Neg(r)
			case rtl.Add:
				r.Add(r, low(b))
			case rtl.Sub:
				r.Sub(r, low(b))
			default:
				if r.Mul(r, low(b)); c.Sub {
					r.Neg(r)
				}
				r.Add(r, s)
			}
			if ok {
				out[i] = fromNumber(r, i+1)[i]
			}
		}
		return out
	}
	x, ok1 := number(a, c.Signed)
	y, ok2 := number(b, c.Signed)
	shift := c.Kind >= rtl.Shl && c.Kind <= rtl.Shiftx
	if !ok1 && !shift || !ok2 {
		return out
	}
	r := new(big.Int)
	bit := func(b bool) []rtl.Bit {
		if b {
			return []rtl.Bit{rtl.One}
		}
		return []rtl.Bit{rtl.Zero}
	}
	switch c.Kind {
	case rtl.Lt:
		return bit(x.Cmp(y) < 0)
	case rtl.Le:
		return bit(x.Cmp(y) <= 0)
	case rtl.Gt:
		return bit(x.Cmp(y) > 0)
	case rtl.Ge:
		return bit(x.Cmp(y) >= 0)
	case rtl.Shl, rtl.Shr, rtl.Sshr, rtl.Shiftx:
		for i := range out {
			// The bit that lands at i, or nil for the filler.
			at := new(big.Int).Add(big.NewInt(int64(i)), y)
			if c.Kind == rtl.Shl {
				at.Sub(big.NewInt(int64(i)), y)
			}
			switch {
			case at.Sign() >= 0 && at.Cmp(big.NewInt(int64(len(a)))) < 0:
				out[i] = a[at.Int64()]
			case c.Kind == rtl.Sshr:
				out[i] = a[len(a)-1]
			case c.Kind == rtl.Shiftx:
				out[i] = rtl.X
			default:
				out[i] = rtl.Zero
			}
		}
		return out
	case rtl.Div:
		if y.Sign() == 0 {
			return out
		}
		r.Quo(x, y)
	case rtl.Mod:
		if y.Sign() == 0 {
			return out
		}
		r.Rem(x, y)
	case rtl.ModFloor:
		if y.Sign() == 0 {
			return out
		}
		r.Rem(x, y) // the sign of x
		if r.Sign() != 0 && r.Sign() != y.Sign() {
			r.Add(r, y)
		}
	default:
		panic("kind " + c.Kind.String())
	}
	return fromNumber(r, w)
}

func bmux(a, s []rtl.Bit) []rtl.Bit {
	if len(s) == 0 {
		return a
	}
	n := len(s) - 1
	h := len(a) / 2
	return pick(s[n], bmux(a[h:], s[:n]), bmux(a[:h], s[:n]))
}

func (r *ref) read(words [][]rtl.Bit, addr []rtl.Bit) []rtl.Bit {
	a, ok := number(addr, false)
	if !ok || a.Cmp(big.NewInt(int64(len(words)))) >= 0 {
		return all(len(words[0]), rtl.X)
	}
	return words[a.Int64()]
}

// settleComb recomputes every net that is no state from x.
// At power-up latches hold their value: the inputs are still x.
func (r *ref) settleComb(powerUp bool) {
	m := r.m
	hold := map[rtl.CellID][]rtl.Bit{}
	keep := map[rtl.NetID]bool{}
	for _, p := range m.Ports {
		if p.Dir == rtl.In {
			keep[p.Net] = true
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind == rtl.Latch {
			hold[rtl.CellID(i)] = r.val[c.Y]
		}
		if c.Kind == rtl.Dff || c.Kind == rtl.Inst ||
			c.Kind == rtl.Latch && powerUp {
			c.Outputs(func(_ string, n rtl.NetID) { keep[n] = true })
		}
		if c.Mem != nil {
			for _, p := range c.Mem.Reads {
				if len(p.Clock) > 0 {
					keep[p.Data] = true
				}
			}
		}
	}
	for i := range m.Nets {
		if !keep[rtl.NetID(i)] {
			r.val[i] = all(m.Nets[i].Width, rtl.X)
		}
	}
	for again := true; again; {
		again = false
		set := func(n rtl.NetID, b []rtl.Bit) {
			if toConst(b) != toConst(r.val[n]) {
				r.val[n], again = b, true
			}
		}
		for i := range m.Nets {
			n := rtl.NetID(i)
			if len(m.Nets[i].Assign) > 0 {
				set(n, sigOf(r.val, m.Nets[i].Assign))
			}
			if m.Nets[i].Tri {
				set(n, r.bus(n))
			}
		}
		for i := range m.Cells {
			c := &m.Cells[i]
			switch {
			case c.Kind.Comb():
				set(c.Y, comb(r.val, c, m.Nets[c.Y].Width))
			case c.Kind == rtl.Latch && !powerUp:
				q := pick(in(r.val, c.Reg.En)[0], in(r.val, c.Reg.D),
					hold[rtl.CellID(i)])
				set(c.Y, r.async(r.val, c.Reg, q))
			case c.Kind == rtl.Mem:
				for _, p := range c.Mem.Reads {
					if len(p.Clock) == 0 {
						set(p.Data, r.read(r.mem[rtl.CellID(i)],
							in(r.val, p.Addr)))
					}
				}
			}
		}
	}
}

func (r *ref) bus(n rtl.NetID) []rtl.Bit {
	out := all(r.m.Nets[n].Width, rtl.Z)
	drive := func(i int, b rtl.Bit) {
		switch {
		case b == rtl.Z:
		case out[i] == rtl.Z:
			out[i] = b
		case out[i] != b:
			out[i] = rtl.X
		}
	}
	for i, b := range r.ext[n] {
		drive(i, b)
	}
	for i := range r.m.Cells {
		c := &r.m.Cells[i]
		if c.Kind != rtl.Tribuf {
			continue
		}
		a, en := in(r.val, c.A), in(r.val, c.S)[0]
		for j, b := range c.Bus.Bits() {
			if b.Net == n && en != rtl.Zero {
				if en == rtl.X {
					a[j] = rtl.X
				}
				drive(b.Bit, a[j])
			}
		}
	}
	return out
}

func level(b rtl.Bit, low bool) rtl.Bit {
	if low {
		return not(b)
	}
	return b
}

// async applies an asynchronous reset or load to q.
func (r *ref) async(v nets, g *rtl.Reg, q []rtl.Bit) []rtl.Bit {
	switch g.Reset {
	case rtl.ResetAsync:
		return pick(level(in(v, g.Rst)[0], g.RstLow), toBits(g.Value), q)
	case rtl.ResetLoad:
		return pick(level(in(v, g.Rst)[0], g.RstLow), in(v, g.Load), q)
	}
	return q
}

// settle applies input changes at one instant. It returns false if the
// design does not come to rest.
func (r *ref) settle(set map[rtl.NetID]rtl.Const) bool {
	change := func() {
		for n, c := range set {
			if _, ok := r.ext[n]; ok {
				r.ext[n] = toBits(c)
			} else {
				r.val[n] = toBits(c)
			}
		}
	}
	for round := 0; ; round++ {
		if round > 500 {
			return false
		}
		old := make(nets, len(r.val))
		copy(old, r.val) // the bit slices are never written in place
		oldMem := maps.Clone(r.mem)
		change()
		r.settleComb(false)
		edge := func(s rtl.Sig, neg bool) bool {
			a, b := sigOf(old, s)[0], sigOf(r.val, s)[0]
			if neg {
				a, b = b, a
			}
			return a == rtl.Zero && b == rtl.One
		}
		next := map[rtl.NetID][]rtl.Bit{}
		wrote := map[rtl.CellID][][]rtl.Bit{}
		for i := range r.m.Cells {
			c := &r.m.Cells[i]
			if c.Kind == rtl.Dff {
				g := c.Reg
				q := old[c.Y]
				if edge(g.Clock, g.ClockNeg) {
					en := rtl.One
					if len(g.En) > 0 {
						en = in(old, g.En)[0]
					}
					was := q
					q = pick(en, in(old, g.D), was)
					if g.Reset == rtl.ResetSync {
						rst := level(in(old, g.Rst)[0], g.RstLow)
						if g.EnGatesReset {
							rst = and(rst, en)
						}
						q = pick(rst, toBits(g.Value), q)
					}
				} else {
					q = r.val[c.Y]
				}
				q = r.async(r.val, g, q)
				if toConst(q) != toConst(r.val[c.Y]) {
					next[c.Y] = q
				}
			}
			if c.Mem != nil {
				id := rtl.CellID(i)
				r.reads(oldMem[id], c.Mem, old, edge, next)
				if w, ok := r.writes(r.mem[id], c.Mem, old, edge); ok {
					wrote[id] = w
				}
			}
		}
		if len(next) == 0 && len(wrote) == 0 {
			return true
		}
		change = func() {
			for n, b := range next {
				r.val[n] = b
			}
			maps.Copy(r.mem, wrote)
		}
	}
}

// same compares addresses of any two widths as numbers. One unknown bit
// makes all unknown.
func same(a, b []rtl.Bit) rtl.Bit {
	for len(a) < len(b) {
		a = append(slices.Clip(a), rtl.Zero)
	}
	for len(b) < len(a) {
		b = append(slices.Clip(b), rtl.Zero)
	}
	for i := range a {
		if a[i] == rtl.X || b[i] == rtl.X {
			return rtl.X
		}
	}
	for i := range a {
		if a[i] != b[i] {
			return rtl.Zero
		}
	}
	return rtl.One
}

// reads runs the clocked read ports. words is the memory as the
// registers see it: before the last round.
func (r *ref) reads(
	words [][]rtl.Bit, m *rtl.Memory, old nets,
	edge func(rtl.Sig, bool) bool, next map[rtl.NetID][]rtl.Bit,
) {
	outside := func(a []rtl.Bit) bool {
		n, ok := number(a, false)
		return ok && n.Cmp(big.NewInt(int64(len(words)))) >= 0
	}
	for i := range m.Reads {
		p := &m.Reads[i]
		if len(p.Clock) == 0 || !edge(p.Clock, p.ClockNeg) {
			continue
		}
		addr := in(old, p.Addr)
		d := r.read(words, addr)
		for j := range m.Writes {
			w := &m.Writes[j]
			at := in(old, w.Addr)
			if p.Collide[j] == rtl.ReadOld || !edge(w.Clock, w.ClockNeg) ||
				outside(addr) || outside(at) {
				continue
			}
			hit := same(addr, at)
			en, data := in(old, w.En), in(old, w.Data)
			out := make([]rtl.Bit, len(d))
			for b := range d {
				e := and(hit, en[b])
				v := data[b]
				if p.Collide[j] == rtl.ReadX || hit == rtl.X {
					v = rtl.X
				}
				out[b] = pick(e, []rtl.Bit{v}, d[b:b+1])[0]
			}
			d = out
		}
		if len(p.En) > 0 {
			d = pick(in(old, p.En)[0], d, old[p.Data])
		}
		if len(p.Rst) > 0 {
			d = pick(in(old, p.Rst)[0], toBits(p.Value), d)
		}
		if toConst(d) != toConst(r.val[p.Data]) {
			next[p.Data] = d
		}
	}
}

// writes returns words after the write ports, and whether they differ.
func (r *ref) writes(
	words [][]rtl.Bit, m *rtl.Memory, old nets,
	edge func(rtl.Sig, bool) bool,
) (after [][]rtl.Bit, wrote bool) {
	out := make([][]rtl.Bit, len(words))
	for a := range words {
		addr := fromNumber(big.NewInt(int64(a)), 64)
		out[a] = append([]rtl.Bit(nil), words[a]...)
		for b := range out[a] {
			for j := range m.Writes {
				w := &m.Writes[j]
				if !edge(w.Clock, w.ClockNeg) {
					continue
				}
				hit := same(addr, in(old, w.Addr))
				e := and(hit, in(old, w.En)[b])
				if e == rtl.Zero {
					continue
				}
				v := in(old, w.Data)[b]
				out[a][b] = pick(e, []rtl.Bit{v}, out[a][b:b+1])[0]
				for k := range j {
					o := &m.Writes[k]
					if !edge(o.Clock, o.ClockNeg) || sameClock(r.m, o, w) {
						continue
					}
					if and(same(addr, in(old, o.Addr)),
						in(old, o.En)[b]) != rtl.Zero {
						out[a][b] = rtl.X
					}
				}
			}
		}
		if toConst(out[a]) != toConst(words[a]) {
			wrote = true
		}
	}
	return out, wrote
}

func sameClock(m *rtl.Module, a, b *rtl.WritePort) bool {
	res := rtl.NewResolver(m)
	return a.ClockNeg == b.ClockNeg &&
		res.Sig(a.Clock).Same(res.Sig(b.Clock))
}
