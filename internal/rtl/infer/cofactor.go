package infer

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// A tri is the value of a bit under a cofactor's assumptions.
type tri uint8

const (
	tri0 tri = iota
	tri1
	triX    // unknown: no value of the assumptions decides it
	triOpen // it depends on the bit cofactor.atom
)

// value is a tri and, if it is open, a bit it depends on.
type value struct {
	v    tri
	atom rtl.SigBit
}

func known(b bool) value {
	if b {
		return value{v: tri1}
	}
	return value{v: tri0}
}

// maxDepth bounds the recursion through logic.
const maxDepth = 10_000

// maxSplit is the widest comparison that is looked into; of a wider one
// the result is the atom, which a person reads more easily too.
const maxSplit = 8

// A cofactor evaluates logic with some bits fixed. Bits it cannot
// compute are atoms: inputs, the outputs of registers and of cells that
// are no control logic. Different atoms count as independent, so what it
// finds possible may not be, but it misses nothing.
type cofactor struct {
	x     *index
	fixed map[rtl.SigBit]tri
	memo  map[rtl.SigBit]value
	depth int
	steps *int // left
}

// fix assumes a value for a bit.
func (c *cofactor) fix(b rtl.SigBit, v tri) {
	c.fixed[c.x.r.Bit(b)] = v
	clear(c.memo)
}

func (c *cofactor) unfix(b rtl.SigBit) {
	delete(c.fixed, c.x.r.Bit(b))
	clear(c.memo)
}

func (c *cofactor) sig(s rtl.Sig) []value {
	bits := s.Bits()
	out := make([]value, len(bits))
	for i, b := range bits {
		out[i] = c.bit(b)
	}
	return out
}

func (c *cofactor) bit(b rtl.SigBit) value {
	b = c.x.r.Bit(b)
	if b.Net == 0 {
		switch b.Const {
		case rtl.Zero:
			return value{v: tri0}
		case rtl.One:
			return value{v: tri1}
		}
		return value{v: triX}
	}
	if v, ok := c.fixed[b]; ok {
		return value{v: v}
	}
	open := value{triOpen, b}
	if v, ok := c.memo[b]; ok {
		return v
	}
	if *c.steps <= 0 || c.depth > maxDepth {
		return open
	}
	*c.steps--
	id := c.x.driver[b.Net]
	if id == 0 || !c.x.m.Cell(id).Kind.Comb() {
		return open
	}
	c.memo[b] = open // ends a combinational loop
	c.depth++
	v := c.cell(c.x.m.Cell(id), b, open)
	c.depth--
	c.memo[b] = v
	return v
}

func not(v value) value {
	switch v.v {
	case tri0:
		return value{v: tri1}
	case tri1:
		return value{v: tri0}
	}
	return v
}

// all is the conjunction of vs: 0 wins, then an open bit.
func all(vs []value) value {
	out := value{v: tri1}
	for _, v := range vs {
		switch {
		case v.v == tri0:
			return v
		case out.v != triOpen && v.v != tri1:
			out = v
		}
	}
	return out
}

func anyOf(vs []value) value {
	for i := range vs {
		vs[i] = not(vs[i])
	}
	return not(all(vs))
}

func xor(a, b value) value {
	switch {
	case a.v == triOpen:
		return a
	case b.v == triOpen:
		return b
	case a.v == triX || b.v == triX:
		return value{v: triX}
	}
	return known(a.v != b.v)
}

// deep returns v unless it hangs on many plain bits: then the output of
// the cell itself is the better atom. vs are the operand's bits, if they
// are at hand.
func (c *cofactor) deep(v, open value, width int, vs ...value) value {
	if v.v != triOpen || width == 1 {
		return v
	}
	if len(vs) > 0 && !slices.ContainsFunc(vs, func(x value) bool {
		return x.v == triOpen && x.atom != v.atom
	}) {
		return v // one bit decides: comparisons with several constants agree
	}
	a := v.atom
	if id := c.x.driver[a.Net]; width > maxSplit || id == 0 ||
		!c.x.m.Cell(id).Kind.Comb() {
		return open
	}
	return v
}

func (c *cofactor) cell(x *rtl.Cell, b rtl.SigBit, open value) value {
	at := func(s rtl.Sig, i int) value {
		return c.bit(s.Slice(i, 1).Bits()[0])
	}
	w := c.x.m.Net(x.Y).Width
	switch x.Kind {
	case rtl.Not:
		return not(at(x.A, b.Bit))
	case rtl.And:
		return all([]value{at(x.A, b.Bit), at(x.B, b.Bit)})
	case rtl.Or:
		return anyOf([]value{at(x.A, b.Bit), at(x.B, b.Bit)})
	case rtl.Xor:
		return xor(at(x.A, b.Bit), at(x.B, b.Bit))
	case rtl.Xnor:
		return not(xor(at(x.A, b.Bit), at(x.B, b.Bit)))
	case rtl.ReduceAnd:
		vs := c.sig(x.A)
		return c.deep(all(vs), open, len(vs), vs...)
	case rtl.ReduceOr:
		vs := c.sig(x.A)
		return c.deep(anyOf(vs), open, len(vs), vs...)
	case rtl.Eq, rtl.Ne:
		l, r := c.sig(x.A), c.sig(x.B)
		for i := range l {
			l[i] = not(xor(l[i], r[i]))
		}
		v := c.deep(all(l), open, len(l), l...)
		if x.Kind == rtl.Ne && v != open {
			v = not(v)
		}
		return v
	case rtl.Mux:
		switch s := c.bit(x.S.Bits()[0]); s.v {
		case tri0:
			return at(x.A, b.Bit)
		case tri1:
			return at(x.B, b.Bit)
		default:
			l, r := at(x.A, b.Bit), at(x.B, b.Bit)
			if l == r && l.v != triOpen {
				return l
			}
			return s
		}
	case rtl.Pmux:
		one := -1
		for i := range x.S.Width() {
			switch s := at(x.S, i); {
			case s.v == tri1 && one >= 0:
				return value{v: triX}
			case s.v == tri1:
				one = i
			case s.v != tri0:
				return s
			}
		}
		if one < 0 {
			return at(x.A, b.Bit)
		}
		return at(x.B, one*w+b.Bit)
	case rtl.Bmux:
		n := 0
		for i, s := range c.sig(x.S) {
			switch s.v {
			case tri1:
				n |= 1 << i
			case tri0:
			default:
				return s
			}
		}
		return at(x.A, n*w+b.Bit)
	case rtl.Add, rtl.Sub, rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge:
		return c.arith(x, b, open)
	}
	return open
}

// arith computes sums and comparisons of known operands of at most 62
// bits.
func (c *cofactor) arith(x *rtl.Cell, b rtl.SigBit, open value) value {
	n := x.A.Width()
	if n > 62 {
		return open
	}
	num := func(s rtl.Sig) (int64, value) {
		out := int64(0)
		vs := c.sig(s)
		for i, v := range vs {
			switch v.v {
			case tri0:
			case tri1:
				out |= 1 << i
			default:
				return 0, v
			}
		}
		if x.Signed && vs[len(vs)-1].v == tri1 {
			out -= 1 << len(vs)
		}
		return out, value{}
	}
	l, v := num(x.A)
	if v.v != tri0 {
		return c.deep(v, open, n)
	}
	r, v := num(x.B)
	if v.v != tri0 {
		return c.deep(v, open, n)
	}
	switch x.Kind {
	case rtl.Add:
		return known((l+r)>>b.Bit&1 == 1)
	case rtl.Sub:
		return known((l-r)>>b.Bit&1 == 1)
	case rtl.Lt:
		return known(l < r)
	case rtl.Le:
		return known(l <= r)
	case rtl.Gt:
		return known(l > r)
	}
	return known(l >= r)
}
