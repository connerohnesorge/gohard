package mc

import (
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// bmc is bounded model checking of property 0 of g, frame by frame, so
// its counterexample is one of the shortest.
type bmc struct {
	g   *aig.Graph
	r   *unroller
	s   *sat.Solver
	e   *encoder
	k   int // the frame being checked; the ones below are safe
	max int // frames to check, 0 for no limit

	ready bool // frame k is in the solver
	bad   sat.Lit
	trace *aig.Trace
}

func newBMC(g *aig.Graph, max int) *bmc {
	b := &bmc{g: g, r: newUnroller(g, true), max: max,
		s: &sat.Solver{Budget: sat.NoLimit}}
	b.e = newEncoder(b.r.u, b.s)
	return b
}

// run goes on for at most steps more solver steps. It returns Sat with
// b.trace set, Unsat when frames 0 to max-1 are safe (or no trace is
// that long), and Unknown when the steps ran out.
func (b *bmc) run(steps int64) sat.Status {
	b.s.Budget.Steps = b.s.Stats.Steps + steps
	for b.max == 0 || b.k < b.max {
		if !b.ready {
			for _, c := range b.g.Constraints {
				b.s.AddClause(b.e.lit(b.r.at(b.k, c.Lit)))
			}
			b.bad = b.e.lit(b.r.at(b.k, b.g.Props[0].Lit))
			b.ready = true
		}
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
			return sat.Unsat // the constraints end every trace here
		}
		b.s.AddClause(b.bad ^ 1)
		b.ready = false
		b.k++
	}
	return sat.Unsat
}
