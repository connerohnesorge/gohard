package model

import (
	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// cell returns the output of a combinational operator: the table of
// docs/rtl-ir.md in terms of the transition system. Where the table
// says x the result is an unknown value of the cell.
func (f *frame) cell(id rtl.CellID) ts.Node {
	b, s := f.b, f.b.s
	c := b.m.Cell(id)
	w := b.m.Nets[c.Y].Width
	in := func(x rtl.Sig, port string) ts.Node { return f.sig(x, id, port) }
	wide := func(x rtl.Sig, port string) ts.Node {
		return s.Extend(in(x, port), w, c.Signed)
	}
	unknown := func() ts.Node {
		return b.free(freeKey{cell: id, part: "y"}, w)
	}
	switch c.Kind {
	case rtl.Not:
		return s.Not(in(c.A, "a"))
	case rtl.Neg:
		return s.Neg(in(c.A, "a"))
	case rtl.ReduceAnd:
		return s.RedAnd(in(c.A, "a"))
	case rtl.ReduceOr:
		return s.RedOr(in(c.A, "a"))
	case rtl.ReduceXor:
		return s.RedXor(in(c.A, "a"))
	case rtl.Mul:
		return s.Mul(wide(c.A, "a"), wide(c.B, "b"))
	case rtl.Macc:
		p := s.Mul(wide(c.A, "a"), wide(c.B, "b"))
		if c.Sub {
			return s.Sub(wide(c.C, "c"), p)
		}
		return s.Add(p, wide(c.C, "c"))
	case rtl.Pmux:
		return f.pmux(c, id, w, unknown)
	case rtl.Bmux:
		sel := in(c.S, "s")
		words := parts(s, in(c.A, "a"), w)
		for i := range s.Width(sel) {
			x := s.Slice(sel, i, 1)
			next := make([]ts.Node, len(words)/2)
			for k := range next {
				next[k] = s.Ite(x, words[2*k+1], words[2*k])
			}
			words = next
		}
		return words[0]
	case rtl.Demux:
		a, sel := in(c.A, "a"), in(c.S, "s")
		zero := s.Const(rtl.Fill(s.Width(a), rtl.Zero))
		n := w / s.Width(a)
		out := make([]ts.Node, n)
		for i := range out {
			out[n-1-i] = s.Ite(s.Eq(sel,
				s.Uint(s.Width(sel), uint64(i))), a, zero)
		}
		return s.Cat(out...)
	case rtl.Mux:
		return s.Ite(in(c.S, "s"), in(c.B, "b"), in(c.A, "a"))
	}
	x, y := in(c.A, "a"), in(c.B, "b")
	switch c.Kind {
	case rtl.And:
		return s.And(x, y)
	case rtl.Or:
		return s.Or(x, y)
	case rtl.Xor:
		return s.Xor(x, y)
	case rtl.Xnor:
		return s.Not(s.Xor(x, y))
	case rtl.Add:
		return s.Add(x, y)
	case rtl.Sub:
		return s.Sub(x, y)
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		zero := s.Const(rtl.Fill(w, rtl.Zero))
		by0 := s.Eq(y, zero)
		if s.True(by0) {
			return unknown()
		}
		v := division(s, c.Kind, x, y, c.Signed)
		if s.False(by0) {
			return v
		}
		return s.Ite(by0, unknown(), v)
	case rtl.Shl, rtl.Shr, rtl.Sshr:
		op := map[rtl.Kind]ts.Op{
			rtl.Shl: ts.Shl, rtl.Shr: ts.Lshr, rtl.Sshr: ts.Ashr,
		}[c.Kind]
		n := max(w, s.Width(y))
		v := s.Shift(op, s.Extend(x, n, c.Kind == rtl.Sshr),
			s.Extend(y, n, false))
		return s.Slice(v, 0, w)
	case rtl.Shiftx:
		wa := s.Width(x)
		n := max(w, wa, s.Width(y))
		by := s.Extend(y, n, false)
		inside := s.Extend(s.Const(rtl.Fill(wa, rtl.One)), n, false)
		v := s.Slice(s.Shift(ts.Lshr, s.Extend(x, n, false), by), 0, w)
		m := s.Slice(s.Shift(ts.Lshr, inside, by), 0, w)
		if s.True(s.RedAnd(m)) {
			return v
		}
		return s.Or(v, s.And(unknown(), s.Not(m)))
	case rtl.Eq:
		return s.Eq(x, y)
	case rtl.Ne:
		return s.Not(s.Eq(x, y))
	}
	less := s.Ult
	if c.Signed {
		less = s.Slt
	}
	switch c.Kind {
	case rtl.Lt:
		return less(x, y)
	case rtl.Ge:
		return s.Not(less(x, y))
	case rtl.Gt:
		return less(y, x)
	case rtl.Le:
		return s.Not(less(y, x))
	}
	panic("model: no operator " + c.Kind.String())
}

// parts cuts n into words of w bits, the lowest first.
func parts(s *ts.System, n ts.Node, w int) []ts.Node {
	out := make([]ts.Node, s.Width(n)/w)
	for i := range out {
		out[i] = s.Slice(n, i*w, w)
	}
	return out
}

func (f *frame) pmux(c *rtl.Cell, id rtl.CellID, w int,
	unknown func() ts.Node,
) ts.Node {
	s := f.b.s
	sel := parts(s, f.sig(c.S, id, "s"), 1)
	cases := parts(s, f.sig(c.B, id, "b"), w)
	v := f.sig(c.A, id, "a")
	one, several := s.Bool(false), s.Bool(false)
	for i, x := range sel {
		v = s.Ite(x, cases[i], v)
		several = s.Or(several, s.And(one, x))
		one = s.Or(one, x)
	}
	if exclusive(s, sel) || s.False(several) {
		return v
	}
	return s.Ite(several, unknown(), v)
}

// exclusive reports whether at most one of the bits can be 1 because
// they compare one value with different constants, as a case statement
// does.
func exclusive(s *ts.System, sel []ts.Node) bool {
	var of ts.Node
	seen := map[ts.Node]bool{}
	for _, x := range sel {
		e := s.Expr(x)
		if e.Op != ts.Eq {
			return false
		}
		if _, ok := s.Value(e.A); ok {
			e.A, e.B = e.B, e.A
		}
		if _, ok := s.Value(e.B); !ok || seen[e.B] ||
			of != 0 && of != e.A {
			return false
		}
		of, seen[e.B] = e.A, true
	}
	return true
}

func division(s *ts.System, k rtl.Kind, a, b ts.Node,
	signed bool,
) ts.Node {
	if !signed {
		if k == rtl.Div {
			return s.UDiv(a, b)
		}
		return s.URem(a, b)
	}
	w := s.Width(a)
	sa, sb := s.Slice(a, w-1, 1), s.Slice(b, w-1, 1)
	abs := func(n, neg ts.Node) ts.Node { return s.Ite(neg, s.Neg(n), n) }
	ua, ub := abs(a, sa), abs(b, sb)
	differ := s.Xor(sa, sb)
	if k == rtl.Div {
		return abs(s.UDiv(ua, ub), differ)
	}
	r := abs(s.URem(ua, ub), sa)
	if k == rtl.Mod {
		return r
	}
	return s.Ite(s.And(differ, s.RedOr(r)), s.Add(r, b), r)
}
