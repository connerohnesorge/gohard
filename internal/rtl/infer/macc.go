package infer

import (
	"strconv"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// fuseProducts makes one macc cell of a product and the sum that alone
// reads it. A product with a constant stays: it is a few additions.
func fuseProducts(m *rtl.Module) {
	x := newIndex(m)
	for i := 1; i < len(m.Cells); i++ {
		c := m.Cell(rtl.CellID(i))
		if c.Kind != rtl.Add && c.Kind != rtl.Sub {
			continue
		}
		if x.fuse(c, c.B, c.A) || c.Kind == rtl.Add &&
			x.fuse(c, c.A, c.B) {
			// The product is gone, with its operands' uses.
			x = newIndex(m)
		}
	}
}

// noteMaccs notes the products with the registers around them: hard
// multipliers have an adder and registers of their own.
func noteMaccs(m *rtl.Module) {
	x := newIndex(m)
	for i := 1; i < len(m.Cells); i++ {
		c := m.Cell(rtl.CellID(i))
		if x.users(c.Y) == 0 {
			continue // a product fused away
		}
		if c.Kind == rtl.Macc || c.Kind == rtl.Mul && x.variable(c) {
			x.noteMacc(rtl.CellID(i))
		}
	}
}

// variable reports whether neither operand of a product is constant.
func (x *index) variable(c *rtl.Cell) bool {
	_, a := x.r.Sig(c.A).Const()
	_, b := x.r.Sig(c.B).Const()
	return !a && !b
}

// fuse makes the sum or difference c of the addend and a product a
// macc.
func (x *index) fuse(c *rtl.Cell, product, addend rtl.Sig) bool {
	p := x.r.Sig(product)
	if len(p) == 0 || p[0].Net == 0 || p[0].Lo != 0 {
		return false
	}
	n := p[0].Net
	id := x.driver[n]
	if id == 0 || x.m.Cell(id).Kind != rtl.Mul {
		return false
	}
	mul := x.m.Cell(id)
	w, pw := x.m.Net(c.Y).Width, x.m.Net(n).Width
	reads := 0
	for _, k := range p {
		if k.Net == n {
			reads++
		}
	}
	if !x.variable(mul) || x.users(n) > reads {
		return false
	}
	low := p[0].Width
	if low < w {
		// The rest must be the extension of a product without loss.
		if low != pw || pw < mul.A.Width()+mul.B.Width() ||
			!p.Same(x.m.Sig(n).Extend(w, mul.Signed)) {
			return false
		}
	}
	// The product's low bits do not depend on how it was extended if
	// both operands have all of them.
	c.A, c.B, c.C = mul.A, mul.B, addend
	c.Sub, c.Kind, c.Signed = c.Kind == rtl.Sub, rtl.Macc, mul.Signed
	c.Srcs = rtl.MergeSrcs(c.Srcs, mul.Srcs)
	return true
}

// noteMacc records the shape of a product: the widths, and which of its
// inputs and results have a register of the same clock.
func (x *index) noteMacc(id rtl.CellID) {
	c := x.m.Cell(id)
	reg := func(s rtl.Sig) *rtl.Cell {
		s = x.r.Sig(s)
		var out *rtl.Cell
		for _, k := range s {
			if k.Net == 0 {
				continue
			}
			d := x.driver[k.Net]
			if d == 0 || x.m.Cell(d).Kind != rtl.Dff ||
				out != nil && out != x.m.Cell(d) {
				return nil
			}
			out = x.m.Cell(d)
		}
		return out
	}
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return ""
	}
	format := "unsigned"
	if c.Signed {
		format = "signed"
	}
	form := "a*b"
	switch {
	case c.Kind == rtl.Macc && c.Sub:
		form = "c-a*b"
	case c.Kind == rtl.Macc:
		form = "a*b+c"
	}
	out := x.outputReg(c.Y)
	acc := false
	if c.Kind == rtl.Macc && out != 0 {
		if n, ok := x.m.Whole(x.r.Sig(c.C)); ok {
			acc = n == x.m.Cell(out).Y
		}
	}
	size := func(s rtl.Sig) string { return strconv.Itoa(s.Width()) }
	note(x.m, NoteMacc, c.Name, c.Srcs,
		rtl.Attr{Key: "form", Value: form},
		rtl.Attr{Key: "format", Value: format},
		rtl.Attr{Key: "size", Value: size(c.A) + "x" + size(c.B)},
		rtl.Attr{Key: "accumulates", Value: yes(acc)},
		rtl.Attr{Key: "reg_a", Value: yes(reg(c.A) != nil)},
		rtl.Attr{Key: "reg_b", Value: yes(reg(c.B) != nil)},
		rtl.Attr{Key: "reg_p", Value: yes(out != 0)})
}

// outputReg returns the register that alone loads all of net n, also
// through the multiplexers of a clear; 0 if there is none.
func (x *index) outputReg(n rtl.NetID) rtl.CellID {
	found := rtl.CellID(0)
	for i := 1; i < len(x.m.Cells); i++ {
		c := x.m.Cell(rtl.CellID(i))
		if c.Kind != rtl.Dff {
			continue
		}
		for _, leaf := range x.arms(c.Reg.D, 4) {
			if k, ok := x.m.Whole(leaf); ok && k == n {
				if found != 0 {
					return 0
				}
				found = rtl.CellID(i)
			}
		}
	}
	return found
}

// arms returns what the multiplexers in front of s choose from, to a
// depth: resolved operands, each once.
func (x *index) arms(s rtl.Sig, depth int) []rtl.Sig {
	type key struct {
		id    rtl.CellID
		lo, w int
	}
	seen := map[key]bool{}
	var out []rtl.Sig
	var walk func(s rtl.Sig, depth int)
	walk = func(s rtl.Sig, depth int) {
		s = x.r.Sig(s)
		if len(s) != 1 || s[0].Net == 0 || depth == 0 {
			out = append(out, s)
			return
		}
		id := x.driver[s[0].Net]
		c := x.m.Cell(id)
		if c.Kind != rtl.Mux && c.Kind != rtl.Pmux {
			out = append(out, s)
			return
		}
		k := key{id, s[0].Lo, s[0].Width}
		if seen[k] {
			return
		}
		seen[k] = true
		w := x.m.Net(s[0].Net).Width
		walk(c.A.Slice(k.lo, k.w), depth-1)
		for i := 0; i < c.B.Width(); i += w {
			walk(c.B.Slice(i+k.lo, k.w), depth-1)
		}
	}
	walk(s, depth)
	return out
}
