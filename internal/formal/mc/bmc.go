package mc

import (
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// bmc is bounded model checking of property 0 of g, frame by frame, so
// its counterexample is one of the shortest.
type bmc struct {
	g    *aig.Graph
	r    *unroller
	s    *sat.Solver
	e    *encoder
	k    int  // the frame being checked; the ones below are safe
	max  int  // frames to check, 0 for no limit
	over bool // there is nothing left to check

	ready bool // frame k is in the solver
	bad   sat.Lit
	extra int64 // steps spent outside the solver
	trace *aig.Trace
}

func newBMC(g *aig.Graph, max int) *bmc {
	b := &bmc{g: g, r: newUnroller(g, true), max: max,
		s: &sat.Solver{Budget: sat.NoLimit}}
	b.e = newEncoder(b.r.u, b.s)
	return b
}

func (b *bmc) work() int64 { return b.s.Stats.Steps + b.extra }

func (b *bmc) stuck() bool { return b.over }

// maxUnrolled bounds the nodes of an unrolling, table entries included,
// and so its memory.
const maxUnrolled = 1 << 27

// run implements engine. It returns Sat with b.trace set, and never
// Unsat: when every frame below max is safe, no trace is longer than k,
// or the unrolling is too large, it is stuck.
func (b *bmc) run(steps int64) sat.Status {
	end := b.work() + steps
	for b.max == 0 || b.k < b.max {
		if !b.ready {
			if b.r.size() > maxUnrolled {
				break
			}
			b.frame()
		}
		b.s.Budget.Steps = b.s.Stats.Steps + max(end-b.work(), 0)
		switch b.s.Solve(b.bad) {
		case sat.Unknown:
			return sat.Unknown
		case sat.Sat:
			b.trace = b.r.trace(b.k+1, func(l aig.Lit) bool {
				return b.e.has(l) && b.s.Value(b.e.peek(l))
			})
			return sat.Sat
		}
		if len(b.s.Core()) == 0 {
			b.max = b.k // the constraints end every trace here
			break
		}
		b.s.AddClause(b.bad ^ 1)
		b.ready = false
		b.k++
	}
	b.over = true
	return sat.Unknown
}

// frame adds frame k to the solver.
func (b *bmc) frame() {
	before := b.r.u.NumNodes()
	roots := []aig.Lit{b.r.at(b.k, b.g.Props[0].Lit)}
	for _, c := range b.g.Constraints {
		roots = append(roots, b.r.at(b.k, c.Lit))
	}
	b.e.add(roots, b.r.states())
	b.bad = b.e.lit(roots[0])
	for _, c := range roots[1:] {
		b.s.AddClause(b.e.lit(c))
	}
	b.ready = true
	b.extra += 100 + int64(b.g.NumNodes()/4) +
		8*int64(b.r.u.NumNodes()-before)
}
