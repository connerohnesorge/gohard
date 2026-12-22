package cycle

import (
	"math/big"
	"math/bits"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// read returns an operand of up to 64 bits, z as x.
func (m *Machine) read(o *operand) (v, x uint64) {
	if len(o.p) == 1 {
		p := &o.p[0]
		w := &m.vals[p.src]
		x = w.x >> p.sh & p.mask
		return w.v >> p.sh & p.mask &^ x, x
	}
	for i := range o.p {
		p := &o.p[i]
		w := &m.vals[p.src]
		v |= w.v >> p.sh & p.mask << p.dsh
		x |= w.x >> p.sh & p.mask << p.dsh
	}
	return v &^ x, x
}

// readWords reads an operand of any width into out, z as x.
func (m *Machine) readWords(o *operand, out []word) {
	n := int(o.w+63) / 64
	if n == 1 {
		out[0].v, out[0].x = m.read(o)
		return
	}
	clear(out[:n])
	for i := range o.p {
		p := &o.p[i]
		w := &m.vals[p.src]
		x := w.x >> p.sh & p.mask
		out[p.dst].v |= w.v >> p.sh & p.mask &^ x << p.dsh
		out[p.dst].x |= x << p.dsh
	}
}

// store writes the value of a slot and marks its readers if it changed.
func (m *Machine) store(s int32, w []word) bool {
	x := &m.p.slots[s]
	at := m.vals[x.off : int(x.off)+len(w)]
	if slices.Equal(at, w) {
		return false
	}
	copy(at, w)
	m.mark(x.fan)
	return true
}

func (m *Machine) store1(s int32, v, x uint64) bool {
	n := &m.p.slots[s]
	if w := (word{v, x}); m.vals[n.off] != w {
		m.vals[n.off] = w
		m.mark(n.fan)
		return true
	}
	return false
}

func sext(v uint64, w int32) int64 {
	return int64(v<<(64-w)) >> (64 - w)
}

func b2u(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

// eval runs one op of the sweep.
func (m *Machine) eval(o *op) {
	m.steps++
	switch o.kind {
	case opGroup:
		m.evalGroup(o)
	case opAsync:
		r := &m.p.regs[o.idx]
		if rst := m.active(r); rst != 0 {
			y := &m.p.slots[r.y]
			n := (y.width + 63) / 64
			q := m.pend[y.off : y.off+n]
			copy(q, m.vals[y.off:y.off+n])
			m.override(r, q, rst)
			if !slices.Equal(q, m.vals[y.off:y.off+n]) {
				m.push(r.y)
			}
		}
	default:
		m.evalOp(o, nil)
	}
}

// evalOp computes a combinational op or latch and reports whether its
// output changed. hold replaces the present value of a latch.
func (m *Machine) evalOp(o *op, hold []word) bool {
	switch o.kind {
	case opTri:
		return m.evalTri(o)
	case opRead:
		out := m.buf[0][:(o.w+63)/64]
		m.load(int(o.idx), m.address(&o.a), out)
		return m.store(o.y, out)
	case rtl.Pmux, rtl.Bmux:
		return m.evalSelect(o)
	case rtl.Latch:
		return m.evalLatch(o, hold)
	}
	if o.wide {
		return m.evalWide(o)
	}
	msk := mask(int(o.w))
	av, ax := m.read(&o.a)
	switch o.kind {
	case rtl.Not:
		return m.store1(o.y, ^av&msk&^ax, ax)
	case rtl.ReduceAnd:
		if (av|ax)&mask(int(o.a.w)) != mask(int(o.a.w)) {
			return m.store1(o.y, 0, 0)
		}
		return m.store1(o.y, b2u(ax == 0), b2u(ax != 0))
	case rtl.ReduceOr:
		if av != 0 {
			return m.store1(o.y, 1, 0)
		}
		return m.store1(o.y, 0, b2u(ax != 0))
	case rtl.ReduceXor:
		if ax != 0 {
			return m.store1(o.y, 0, 1)
		}
		return m.store1(o.y, uint64(bits.OnesCount64(av)&1), 0)
	case rtl.Mux:
		bv, bx := m.read(&o.b)
		switch m.level(&o.s) {
		case 0:
			return m.store1(o.y, av, ax)
		case 1:
			return m.store1(o.y, bv, bx)
		}
		w := merge(word{av, ax}, word{bv, bx})
		return m.store1(o.y, w.v, w.x)
	case rtl.Neg:
		x := above(ax) & msk
		return m.store1(o.y, -av&msk&^x, x)
	case rtl.Demux:
		return m.evalDemux(o)
	}
	bv, bx := m.read(&o.b)
	switch o.kind {
	case rtl.And:
		x := (ax | bx) & (av | ax) & (bv | bx)
		return m.store1(o.y, av&bv, x)
	case rtl.Or:
		x := (ax | bx) &^ (av | bv)
		return m.store1(o.y, av|bv, x)
	case rtl.Xor:
		x := ax | bx
		return m.store1(o.y, (av^bv)&^x, x)
	case rtl.Xnor:
		x := ax | bx
		return m.store1(o.y, ^(av^bv)&msk&^x, x)
	case rtl.Eq, rtl.Ne:
		if (av^bv)&^(ax|bx) != 0 {
			return m.store1(o.y, b2u(o.kind == rtl.Ne), 0)
		}
		if ax|bx != 0 {
			return m.store1(o.y, 0, 1)
		}
		return m.store1(o.y, b2u(o.kind == rtl.Eq), 0)
	case rtl.Shiftx:
		return m.evalShiftx(o)
	case rtl.Shl, rtl.Shr, rtl.Sshr:
		// Unknown bits move like the others, as in shift_left.
		switch {
		case bx != 0:
			return m.store1(o.y, 0, msk)
		case o.kind == rtl.Shl:
			return m.store1(o.y, av<<bv&msk, ax<<bv&msk)
		case o.kind == rtl.Shr:
			return m.store1(o.y, av>>bv, ax>>bv)
		}
		bv = min(bv, 63)
		return m.store1(o.y, uint64(sext(av, o.w)>>bv)&msk,
			uint64(sext(ax, o.w)>>bv)&msk)
	}
	if o.signed {
		av, bv = uint64(sext(av, o.a.w)), uint64(sext(bv, o.b.w))
	}
	var y uint64
	switch o.kind {
	case rtl.Add, rtl.Sub, rtl.Mul, rtl.Macc:
		x := ax | bx
		switch o.kind {
		case rtl.Add:
			y = av + bv
		case rtl.Sub:
			y = av - bv
		case rtl.Mul:
			y = av * bv
		case rtl.Macc:
			cv, cx := m.read(&o.c)
			if o.signed {
				cv = uint64(sext(cv, o.c.w))
			}
			if y = av * bv; o.sub {
				y = -y
			}
			y += cv
			x |= cx
		}
		x = above(x) & msk
		return m.store1(o.y, y&msk&^x, x)
	}
	// Everything below is x if any operand bit is.
	if ax|bx != 0 {
		return m.store1(o.y, 0, msk)
	}
	switch o.kind {
	case rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge:
		y = b2u(ordered(o.kind, compare(av, bv, o.signed)))
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		if bv == 0 {
			return m.store1(o.y, 0, msk)
		}
		y = divide(o.kind, av, bv, o.signed)
	}
	return m.store1(o.y, y&msk, 0)
}

// above returns the lowest bit set in x and all bits above it: the
// result bits of a sum or product that an unknown operand bit reaches.
func above(x uint64) uint64 { return x | -x }

func compare(a, b uint64, signed bool) int {
	if signed {
		a, b = a^1<<63, b^1<<63
	}
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func ordered(k rtl.Kind, c int) bool {
	switch k {
	case rtl.Lt:
		return c < 0
	case rtl.Le:
		return c <= 0
	case rtl.Gt:
		return c > 0
	}
	return c >= 0
}

func divide(k rtl.Kind, a, b uint64, signed bool) uint64 {
	if !signed {
		if k == rtl.Div {
			return a / b
		}
		return a % b
	}
	// Go defines MinInt64 / -1 as MinInt64, the wrapped result.
	x, y := int64(a), int64(b)
	switch k {
	case rtl.Div:
		return uint64(x / y)
	case rtl.Mod:
		return uint64(x % y)
	}
	r := x % y
	if r != 0 && (r < 0) != (y < 0) {
		r += y
	}
	return uint64(r)
}

// evalLatch: a is D, s the enable, b the reset value and c the reset.
func (m *Machine) evalLatch(o *op, hold []word) bool {
	if m.fresh {
		return false
	}
	n := int(o.w+63) / 64
	y := &m.p.slots[o.y]
	if hold == nil {
		hold = m.vals[y.off : int(y.off)+n]
	}
	out := m.buf[0][:n]
	m.readWords(&o.a, out)
	choose(out, hold, m.level(&o.s))
	if o.c.w > 0 {
		rst := m.level(&o.c)
		if o.sub && rst < 2 {
			rst ^= 1
		}
		if rst != 0 {
			val := m.buf[1][:n]
			m.readWords(&o.b, val)
			choose(val, out, rst)
			copy(out, val)
		}
	}
	return m.store(o.y, out)
}

// evalSelect runs Pmux (cases by one-hot s, a if none) and Bmux (cases
// by number).
func (m *Machine) evalSelect(o *op) bool {
	n := int(o.w+63) / 64
	out := m.buf[0][:n]
	if o.kind == rtl.Bmux {
		i := m.address(&o.s)
		if i >= 0 {
			m.readWords(&o.cases[i], out)
			return m.store(o.y, out)
		}
		// Merge every word the known select bits allow.
		sv, sx := m.read(&o.s)
		first := true
		for i := range o.cases {
			if (uint64(i)^sv)&^sx != 0 {
				continue
			}
			if first {
				m.readWords(&o.cases[i], out)
				first = false
				continue
			}
			m.readWords(&o.cases[i], m.buf[1])
			choose(out, m.buf[1][:n], 2)
		}
		return m.store(o.y, out)
	}
	one, unknown, ones, unknowns := -1, -1, 0, 0
	for _, p := range o.s.p {
		w := m.vals[p.src]
		at := int(p.dst)*64 + int(p.dsh)
		x := w.x >> p.sh & p.mask
		v := w.v >> p.sh & p.mask &^ x
		if v != 0 {
			ones += bits.OnesCount64(v)
			one = at + bits.TrailingZeros64(v)
		}
		if x != 0 {
			unknowns += bits.OnesCount64(x)
			unknown = at + bits.TrailingZeros64(x)
		}
	}
	switch {
	case ones == 1 && unknowns == 0:
		m.readWords(&o.cases[one], out)
	case ones == 0 && unknowns == 0:
		m.readWords(&o.a, out)
	case ones == 0 && unknowns == 1:
		m.readWords(&o.a, out)
		m.readWords(&o.cases[unknown], m.buf[1])
		choose(out, m.buf[1][:n], 2)
	default:
		fillX(out, int(o.w))
	}
	return m.store(o.y, out)
}

func fillX(out []word, width int) {
	for i := range out {
		out[i] = fillWord(min(64, width-64*i), rtl.X)
	}
}

func (m *Machine) evalDemux(o *op) bool {
	n := int(o.w+63) / 64
	out, a := m.buf[0][:n], m.buf[1]
	clear(out)
	m.readWords(&o.a, a)
	sv, sx := m.read(&o.s)
	w := int(o.a.w)
	for i := range int(o.w) / w {
		if (uint64(i)^sv)&^sx != 0 {
			continue
		}
		for b := range w {
			x := word{a[b/64].v >> (b % 64) & 1, a[b/64].x >> (b % 64) & 1}
			if sx != 0 {
				x = merge(x, word{})
			}
			at := i*w + b
			out[at/64].v |= x.v << (at % 64)
			out[at/64].x |= x.x << (at % 64)
		}
	}
	return m.store(o.y, out)
}

// evalShiftx runs Shiftx of any width.
func (m *Machine) evalShiftx(o *op) bool {
	out := m.buf[0][:(o.w+63)/64]
	by := m.address(&o.b)
	if by < 0 {
		fillX(out, int(o.w))
		return m.store(o.y, out)
	}
	a := m.buf[1][:(o.a.w+63)/64]
	m.readWords(&o.a, a)
	shiftRight(out, a, by, int(o.w), int(o.a.w), word{x: ^uint64(0)})
	return m.store(o.y, out)
}

// shiftRight sets the w bits of out to a, which has aw bits, shifted
// right by n; the bits above a are those of fill.
func shiftRight(out, a []word, n, w, aw int, fill word) {
	if r := aw % 64; r != 0 {
		h := ^mask(r)
		a[len(a)-1].v |= fill.v & h
		a[len(a)-1].x |= fill.x & h
	}
	get := func(i int) word {
		if i < len(a) {
			return a[i]
		}
		return fill
	}
	n = min(n, aw)
	s := n % 64
	for i := range out {
		out[i] = get(n/64 + i)
		if s > 0 {
			hi := get(n/64 + i + 1)
			out[i] = word{
				out[i].v>>s | hi.v<<(64-s), out[i].x>>s | hi.x<<(64-s),
			}
		}
	}
	trim(out, w)
}

// shiftLeft sets the w bits of out to a shifted left by n.
func shiftLeft(out, a []word, n, w int) {
	n = min(n, w)
	s := n % 64
	for i := range out {
		out[i] = word{}
		if j := i - n/64; j >= 0 {
			out[i] = word{a[j].v << s, a[j].x << s}
			if s > 0 && j > 0 {
				out[i].v |= a[j-1].v >> (64 - s)
				out[i].x |= a[j-1].x >> (64 - s)
			}
		}
	}
	trim(out, w)
}

// trim clears the bits of out above w.
func trim(out []word, w int) {
	if r := w % 64; r != 0 {
		out[len(out)-1].v &= mask(r)
		out[len(out)-1].x &= mask(r)
	}
}

// evalTri resolves the drivers of a tri net: z gives way, equal values
// agree, and a conflict is x.
func (m *Machine) evalTri(o *op) bool {
	out := m.buf[0][:(o.w+63)/64]
	if e := m.p.slots[o.y].ext; e >= 0 {
		copy(out, m.vals[m.p.slots[e].off:])
	} else {
		for i := range out {
			out[i] = fillWord(min(64, int(o.w)-64*i), rtl.Z)
		}
	}
	a := m.buf[1]
	for i, at := range o.at {
		data, en := &o.cases[2*i], m.level(&o.cases[2*i+1])
		if en == 0 {
			continue
		}
		m.readWords(data, a)
		for b := range int(data.w) {
			x := word{a[b/64].v >> (b % 64) & 1, a[b/64].x >> (b % 64) & 1}
			if en == 2 {
				x = word{0, 1}
			}
			n, s := (int(at)+b)/64, (int(at)+b)%64
			old := word{out[n].v >> s & 1, out[n].x >> s & 1}
			if old != (word{1, 1}) {
				x = merge(old, x)
			}
			out[n].v = out[n].v&^(1<<s) | x.v<<s
			out[n].x = out[n].x&^(1<<s) | x.x<<s
		}
	}
	return m.store(o.y, out)
}

// evalGroup settles ops that depend on each other. Starting from x,
// every op is monotone (a bit only ever goes from x to a value), so
// this ends after at most one pass per bit, with the least fixpoint. A
// group that is too large for that keeps x where it was cut off, which
// is less than could be known but not wrong.
func (m *Machine) evalGroup(o *op) {
	body := m.p.group[o.idx].ops
	var old, hold [][]word
	for i := range body {
		y := &m.p.slots[body[i].y]
		n := (y.width + 63) / 64
		at := m.vals[y.off : y.off+n]
		old = append(old, slices.Clone(at))
		hold = append(hold, nil)
		if body[i].kind == rtl.Latch {
			hold[i] = old[i]
			if m.fresh {
				continue
			}
		}
		fillX(at, int(y.width))
	}
	for range m.p.group[o.idx].passes {
		changed := false
		for i := range body {
			m.steps++
			if m.evalOp(&body[i], hold[i]) {
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	// The passes marked every reader, among them this op itself.
	for i := range body {
		y := &m.p.slots[body[i].y]
		if !slices.Equal(old[i], m.vals[y.off:int(y.off)+len(old[i])]) {
			m.mark(y.fan)
		}
	}
	m.dirty[o.y>>6] &^= 1 << (o.y & 63)
}

// evalWide runs the operators that have an operand or output of more
// than 64 bits.
func (m *Machine) evalWide(o *op) bool {
	n := int(o.w+63) / 64
	out := m.buf[5][:n]
	a, b := m.buf[1], m.buf[2]
	m.readWords(&o.a, a)
	if o.b.w > 0 {
		m.readWords(&o.b, b)
	}
	na := int(o.a.w+63) / 64
	a = a[:na]
	switch o.kind {
	case rtl.Not:
		for i := range out {
			t := mask(int(o.w) - 64*i)
			out[i] = word{^a[i].v & t &^ a[i].x, a[i].x}
		}
	case rtl.And:
		for i := range out {
			a, b := a[i], b[i]
			out[i] = word{a.v & b.v, (a.x | b.x) & (a.v | a.x) & (b.v | b.x)}
		}
	case rtl.Or:
		for i := range out {
			a, b := a[i], b[i]
			out[i] = word{a.v | b.v, (a.x | b.x) &^ (a.v | b.v)}
		}
	case rtl.Xor, rtl.Xnor:
		for i := range out {
			x := a[i].x | b[i].x
			v := a[i].v ^ b[i].v
			if o.kind == rtl.Xnor {
				v = ^v & mask(int(o.w)-64*i)
			}
			out[i] = word{v &^ x, x}
		}
	case rtl.ReduceAnd, rtl.ReduceOr, rtl.ReduceXor:
		one, zero, x, parity := false, false, false, 0
		for i, w := range a {
			one = one || w.v != 0
			zero = zero || ^(w.v|w.x)&mask(int(o.a.w)-64*i) != 0
			x = x || w.x != 0
			parity += bits.OnesCount64(w.v)
		}
		switch {
		case o.kind == rtl.ReduceAnd && zero:
			out[0] = word{}
		case o.kind == rtl.ReduceOr && one:
			out[0] = word{v: 1}
		case x:
			out[0] = word{x: 1}
		case o.kind == rtl.ReduceAnd:
			out[0] = word{v: 1}
		case o.kind == rtl.ReduceOr:
			out[0] = word{}
		default:
			out[0] = word{v: uint64(parity & 1)}
		}
	case rtl.Mux:
		copy(out, b)
		choose(out, a, m.level(&o.s))
	case rtl.Eq, rtl.Ne:
		differ, x := false, false
		for i := range a {
			u := a[i].x | b[i].x
			differ = differ || (a[i].v^b[i].v)&^u != 0
			x = x || u != 0
		}
		switch {
		case differ:
			out[0] = word{v: b2u(o.kind == rtl.Ne)}
		case x:
			out[0] = word{x: 1}
		default:
			out[0] = word{v: b2u(o.kind == rtl.Eq)}
		}
	case rtl.Demux:
		return m.evalDemux(o)
	case rtl.Shiftx:
		return m.evalShiftx(o)
	case rtl.Shl, rtl.Shr, rtl.Sshr:
		n, fill := m.address(&o.b), word{}
		switch {
		case n < 0:
			fillX(out, int(o.w))
		case o.kind == rtl.Shl:
			shiftLeft(out, a, n, int(o.w))
		default:
			if o.kind == rtl.Sshr {
				top := a[na-1]
				s := uint(o.w-1) % 64
				fill = word{-(top.v >> s & 1), -(top.x >> s & 1)}
			}
			shiftRight(out, a, n, int(o.w), int(o.w), fill)
		}
	default:
		m.arith(o, out)
	}
	return m.store(o.y, out)
}

// arith runs the arithmetic with big integers: it is rare at these
// widths.
func (m *Machine) arith(o *op, out []word) {
	const all = 1 << 30
	known := all // the low bits no unknown bit reaches
	num := func(p *operand, signed bool) *big.Int {
		w := m.buf[3]
		m.readWords(p, w)
		n := int(p.w+63) / 64
		b := make([]byte, 8*n)
		for i := range n {
			if w[i].x != 0 {
				known = min(known, 64*i+bits.TrailingZeros64(w[i].x))
			}
			for j := range 8 {
				b[8*(n-1-i)+j] = byte(w[i].v >> (56 - 8*j))
			}
		}
		v := new(big.Int).SetBytes(b)
		if signed && p.w > 0 && v.Bit(int(p.w)-1) == 1 {
			v.Sub(v, new(big.Int).Lsh(big.NewInt(1), uint(p.w)))
		}
		return v
	}
	fillX(out, int(o.w))
	a, b := num(&o.a, o.signed), num(&o.b, o.signed)
	switch o.kind {
	case rtl.Neg, rtl.Add, rtl.Sub, rtl.Mul, rtl.Macc:
	default:
		if known < all {
			return
		}
	}
	y := new(big.Int)
	switch o.kind {
	case rtl.Neg:
		y.Neg(a)
	case rtl.Add:
		y.Add(a, b)
	case rtl.Sub:
		y.Sub(a, b)
	case rtl.Mul:
		y.Mul(a, b)
	case rtl.Macc:
		c := num(&o.c, o.signed)
		if y.Mul(a, b); o.sub {
			y.Neg(y)
		}
		y.Add(y, c)
	case rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge:
		y.SetUint64(b2u(ordered(o.kind, a.Cmp(b))))
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		if b.Sign() == 0 {
			return
		}
		r := new(big.Int)
		y.QuoRem(a, b, r)
		if o.kind == rtl.Div {
			break
		}
		if o.kind == rtl.ModFloor && r.Sign()*b.Sign() < 0 {
			r.Add(r, b)
		}
		y = r
	}
	y.And(y, new(big.Int).Sub(
		new(big.Int).Lsh(big.NewInt(1), uint(o.w)), big.NewInt(1)))
	b8 := make([]byte, 8*len(out))
	y.FillBytes(b8)
	for i := range out {
		t := mask(max(0, known-64*i))
		x := out[i].x &^ t
		out[i] = word{x: x}
		for j := range 8 {
			out[i].v |= uint64(b8[len(b8)-1-8*i-j]) << (8 * j)
		}
		out[i].v &^= x
	}
}
