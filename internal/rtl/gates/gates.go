// Package gates rewrites an RTL design into smaller parts that mean the
// same: memories into registers (Memories) and word operators into
// single-bit gates (Split). BLIF and everything else that works on bits
// starts here.
//
// Both follow the agreement law in one direction (docs/semantics.md,
// Q6): wherever the design is 0 or 1 the result is too, and where the
// design is x the result may have chosen a value, for example one of the
// selected inputs of a pmux with two selects. A tool that must keep
// every x free cannot use them as they are.
package gates

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// rewrite returns d with every module that has a body passed through f,
// which may add to and change the copy it gets.
func rewrite(
	d *rtl.Design, f func(b *rtl.Builder, c rtl.CellID) error,
) (*rtl.Design, error) {
	out := *d
	out.Modules = make([]*rtl.Module, len(d.Modules))
	for i, m := range d.Modules {
		n := *m
		n.Nets, n.Cells = slices.Clone(m.Nets), slices.Clone(m.Cells)
		out.Modules[i] = &n
		b := rtl.NewBuilder(&out, &n)
		for _, c := range ByName(m) {
			x := &m.Cells[c]
			b.Scope, b.Srcs, b.Hint = x.Scope, x.Srcs, x.Name
			if err := f(b, c); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", m.Name, x.Name, err)
			}
		}
	}
	return &out, nil
}

// ByName returns the cells of m in the order of their names, so that
// what is made of them does not depend on the order they were made in.
func ByName(m *rtl.Module) []rtl.CellID {
	var out []rtl.CellID
	for i := 1; i < len(m.Cells); i++ {
		if m.Cells[i].Name != "" {
			out = append(out, rtl.CellID(i))
		}
	}
	slices.SortFunc(out, func(a, b rtl.CellID) int {
		return strings.Compare(m.Cells[a].Name, m.Cells[b].Name)
	})
	return out
}

// Split replaces every combinational operator by not, and, or, xor and
// mux cells of one bit. The nets keep their names and widths. d must be
// valid; limit bounds the number of gates (P7).
func Split(d *rtl.Design, limit int) (*rtl.Design, error) {
	s := splitter{left: limit}
	return rewrite(d, func(b *rtl.Builder, id rtl.CellID) error {
		c := b.M.Cells[id]
		if !c.Kind.Comb() || single(b.M, &c) {
			return nil
		}
		b.M.RemoveCell(id)
		s.b, s.seen = b, map[gate]rtl.SigBit{}
		y := s.cell(&c, b.M.Nets[c.Y].Width)
		if s.left < 0 {
			return fmt.Errorf("the design has more than %d gates", limit)
		}
		b.M.Nets[c.Y].Assign = rtl.FromBits(y)
		return nil
	})
}

// single reports whether c is a gate already.
func single(m *rtl.Module, c *rtl.Cell) bool {
	switch c.Kind {
	case rtl.Not, rtl.And, rtl.Or, rtl.Xor, rtl.Mux:
		return m.Nets[c.Y].Width == 1
	}
	return false
}

type (
	word = []rtl.SigBit
	gate struct {
		kind    rtl.Kind
		a, b, s rtl.SigBit
	}
)

var (
	zero = rtl.SigBit{Const: rtl.Zero}
	one  = rtl.SigBit{Const: rtl.One}
	undf = rtl.SigBit{Const: rtl.X}
)

// splitter builds gates. seen holds those of the present cell, so that
// it has no gate twice.
type splitter struct {
	b    *rtl.Builder
	seen map[gate]rtl.SigBit
	left int
}

func (s *splitter) add(g gate) rtl.SigBit {
	if y, ok := s.seen[g]; ok {
		return y
	}
	if s.left--; s.left < 0 {
		return undf
	}
	c := rtl.Cell{Kind: g.kind, A: rtl.FromBits(word{g.a})}
	if g.kind != rtl.Not {
		c.B = rtl.FromBits(word{g.b})
	}
	if g.kind == rtl.Mux {
		c.S = rtl.FromBits(word{g.s})
	}
	_, id := s.b.Cell(c, 0, 1)
	y := rtl.SigBit{Net: id}
	s.seen[g] = y
	return y
}

func unknown(b rtl.SigBit) bool { return b.Net == 0 && !b.Const.Defined() }

func (s *splitter) not(a rtl.SigBit) rtl.SigBit {
	switch {
	case a == zero:
		return one
	case a == one:
		return zero
	case unknown(a):
		return undf
	}
	return s.add(gate{kind: rtl.Not, a: a})
}

func (s *splitter) and(a, b rtl.SigBit) rtl.SigBit {
	switch {
	case a == zero || b == zero:
		return zero
	case a == one || a == b:
		return b
	case b == one:
		return a
	}
	return s.add(gate{kind: rtl.And, a: a, b: b})
}

func (s *splitter) or(a, b rtl.SigBit) rtl.SigBit {
	switch {
	case a == one || b == one:
		return one
	case a == zero || a == b:
		return b
	case b == zero:
		return a
	}
	return s.add(gate{kind: rtl.Or, a: a, b: b})
}

func (s *splitter) xor(a, b rtl.SigBit) rtl.SigBit {
	switch {
	case unknown(a) || unknown(b):
		return undf
	case a == b:
		return zero
	case a == zero:
		return b
	case b == zero:
		return a
	case a == one:
		return s.not(b)
	case b == one:
		return s.not(a)
	}
	return s.add(gate{kind: rtl.Xor, a: a, b: b})
}

// mux is b if sel is 1 and a if it is 0.
func (s *splitter) mux(sel, a, b rtl.SigBit) rtl.SigBit {
	switch {
	case sel == zero || a == b:
		return a
	case sel == one:
		return b
	case a == zero && b == one:
		return sel
	case a == one && b == zero:
		return s.not(sel)
	}
	return s.add(gate{kind: rtl.Mux, a: a, b: b, s: sel})
}

func (s *splitter) muxes(sel rtl.SigBit, a, b word) word {
	out := make(word, len(a))
	for i := range a {
		out[i] = s.mux(sel, a[i], b[i])
	}
	return out
}

func (s *splitter) nots(a word) word {
	out := make(word, len(a))
	for i := range a {
		out[i] = s.not(a[i])
	}
	return out
}

// tree joins the bits with f in a balanced tree.
func tree(
	a word, f func(a, b rtl.SigBit) rtl.SigBit, none rtl.SigBit,
) rtl.SigBit {
	if len(a) == 0 {
		return none
	}
	a = slices.Clone(a)
	for len(a) > 1 {
		n := 0
		for i := 0; i < len(a); i += 2 {
			if i+1 < len(a) {
				a[n] = f(a[i], a[i+1])
			} else {
				a[n] = a[i]
			}
			n++
		}
		a = a[:n]
	}
	return a[0]
}

// add2 returns a + b + c, and the carry out.
func (s *splitter) add2(a, b word, c rtl.SigBit) (word, rtl.SigBit) {
	out := make(word, len(a))
	for i := range a {
		x := s.xor(a[i], b[i])
		out[i] = s.xor(x, c)
		c = s.or(s.and(a[i], b[i]), s.and(x, c))
	}
	return out, c
}

func (s *splitter) sub(a, b word) word {
	out, _ := s.add2(a, s.nots(b), one)
	return out
}

func (s *splitter) negIf(sel rtl.SigBit, a word) word {
	x := make(word, len(a))
	for i := range a {
		x[i] = s.xor(a[i], sel)
	}
	out, _ := s.add2(x, slices.Repeat(word{zero}, len(a)), sel)
	return out
}

func (s *splitter) mul(a, b word) word {
	w := len(a)
	sum := slices.Repeat(word{zero}, w)
	for i := range w {
		if b[i] == zero {
			continue
		}
		p := slices.Repeat(word{zero}, w-i)
		for j := range p {
			p[j] = s.and(a[j], b[i])
		}
		top, _ := s.add2(sum[i:], p, zero)
		copy(sum[i:], top)
	}
	return sum
}

// less is a < b.
func (s *splitter) less(a, b word, signed bool) rtl.SigBit {
	c := zero
	for i := range a {
		x, y := a[i], b[i]
		if signed && i == len(a)-1 {
			x, y = y, x
		}
		c = s.or(s.and(s.not(x), y), s.and(s.not(s.xor(x, y)), c))
	}
	return c
}

// divide returns quotient and remainder of unsigned numbers.
func (s *splitter) divide(a, b word) (q, r word) {
	w := len(a)
	q = make(word, w)
	r = slices.Repeat(word{zero}, w)
	bx := append(slices.Clone(b), zero)
	for i := w - 1; i >= 0; i-- {
		x := append(word{a[i]}, r...)
		diff, carry := s.add2(x, s.nots(bx), one)
		q[i] = carry
		r = s.muxes(carry, x[:w], diff[:w])
	}
	return q, r
}

// shift moves a towards bit 0 by the number b and fills with fill.
func (s *splitter) shift(a, b word, fill rtl.SigBit) word {
	w := len(a)
	var far word
	for i, x := range b {
		if i >= 30 || 1<<i >= w {
			far = append(far, x)
			continue
		}
		moved := make(word, w)
		for k := range moved {
			if moved[k] = fill; k+1<<i < w {
				moved[k] = a[k+1<<i]
			}
		}
		a = s.muxes(x, a, moved)
	}
	return s.muxes(tree(far, s.or, zero), a,
		slices.Repeat(word{fill}, w))
}

func reverse(a word) word {
	out := slices.Clone(a)
	slices.Reverse(out)
	return out
}

func ext(a rtl.Sig, w int, signed bool) word {
	return a.Extend(w, signed).Bits()
}

func (s *splitter) cell(c *rtl.Cell, w int) word {
	a, b, sel := c.A.Bits(), c.B.Bits(), c.S.Bits()
	out := make(word, w)
	each := func(f func(a, b rtl.SigBit) rtl.SigBit) word {
		for i := range out {
			out[i] = f(a[i], b[i])
		}
		return out
	}
	switch c.Kind {
	case rtl.Not:
		return s.nots(a)
	case rtl.Neg:
		return s.sub(slices.Repeat(word{zero}, w), a)
	case rtl.ReduceAnd:
		return word{tree(a, s.and, one)}
	case rtl.ReduceOr:
		return word{tree(a, s.or, zero)}
	case rtl.ReduceXor:
		return word{tree(a, s.xor, zero)}
	case rtl.And:
		return each(s.and)
	case rtl.Or:
		return each(s.or)
	case rtl.Xor:
		return each(s.xor)
	case rtl.Xnor:
		return s.nots(each(s.xor))
	case rtl.Add:
		out, _ = s.add2(a, b, zero)
		return out
	case rtl.Sub:
		return s.sub(a, b)
	case rtl.Mul:
		return s.mul(ext(c.A, w, c.Signed), ext(c.B, w, c.Signed))
	case rtl.Macc:
		p := s.mul(ext(c.A, w, c.Signed), ext(c.B, w, c.Signed))
		z := ext(c.C, w, c.Signed)
		if c.Sub {
			return s.sub(z, p)
		}
		out, _ = s.add2(p, z, zero)
		return out
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		return s.division(c.Kind, a, b, c.Signed)
	case rtl.Shl:
		return reverse(s.shift(reverse(a), b, zero))
	case rtl.Shr:
		return s.shift(a, b, zero)
	case rtl.Sshr:
		return s.shift(a, b, a[w-1])
	case rtl.Shiftx:
		for len(a) < w {
			a = append(a, undf)
		}
		return s.shift(a, b, undf)[:w]
	case rtl.Eq, rtl.Ne:
		d := make(word, len(a))
		for i := range a {
			d[i] = s.xor(a[i], b[i])
		}
		if c.Kind == rtl.Ne {
			return word{tree(d, s.or, zero)}
		}
		return word{tree(s.nots(d), s.and, one)}
	case rtl.Lt:
		return word{s.less(a, b, c.Signed)}
	case rtl.Ge:
		return word{s.not(s.less(a, b, c.Signed))}
	case rtl.Gt:
		return word{s.less(b, a, c.Signed)}
	case rtl.Le:
		return word{s.not(s.less(b, a, c.Signed))}
	case rtl.Mux:
		return s.muxes(sel[0], a, b)
	case rtl.Pmux:
		// A chain, unlike a tree or an and-or form, keeps every bit on
		// which the default and the possible choices agree.
		for i, x := range sel {
			a = s.muxes(x, a, b[i*w:(i+1)*w])
		}
		return a
	case rtl.Bmux:
		for _, x := range sel {
			n := len(a) / 2 / w
			next := make(word, n*w)
			for k := range n {
				copy(next[k*w:], s.muxes(x, a[2*k*w:(2*k+1)*w],
					a[(2*k+1)*w:(2*k+2)*w]))
			}
			a = next
		}
		return a
	case rtl.Demux:
		n := len(a)
		for k := range w / n {
			en := make(word, len(sel))
			for i, x := range sel {
				if en[i] = x; k>>i&1 == 0 {
					en[i] = s.not(x)
				}
			}
			on := tree(en, s.and, one)
			for i := range a {
				out[k*n+i] = s.and(on, a[i])
			}
		}
		return out
	}
	return slices.Repeat(word{undf}, w)
}

func (s *splitter) division(k rtl.Kind, a, b word, signed bool) word {
	w := len(a)
	if !signed {
		q, r := s.divide(a, b)
		if k == rtl.Div {
			return q
		}
		return r
	}
	sa, sb := a[w-1], b[w-1]
	q, r := s.divide(s.negIf(sa, a), s.negIf(sb, b))
	differ := s.xor(sa, sb)
	if k == rtl.Div {
		return s.negIf(differ, q)
	}
	r = s.negIf(sa, r)
	if k == rtl.Mod {
		return r
	}
	fix, _ := s.add2(r, b, zero)
	return s.muxes(s.and(differ, tree(r, s.or, zero)), r, fix)
}
