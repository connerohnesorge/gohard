package mc

import (
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// encoder translates the cones of a graph into the clauses of a solver,
// node by node as they are asked for. Latches and inputs become free
// variables. Trees of ANDs that nothing else uses become one gate, and
// exclusive ors and multiplexers four or six clauses without inner
// variables.
type encoder struct {
	g    *aig.Graph
	s    *sat.Solver
	vars []int32 // by node: variable + 1, or 0
	refs []uint8 // by node: fanout count, up to 2
	seen int     // nodes counted into refs

	stack []int
	gate  []aig.Lit
	lits  []sat.Lit
}

func newEncoder(g *aig.Graph, s *sat.Solver) *encoder {
	return &encoder{g: g, s: s}
}

// sync extends the tables to the nodes added since the last call.
func (e *encoder) sync() {
	n := e.g.NumNodes()
	if cap(e.vars) < n {
		e.vars = append(make([]int32, 0, 2*n), e.vars...)
		e.refs = append(make([]uint8, 0, 2*n), e.refs...)
	}
	e.vars, e.refs = e.vars[:n], e.refs[:n]
	for ; e.seen < n; e.seen++ {
		if e.g.IsAnd(e.seen) {
			a, b := e.g.Fanins(e.seen)
			e.ref(a.Node())
			e.ref(b.Node())
		}
	}
}

func (e *encoder) ref(n int) {
	if e.refs[n] < 2 {
		e.refs[n]++
	}
}

// has reports whether the node of l has a variable.
func (e *encoder) has(l aig.Lit) bool { return e.vars[l.Node()] != 0 }

// peek returns the solver literal of l, whose node has a variable.
func (e *encoder) peek(l aig.Lit) sat.Lit {
	return sat.MkLit(int(e.vars[l.Node()]-1), l.Neg())
}

// lit returns the solver literal of l, adding its cone.
func (e *encoder) lit(l aig.Lit) sat.Lit {
	if len(e.vars) != e.g.NumNodes() {
		e.sync()
	}
	e.stack = append(e.stack[:0], l.Node())
	for len(e.stack) > 0 {
		n := e.stack[len(e.stack)-1]
		if e.vars[n] != 0 {
			e.stack = e.stack[:len(e.stack)-1]
			continue
		}
		if !e.g.IsAnd(n) {
			v := e.newVar(n)
			if n == 0 {
				e.s.AddClause(sat.MkLit(v, true))
			}
			continue
		}
		kind := e.collect(n)
		ready := true
		for _, f := range e.gate {
			if e.vars[f.Node()] == 0 {
				ready = false
				e.stack = append(e.stack, f.Node())
			}
		}
		if ready {
			e.define(n, kind)
		}
	}
	return e.peek(l)
}

func (e *encoder) newVar(n int) int {
	v := e.s.NewVar()
	e.vars[n] = int32(v + 1)
	return v
}

type gateKind uint8

const (
	andGate gateKind = iota
	xorGate          // gate[0] ^ gate[1]
	muxGate          // gate[0] ? gate[1] : gate[2]
)

// collect puts the operands of the gate rooted at n into e.gate.
func (e *encoder) collect(n int) gateKind {
	a, b := e.g.Fanins(n)
	e.gate = e.gate[:0]
	if s, t, f, ok := muxOf(e.g, a, b); ok {
		if t == f.Not() {
			e.gate = append(e.gate, s, f)
			return xorGate
		}
		e.gate = append(e.gate, s, t, f)
		return muxGate
	}
	e.gate = append(e.gate, a, b)
	for i := 0; i < len(e.gate) && len(e.gate) < 64; {
		l := e.gate[i]
		m := l.Node()
		if l.Neg() || !e.g.IsAnd(m) || e.refs[m] > 1 || e.vars[m] != 0 {
			i++
			continue
		}
		x, y := e.g.Fanins(m)
		if _, _, _, ok := muxOf(e.g, x, y); ok {
			i++
			continue
		}
		e.gate[i] = x
		e.gate = append(e.gate, y)
	}
	return andGate
}

// muxOf matches a & b, both negated ANDs, with !(s & !t) & !(!s & !f),
// which is s ? t : f.
func muxOf(g *aig.Graph, a, b aig.Lit) (s, t, f aig.Lit, ok bool) {
	if !a.Neg() || !b.Neg() || !g.IsAnd(a.Node()) || !g.IsAnd(b.Node()) {
		return 0, 0, 0, false
	}
	p, q := g.Fanins(a.Node())
	r, u := g.Fanins(b.Node())
	switch {
	case p == r.Not():
		return p, q.Not(), u.Not(), true
	case p == u.Not():
		return p, q.Not(), r.Not(), true
	case q == r.Not():
		return q, p.Not(), u.Not(), true
	case q == u.Not():
		return q, p.Not(), r.Not(), true
	}
	return 0, 0, 0, false
}

// define adds the clauses of node n over the gate in e.gate.
func (e *encoder) define(n int, kind gateKind) {
	ls := e.lits[:0]
	for _, f := range e.gate {
		ls = append(ls, e.peek(f))
	}
	o := sat.MkLit(e.newVar(n), false)
	s := e.s
	switch kind {
	case xorGate:
		a, b := ls[0], ls[1]
		s.AddClause(o^1, a, b)
		s.AddClause(o^1, a^1, b^1)
		s.AddClause(o, a^1, b)
		s.AddClause(o, a, b^1)
	case muxGate:
		c, t, f := ls[0], ls[1], ls[2]
		s.AddClause(c^1, t^1, o)
		s.AddClause(c^1, t, o^1)
		s.AddClause(c, f^1, o)
		s.AddClause(c, f, o^1)
		s.AddClause(t^1, f^1, o)
		s.AddClause(t, f, o^1)
	default:
		for i, l := range ls {
			s.AddClause(o^1, l)
			ls[i] = l ^ 1
		}
		ls = append(ls, o)
		s.AddClause(ls...)
	}
	e.lits = ls
}
