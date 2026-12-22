package gates

import (
	"errors"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// ErrKnot says that a loop goes through more than gates.
var ErrKnot = errors.New("a combinational loop goes through a memory, " +
	"a three-state bus or a unit without a body")

// Cut returns the flat design d without its combinational loops, for a
// proof that they are none. split is the number of gates it may add.
//
// The logic of a loop is evaluated over 0, 1 and "not known", at first
// with every value on the loop not known, and as often as it can say
// more. A bit that is known in the end has that value however the loop
// starts: each gate knows its result only if no value of the inputs
// that are not known changes it. A bit that is not known becomes free.
// So the result has every behavior of d, and where every bit is known
// no other.
//
// defined adds to the module a property for each loop of d.Loops, with
// that index, which says that the bits of the loop are known.
func Cut(d *rtl.Design, split int,
	defined func(b *rtl.Builder, loop int, l rtl.Loop, known rtl.Sig),
) (*rtl.Design, error) {
	loops := d.Modules[0].Loops()
	if len(loops) == 0 {
		return d, nil
	}
	out, m := *d, *d.Modules[0]
	m.Nets, m.Cells = slices.Clone(m.Nets), slices.Clone(m.Cells)
	out.Modules = slices.Clone(d.Modules)
	out.Modules[0] = &m
	b := rtl.NewBuilder(&out, &m)
	c := &cutter{b: b, m: &m, r: rtl.NewResolver(&m), left: split,
		known: map[rtl.SigBit]rtl.SigBit{}}
	if err := c.split(); err != nil {
		return nil, err
	}
	// A loop stands for every bit that depends on it and it on them.
	// Those bits as the gates have them:
	whole := map[rtl.SigBit][]rtl.SigBit{}
	for _, k := range d.Modules[0].Knots(
		rtl.NewResolver(d.Modules[0])) {
		for _, x := range k {
			whole[x] = k
		}
	}
	c.r = rtl.NewResolver(&m)
	at := make([]word, len(loops))
	for i, l := range loops {
		bits := l.Bits
		if k := whole[bits[0]]; k != nil {
			bits = k
		}
		for _, x := range bits {
			at[i] = append(at[i], c.r.Bit(x))
		}
	}
	for _, k := range m.Knots(c.r) {
		if err := c.knot(k); err != nil {
			return nil, err
		}
	}
	// Gates that were nothing but a wire left bits that drive themselves.
	c.r = rtl.NewResolver(&m)
	for i := 1; i < len(m.Nets); i++ {
		if len(m.Nets[i].Assign) > 0 {
			c.r.Sig(m.Sig(rtl.NetID(i)))
		}
	}
	for _, l := range c.r.Loops {
		bs := m.Nets[l[0].Net].Assign.Bits()
		bs[l[0].Bit] = c.free()
		m.Nets[l[0].Net].Assign = rtl.FromBits(bs)
	}
	for i, l := range loops {
		known := rtl.C("1")
		for _, x := range at[i] {
			if x.Net == 0 { // it drives itself, or is a constant now
				if !x.Const.Defined() {
					known = rtl.C("0")
				}
			} else if k, ok := c.known[x]; ok {
				known = b.And(known, bitSig(k))
			}
		}
		defined(b, i, l, known)
	}
	return &out, nil
}

// split makes gates of the operators in loops that have a result for
// every operand. An x among the operands becomes a free value.
func (c *cutter) split() error {
	s := splitter{b: c.b, left: c.left}
	for _, g := range c.m.Order(c.r) {
		if !g.Cyclic {
			continue
		}
		for _, id := range g.Cells {
			x := c.m.Cells[id]
			switch x.Kind {
			case rtl.Div, rtl.Mod, rtl.ModFloor, rtl.Shiftx:
				continue
			}
			if !x.Kind.Comb() {
				continue
			}
			c.b.Scope, c.b.Srcs, c.b.Hint = x.Scope, x.Srcs, x.Name
			x.Inputs(func(_ string, o *rtl.Sig) {
				bs := o.Bits()
				for i := range bs {
					if bs[i] = c.r.Bit(bs[i]); unknown(bs[i]) {
						bs[i] = c.free()
					}
				}
				*o = rtl.FromBits(bs)
			})
			if single(c.m, &x) {
				c.m.Cells[id] = x
				continue
			}
			c.m.RemoveCell(id)
			s.seen = map[gate]rtl.SigBit{}
			y := s.cell(&x, c.m.Nets[x.Y].Width)
			if x.Kind == rtl.Pmux {
				// Several selects at once have no result.
				some, two := zero, zero
				for _, k := range x.S.Bits() {
					two = s.or(two, s.and(some, k))
					some = s.or(some, k)
				}
				for i := range y {
					y[i] = s.mux(two, y[i], c.free())
				}
			}
			if s.left < 0 {
				return errSplit
			}
			c.m.Nets[x.Y].Assign = rtl.FromBits(y)
		}
	}
	return nil
}

var errSplit = errors.New("a combinational loop has too many gates")

// free is a value that nothing determines.
func (c *cutter) free() rtl.SigBit {
	n := c.b.Net("$loop", 1)
	c.b.Assign(n, rtl.C("x"))
	return rtl.SigBit{Net: n}
}

func bitSig(b rtl.SigBit) rtl.Sig { return rtl.FromBits(word{b}) }

type cutter struct {
	b    *rtl.Builder
	m    *rtl.Module
	r    *rtl.Resolver
	left int
	// known is 1 where the bit of a loop is known.
	known map[rtl.SigBit]rtl.SigBit
}

// A pair says that a bit is 1, or that it is 0; neither: not known.
type pair struct{ is1, is0 rtl.SigBit }

// knot replaces the gates that drive bits.
func (c *cutter) knot(bits []rtl.SigBit) error {
	driver := map[rtl.SigBit]rtl.CellID{}
	in := map[rtl.SigBit]bool{}
	for _, b := range bits {
		in[b] = true
	}
	for i := 1; i < len(c.m.Cells); i++ {
		x := &c.m.Cells[i]
		if b := (rtl.SigBit{Net: x.Y}); x.Y != 0 && in[b] {
			switch x.Kind {
			case rtl.Not, rtl.And, rtl.Or, rtl.Xor, rtl.Mux:
				driver[b] = rtl.CellID(i)
			}
		}
	}
	if len(driver) != len(bits) {
		return ErrKnot
	}
	// Depth first, an edge back to a gate on the path is cut.
	const (
		onPath = 1
		done   = 2
	)
	state := map[rtl.SigBit]int{}
	cut := map[rtl.SigBit]bool{}
	var order []rtl.SigBit
	reads := func(b rtl.SigBit) []rtl.SigBit {
		x := c.m.Cell(driver[b])
		var out []rtl.SigBit
		for _, s := range []rtl.Sig{x.A, x.B, x.S} {
			for _, o := range s.Bits() {
				if o = c.r.Bit(o); in[o] {
					out = append(out, o)
				}
			}
		}
		return out
	}
	type frame struct {
		b    rtl.SigBit
		deps []rtl.SigBit
	}
	for _, root := range bits {
		if state[root] != 0 {
			continue
		}
		state[root] = onPath
		path := []frame{{root, reads(root)}}
		for len(path) > 0 {
			f := &path[len(path)-1]
			if len(f.deps) == 0 {
				state[f.b] = done
				order = append(order, f.b)
				path = path[:len(path)-1]
				continue
			}
			n := f.deps[0]
			f.deps = f.deps[1:]
			switch state[n] {
			case onPath:
				cut[n] = true
			case 0:
				state[n] = onPath
				path = append(path, frame{n, reads(n)})
			}
		}
	}
	// Each round knows one more cut bit, or knows no more than the last.
	value := map[rtl.SigBit]pair{}
	for _, b := range bits {
		value[b] = pair{zero, zero}
	}
	s := &splitter{b: c.b}
	first := c.m.Cell(driver[bits[0]])
	c.b.Scope, c.b.Hint, c.b.Srcs = first.Scope, first.Name, first.Srcs
	read := func(b rtl.SigBit) pair {
		b = c.r.Bit(b)
		if in[b] {
			return value[b]
		}
		return pair{b, s.not(b)}
	}
	for range len(cut) + 1 {
		if c.left -= 4 * len(order); c.left < 0 {
			return errSplit
		}
		s.seen, s.left = map[gate]rtl.SigBit{}, 1<<30
		before := map[rtl.SigBit]pair{}
		for b := range cut {
			before[b] = value[b]
		}
		for _, b := range order {
			x := c.m.Cell(driver[b])
			one := func(o rtl.Sig) pair { return read(o.Bits()[0]) }
			a := one(x.A)
			var v pair
			switch x.Kind {
			case rtl.Not:
				v = pair{a.is0, a.is1}
			case rtl.And:
				y := one(x.B)
				v = pair{s.and(a.is1, y.is1), s.or(a.is0, y.is0)}
			case rtl.Or:
				y := one(x.B)
				v = pair{s.or(a.is1, y.is1), s.and(a.is0, y.is0)}
			case rtl.Xor:
				y := one(x.B)
				v = pair{
					s.or(s.and(a.is1, y.is0), s.and(a.is0, y.is1)),
					s.or(s.and(a.is1, y.is1), s.and(a.is0, y.is0)),
				}
			case rtl.Mux:
				y, sel := one(x.B), one(x.S)
				pick := func(p, q rtl.SigBit) rtl.SigBit {
					return s.or(s.or(s.and(sel.is1, q),
						s.and(sel.is0, p)), s.and(p, q))
				}
				v = pair{pick(a.is1, y.is1), pick(a.is0, y.is0)}
			}
			value[b] = v
		}
		if !slices.ContainsFunc(bits, func(b rtl.SigBit) bool {
			return cut[b] && value[b] != before[b]
		}) {
			break
		}
	}
	for _, b := range bits {
		v := value[b]
		k := s.or(v.is1, v.is0)
		c.known[b] = k
		y := v.is1
		if k != one {
			y = s.or(v.is1, s.and(s.not(k), c.free()))
		}
		c.m.RemoveCell(driver[b])
		c.m.Nets[b.Net].Assign = bitSig(y)
	}
	return nil
}

// Inner makes the assumptions of instances in d, a result of Cut that
// has the cells outer in the module it was flattened from, assertions:
// as one module, d would assume them of its own inputs.
func Inner(d *rtl.Design, outer *rtl.Module) {
	top := map[string]bool{}
	for i := range outer.Cells {
		top[outer.Cells[i].Name] = true
	}
	m := d.Modules[0]
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Kind != rtl.Assume || top[c.Name] {
			continue
		}
		if _, ok := c.Attr(rtl.AttrRestrict); ok {
			m.RemoveCell(rtl.CellID(i))
			continue
		}
		c.Kind, c.Attrs = rtl.Assert, slices.Clone(c.Attrs)
		c.SetAttr(rtl.AttrInner, "1")
	}
}
