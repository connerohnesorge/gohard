package mc

import "github.com/connerohnesorge/gohard/v2/internal/formal/aig"

// unroller builds the time frames of a model as one combinational
// graph, hashed and simplified across frames. Only the nodes a request
// needs are built.
type unroller struct {
	g    *aig.Graph
	u    *aig.Graph
	memo [][]aig.Lit // by frame and node: literal in u + 1, or 0
	init []aig.Lit   // by latch: its literal at frame 0

	fresh []aig.Lit // latches built since the last call of states
	stack []frameNode
}

type frameNode struct{ k, n int }

// newUnroller unrolls g. With reset, frame 0 is a reset state; without,
// any state.
func newUnroller(g *aig.Graph, reset bool) *unroller {
	r := &unroller{g: g, u: aig.New()}
	for _, l := range g.Latches {
		switch {
		case !reset || l.Init == aig.InitFree:
			r.init = append(r.init, r.u.AddInput(""))
		case l.Init == aig.Init1:
			r.init = append(r.init, aig.True)
		default:
			r.init = append(r.init, aig.False)
		}
	}
	return r
}

// has returns the literal of l at frame k if it has been built.
func (r *unroller) has(k int, l aig.Lit) (aig.Lit, bool) {
	if k >= len(r.memo) || r.memo[k][l.Node()] == 0 {
		return 0, false
	}
	return (r.memo[k][l.Node()] - 1).NotIf(l.Neg()), true
}

// at returns the literal in u of l at frame k.
func (r *unroller) at(k int, l aig.Lit) aig.Lit {
	for len(r.memo) <= k {
		m := make([]aig.Lit, r.g.NumNodes())
		m[0] = aig.False + 1
		r.memo = append(r.memo, m)
	}
	r.stack = append(r.stack[:0], frameNode{k, l.Node()})
	for len(r.stack) > 0 {
		x := r.stack[len(r.stack)-1]
		if r.memo[x.k][x.n] != 0 {
			r.stack = r.stack[:len(r.stack)-1]
			continue
		}
		var v aig.Lit
		switch r.g.Kind(x.n) {
		case aig.InputNode:
			v = r.u.AddInput("")
		case aig.LatchNode:
			i := r.g.Index(x.n)
			if x.k == 0 {
				v = r.init[i]
				break
			}
			d, ok := r.has(x.k-1, r.g.Latches[i].Next)
			if !ok {
				r.stack = append(r.stack, frameNode{x.k - 1,
					r.g.Latches[i].Next.Node()})
				continue
			}
			v = d
		default:
			a, b := r.g.Fanins(x.n)
			p, ok := r.has(x.k, a)
			if !ok {
				r.stack = append(r.stack, frameNode{x.k, a.Node()})
				continue
			}
			if p == aig.False {
				v = p
				break
			}
			q, ok := r.has(x.k, b)
			if !ok {
				r.stack = append(r.stack, frameNode{x.k, b.Node()})
				continue
			}
			v = r.u.And(p, q)
		}
		r.memo[x.k][x.n] = v + 1
		if r.g.Kind(x.n) == aig.LatchNode {
			r.fresh = append(r.fresh, v)
		}
	}
	v, _ := r.has(k, l)
	return v
}

// trace reads the trace of the first steps frames from the values of
// the literals of u. Inputs and latches that were never built are 0,
// or their reset value.
func (r *unroller) trace(steps int, value func(aig.Lit) bool) *aig.Trace {
	t := &aig.Trace{Loop: -1}
	for i, l := range r.g.Latches {
		b := l.Init == aig.Init1
		if l.Init == aig.InitFree {
			b = value(r.init[i])
		}
		t.Init = append(t.Init, b)
	}
	for k := range steps {
		row := make([]bool, len(r.g.Inputs))
		for i, in := range r.g.Inputs {
			if v, ok := r.has(k, aig.MkLit(in.Node, false)); ok {
				row[i] = value(v)
			}
		}
		t.Inputs = append(t.Inputs, row)
	}
	return t
}

// size returns the nodes and table entries built so far.
func (r *unroller) size() int {
	return r.u.NumNodes() + len(r.memo)*r.g.NumNodes()
}

// states returns the latches built since the last call, at any frame.
// They keep their variables in a solver, so what it learns about one
// frame serves the next ones.
func (r *unroller) states() []aig.Lit {
	s := r.fresh
	r.fresh = nil
	return s
}
