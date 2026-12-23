package ts

import (
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
)

// gates builds single-bit logic: an and-inverter graph, or one-bit
// nodes of a System. Words are least significant bit first.
type gates[B comparable] interface {
	bit(v bool) B
	Not(a B) B
	And(a, b B) B
	Or(a, b B) B
	Xor(a, b B) B
	Mux(s, t, e B) B
	all(bs []B) B
	any(bs []B) B
}

// blaster turns word operators into gates. This is the only place that
// says what an operator means in bits.
type blaster[B comparable, G gates[B]] struct{ g G }

func (x blaster[B, G]) not(a []B) []B {
	out := make([]B, len(a))
	for i := range a {
		out[i] = x.g.Not(a[i])
	}
	return out
}

func (x blaster[B, G]) mux(s B, t, e []B) []B {
	out := make([]B, len(t))
	for i := range t {
		out[i] = x.g.Mux(s, t[i], e[i])
	}
	return out
}

// add returns a + b + c and the carry out.
func (x blaster[B, G]) add(a, b []B, c B) ([]B, B) {
	g, out := x.g, make([]B, len(a))
	for i := range a {
		p := g.Xor(a[i], b[i])
		out[i] = g.Xor(p, c)
		c = g.Or(g.And(a[i], b[i]), g.And(p, c))
	}
	return out, c
}

func (x blaster[B, G]) mul(a, b []B) []B {
	w := len(a)
	zero := x.g.bit(false)
	sum := slices.Repeat([]B{zero}, w)
	for i := range w {
		if b[i] == zero {
			continue
		}
		p := make([]B, w-i)
		for j := range p {
			p[j] = x.g.And(a[j], b[i])
		}
		top, _ := x.add(sum[i:], p, zero)
		copy(sum[i:], top)
	}
	return sum
}

// divide returns the unsigned quotient and remainder.
func (x blaster[B, G]) divide(a, b []B) (q, r []B) {
	w := len(a)
	zero, one := x.g.bit(false), x.g.bit(true)
	q, r = make([]B, w), slices.Repeat([]B{zero}, w)
	nb := x.not(append(slices.Clone(b), zero))
	for i := w - 1; i >= 0; i-- {
		t := append([]B{a[i]}, r...)
		diff, carry := x.add(t, nb, one)
		q[i] = carry
		r = x.mux(carry, diff[:w], t[:w])
	}
	return q, r
}

// shift moves a towards bit 0 by the number b and fills with fill.
func (x blaster[B, G]) shift(a, b []B, fill B) []B {
	w := len(a)
	var far []B
	for i, s := range b {
		if i >= 30 || 1<<i >= w {
			far = append(far, s)
			continue
		}
		moved := make([]B, w)
		for k := range moved {
			if moved[k] = fill; k+1<<i < w {
				moved[k] = a[k+1<<i]
			}
		}
		a = x.mux(s, moved, a)
	}
	return x.mux(x.g.any(far), slices.Repeat([]B{fill}, w), a)
}

func (x blaster[B, G]) less(a, b []B) B {
	c := x.g.bit(false)
	for i := range a {
		differ := x.g.Xor(a[i], b[i])
		c = x.g.Mux(differ, b[i], c)
	}
	return c
}

func reversed[B any](a []B) []B {
	a = slices.Clone(a)
	slices.Reverse(a)
	return a
}

// expr returns the bits of e, given those of its operands.
func (x blaster[B, G]) expr(e *Expr, a, b, c []B) []B {
	g := x.g
	each := func(f func(a, b B) B) []B {
		out := make([]B, len(a))
		for i := range a {
			out[i] = f(a[i], b[i])
		}
		return out
	}
	switch e.Op {
	case Const:
		out := make([]B, e.Width)
		for i := range out {
			out[i] = g.bit(e.Val[e.Width-1-i] == '1')
		}
		return out
	case Not:
		return x.not(a)
	case RedXor:
		p := a[0]
		for _, y := range a[1:] {
			p = g.Xor(p, y)
		}
		return []B{p}
	case And:
		return each(g.And)
	case Or:
		return each(g.Or)
	case Xor:
		return each(g.Xor)
	case Add:
		out, _ := x.add(a, b, g.bit(false))
		return out
	case Mul:
		return x.mul(a, b)
	case UDiv:
		q, _ := x.divide(a, b)
		return q
	case URem:
		_, r := x.divide(a, b)
		return r
	case Shl:
		return reversed(x.shift(reversed(a), b, g.bit(false)))
	case Lshr:
		return x.shift(a, b, g.bit(false))
	case Ashr:
		return x.shift(a, b, a[len(a)-1])
	case Eq:
		return []B{g.all(x.not(each(g.Xor)))}
	case Ult:
		return []B{x.less(a, b)}
	case Slt:
		n := len(a) - 1
		a, b = slices.Clone(a), slices.Clone(b)
		a[n], b[n] = b[n], a[n]
		return []B{x.less(a, b)}
	case Concat:
		return append(slices.Clone(b), a...)
	case Slice:
		return a[e.Lo : e.Lo+e.Width]
	case Ite:
		return x.mux(c[0], a, b)
	}
	panic("ts: no such operator")
}

// cone returns the nodes roots depend on without going through a node
// for which stop is true, in ascending order, which is topological.
// States are leaves.
func (s *System) cone(roots []Node, stop func(Node) bool) []Node {
	var todo, out []Node
	seen := map[Node]bool{0: true}
	add := func(n Node) {
		if !seen[n] && !stop(n) {
			seen[n] = true
			todo = append(todo, n)
		}
	}
	for _, n := range roots {
		add(n)
	}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		out = append(out, n)
		e := &s.exprs[n]
		add(e.A)
		add(e.B)
		add(e.C)
	}
	slices.Sort(out)
	return out
}

// Leaves calls f for every input and state the nodes read.
func (s *System) Leaves(f func(v *Var, state bool), nodes ...Node) {
	for _, n := range s.cone(nodes, func(Node) bool { return false }) {
		switch e := &s.exprs[n]; e.Op {
		case Input:
			f(&s.Inputs[e.Lo], false)
		case State:
			f(&s.States[e.Lo], true)
		}
	}
}

// oneBit builds one-bit nodes.
type oneBit struct{ *System }

func (s oneBit) bit(v bool) Node       { return s.Bool(v) }
func (s oneBit) Mux(c, t, e Node) Node { return s.Ite(c, t, e) }
func (s oneBit) all(bs []Node) Node    { return s.AndAll(bs...) }
func (s oneBit) any(bs []Node) Node    { return s.OrAll(bs...) }
func (s oneBit) leaf(n Node, w int) []Node {
	out := make([]Node, w)
	for i := range out {
		out[i] = s.Slice(n, i, 1)
	}
	return out
}

// Bits returns n as one-bit nodes, least significant first, with every
// word operator below it worked out in bits: bit i then only reads what
// it depends on.
func (s *System) Bits(n Node) []Node {
	known := func(m Node) bool { return s.bits[m] != nil }
	x := blaster[Node, oneBit]{oneBit{s}}
	for _, m := range s.cone([]Node{n}, known) {
		e := s.exprs[m]
		if e.Op == Input || e.Op == State {
			s.bits[m] = x.g.leaf(m, e.Width)
			continue
		}
		s.bits[m] = x.expr(&e, s.bits[e.A], s.bits[e.B], s.bits[e.C])
	}
	return s.bits[n]
}

// graph builds AND nodes, up to a limit.
type graph struct {
	*aig.Graph
	limit int
}

func (g graph) check(l aig.Lit) aig.Lit {
	if g.NumNodes() > g.limit {
		panic(ErrLimit)
	}
	return l
}

func (g graph) bit(v bool) aig.Lit {
	if v {
		return aig.True
	}
	return aig.False
}
func (g graph) Not(a aig.Lit) aig.Lit    { return a.Not() }
func (g graph) And(a, b aig.Lit) aig.Lit { return g.check(g.Graph.And(a, b)) }
func (g graph) all(ls []aig.Lit) aig.Lit { return g.AndN(ls...) }
func (g graph) any(ls []aig.Lit) aig.Lit { return g.OrN(ls...) }

// Bit is one bit of an input or a state.
type Bit struct {
	Var int // index in Inputs or States
	Bit int
}

// A BitModel is a System in bits.
type BitModel struct {
	*aig.Graph
	// InputBits and LatchBits give the bit each input and latch of the
	// graph stands for.
	InputBits, LatchBits []Bit
}

// Blast returns the system as an and-inverter graph of at most limit
// nodes. Props, Constraints, Justice and Fairness keep their order.
// Inputs and states nothing reads are kept, so the names of a trace do
// not depend on the property.
func (s *System) Blast(limit int) (m *BitModel, err error) {
	err = Guard(func() error {
		m = s.blast(limit)
		return nil
	})
	return m, err
}

func (s *System) blast(limit int) *BitModel {
	g := graph{aig.New(), min(limit, aig.MaxNodes-1)}
	m := &BitModel{Graph: g.Graph}
	val := make([][]aig.Lit, len(s.exprs))
	for i, v := range s.Inputs {
		w := s.Width(v.Node)
		ls := make([]aig.Lit, w)
		for b := range ls {
			ls[b] = g.check(g.AddInput(BitName(v.Name, b, w)))
			m.InputBits = append(m.InputBits, Bit{i, b})
		}
		val[v.Node] = ls
	}
	for i, v := range s.States {
		w := s.Width(v.Node)
		ls := make([]aig.Lit, w)
		for b := range ls {
			ls[b] = g.check(g.AddLatch(BitName(v.Name, b, w),
				aig.Init(v.Init.Bit(b))))
			m.LatchBits = append(m.LatchBits, Bit{i, b})
		}
		val[v.Node] = ls
	}
	x := blaster[aig.Lit, graph]{g}
	for _, n := range s.cone(s.Roots(), func(n Node) bool {
		return val[n] != nil
	}) {
		e := &s.exprs[n]
		val[n] = x.expr(e, val[e.A], val[e.B], val[e.C])
	}
	for _, v := range s.States {
		for b, l := range val[v.Node] {
			g.SetNext(l, val[v.Next][b])
		}
	}
	for _, p := range s.Props {
		if p.Cover {
			g.AddCover(p.Name, val[p.Bad][0])
		} else {
			g.AddBad(p.Name, val[p.Bad][0])
		}
	}
	for _, o := range s.Outputs {
		for b, l := range val[o.Node] {
			g.AddOutput(BitName(o.Name, b, len(val[o.Node])), l)
		}
	}
	for _, c := range s.Constraints {
		g.AddConstraint(c.Name, val[c.Node][0])
	}
	for _, j := range s.Justice {
		g.AddJustice(j.Name, val[j.Node][0])
	}
	for _, f := range s.Fairness {
		g.AddFairness(f.Name, val[f.Node][0])
	}
	return m
}

// Roots returns the nodes the system is read through.
func (s *System) Roots() []Node {
	var out []Node
	for _, v := range s.States {
		out = append(out, v.Next)
	}
	for _, p := range s.Props {
		out = append(out, p.Bad)
	}
	for _, l := range [][]Named{s.Outputs, s.Constraints, s.Justice,
		s.Fairness} {
		for _, x := range l {
			out = append(out, x.Node)
		}
	}
	return out
}
