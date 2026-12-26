package mc

import (
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v3/internal/formal/sat"
)

// encoder translates the cones of a graph into the clauses of a solver,
// node by node as they are asked for. Latches and inputs become free
// variables. Trees of ANDs that nothing else uses become one gate, and
// exclusive ors and multiplexers four or six clauses without inner
// variables. The new nodes of a request that are not wanted themselves
// are then substituted away while that adds few clauses, so most nodes
// never get a variable. One that a later request needs is defined
// again, which adds nothing the clauses do not imply.
type encoder struct {
	g    *aig.Graph
	s    *sat.Solver
	vars []int32 // by node: variable + 1, or 0
	refs []uint8 // by node: fanout count, up to 2
	seen int     // nodes counted into refs

	stack []int
	gate  []aig.Lit
	buf   []sat.Lit

	// The request being encoded, over graph literals.
	cls   []gateClause
	local []int32   // by node: index into nodes + 1, or 0
	nodes []int     // the new nodes, fanins first
	occ   [][]int32 // by index in nodes: the clauses with the node
	keep  []bool    // by index in nodes: it needs a variable
}

// gateClause is a clause that belongs to the definition of node def.
type gateClause struct {
	lits []aig.Lit
	def  int
	dead bool
}

func newEncoder(g *aig.Graph, s *sat.Solver) *encoder {
	return &encoder{g: g, s: s}
}

// sync extends the tables to the nodes added since the last call.
func (e *encoder) sync() {
	n := e.g.NumNodes()
	if cap(e.vars) < n {
		e.vars = append(make([]int32, 0, 2*n), e.vars...)
		e.local = append(make([]int32, 0, 2*n), e.local...)
		e.refs = append(make([]uint8, 0, 2*n), e.refs...)
	}
	e.vars, e.refs, e.local = e.vars[:n], e.refs[:n], e.local[:n]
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
func (e *encoder) has(l aig.Lit) bool {
	return l.Node() < len(e.vars) && e.vars[l.Node()] != 0
}

// peek returns the solver literal of l, whose node has a variable.
func (e *encoder) peek(l aig.Lit) sat.Lit {
	return sat.MkLit(int(e.vars[l.Node()]-1), l.Neg())
}

// lit returns the solver literal of l, adding its cone.
func (e *encoder) lit(l aig.Lit) sat.Lit {
	if !e.has(l) {
		e.add([]aig.Lit{l}, nil)
	}
	return e.peek(l)
}

// add gives every literal of roots a variable and its cone's clauses.
// The literals of keep get a variable too if they are in the cone.
func (e *encoder) add(roots, keep []aig.Lit) {
	if len(e.vars) != e.g.NumNodes() {
		e.sync()
	}
	for _, r := range roots {
		e.cone(r.Node())
	}
	for _, ls := range [][]aig.Lit{roots, keep} {
		for _, l := range ls {
			if n := l.Node(); n < len(e.local) && e.local[n] != 0 {
				e.keep[e.local[n]-1] = true
			}
		}
	}
	if len(e.nodes) > 1 {
		e.substitute()
	}
	for i, n := range e.nodes {
		if e.keep[i] {
			e.vars[n] = int32(e.s.NewVar() + 1)
		}
		e.local[n] = 0
	}
	for _, c := range e.cls {
		if c.dead {
			continue
		}
		e.buf = e.buf[:0]
		for _, l := range c.lits {
			e.buf = append(e.buf, e.peek(l))
		}
		e.s.AddClause(e.buf...)
	}
	e.cls, e.nodes = e.cls[:0], e.nodes[:0]
	e.occ, e.keep = e.occ[:0], e.keep[:0]
}

func (e *encoder) done(n int) bool {
	return e.vars[n] != 0 || e.local[n] != 0
}

// cone collects the clauses of the nodes under n that have none.
func (e *encoder) cone(n int) {
	e.stack = append(e.stack[:0], n)
	for len(e.stack) > 0 {
		n := e.stack[len(e.stack)-1]
		if e.done(n) {
			e.stack = e.stack[:len(e.stack)-1]
			continue
		}
		if !e.g.IsAnd(n) {
			e.enter(n, true)
			if n == 0 {
				e.clause(0, aig.True)
			}
			continue
		}
		kind := e.collect(n)
		ready := true
		for _, f := range e.gate {
			if !e.done(f.Node()) {
				ready = false
				e.stack = append(e.stack, f.Node())
			}
		}
		if ready {
			e.enter(n, false)
			e.define(n, kind)
		}
	}
}

func (e *encoder) enter(n int, keep bool) {
	e.nodes = append(e.nodes, n)
	e.keep = append(e.keep, keep)
	e.occ = append(e.occ, nil)
	e.local[n] = int32(len(e.nodes))
}

// clause adds a clause to the request, unless it always holds.
func (e *encoder) clause(def int, lits ...aig.Lit) {
	c := slices.Clone(lits)
	slices.Sort(c)
	c = slices.Compact(c)
	for i := 1; i < len(c); i++ {
		if c[i] == c[i-1]^1 {
			return
		}
	}
	id := int32(len(e.cls))
	e.cls = append(e.cls, gateClause{lits: c, def: def})
	for _, l := range c {
		if i := e.local[l.Node()]; i != 0 {
			e.occ[i-1] = append(e.occ[i-1], id)
		}
	}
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
		if l.Neg() || !e.g.IsAnd(m) || e.refs[m] > 1 || e.done(m) {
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
	o := aig.MkLit(n, false)
	switch kind {
	case xorGate:
		a, b := e.gate[0], e.gate[1]
		e.clause(n, o^1, a, b)
		e.clause(n, o^1, a^1, b^1)
		e.clause(n, o, a^1, b)
		e.clause(n, o, a, b^1)
	case muxGate:
		c, t, f := e.gate[0], e.gate[1], e.gate[2]
		e.clause(n, c^1, t^1, o)
		e.clause(n, c^1, t, o^1)
		e.clause(n, c, f^1, o)
		e.clause(n, c, f, o^1)
		e.clause(n, t^1, f^1, o)
		e.clause(n, t, f, o^1)
	default:
		all := make([]aig.Lit, 0, len(e.gate)+1)
		for _, l := range e.gate {
			e.clause(n, o^1, l)
			all = append(all, l^1)
		}
		e.clause(n, append(all, o)...)
	}
}

// Limits of substitute: rounds over the nodes, clauses a node may be
// in, literals of a new clause, and how many more clauses than before
// may take a node's place.
const (
	substRounds = 3
	substOcc    = 16
	substSize   = 12
	substGrow   = 4
)

// substitute resolves away the nodes that need no variable, when the
// clauses that take their place are few enough (Eén and
// Biere, "Effective Preprocessing in SAT", SAT 2005): each use of the
// node meets only its definition.
func (e *encoder) substitute() {
	for range substRounds {
		changed := false
		for i := range e.nodes {
			if !e.keep[i] && e.occ[i] != nil && e.resolve(i) {
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for i := range e.nodes {
		if !e.keep[i] && e.occ[i] != nil {
			e.keep[i] = true
		}
	}
}

// resolve tries to substitute node i, and sets its occ to nil when it
// did.
func (e *encoder) resolve(i int) bool {
	n := e.nodes[i]
	occ := e.occ[i][:0]
	for _, c := range e.occ[i] {
		if !e.cls[c].dead {
			occ = append(occ, c)
		}
	}
	e.occ[i] = occ
	if len(occ) > substOcc {
		return false
	}
	type merged struct {
		lits []aig.Lit
		def  int
	}
	var out []merged
	for _, u := range occ {
		if e.cls[u].def == n {
			continue
		}
		for _, d := range occ {
			if e.cls[d].def != n {
				continue
			}
			ls, ok := resolvent(e.cls[u].lits, e.cls[d].lits, n)
			if !ok {
				continue
			}
			if len(out) >= len(occ)+substGrow || len(ls) > substSize {
				return false
			}
			out = append(out, merged{ls, e.cls[u].def})
		}
	}
	for _, c := range occ {
		e.cls[c].dead = true
	}
	e.occ[i] = nil
	for _, m := range out {
		e.clause(m.def, m.lits...)
	}
	return true
}

// resolvent joins two sorted clauses with opposite literals of node n.
// It reports false when they have the same one, or the result always
// holds.
func resolvent(a, b []aig.Lit, n int) ([]aig.Lit, bool) {
	out := make([]aig.Lit, 0, len(a)+len(b)-2)
	var x, y aig.Lit
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		var l aig.Lit
		if j == len(b) || i < len(a) && a[i] <= b[j] {
			l = a[i]
			i++
			if l.Node() == n {
				x = l
				continue
			}
		} else {
			l = b[j]
			j++
			if l.Node() == n {
				y = l
				continue
			}
		}
		if k := len(out); k > 0 && out[k-1] == l {
			continue
		} else if k > 0 && out[k-1] == l^1 {
			return nil, false
		}
		out = append(out, l)
	}
	return out, x == y^1
}
