package mc

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// kind is k-induction (Sheeran, Singh and Stålmarck, "Checking Safety
// Properties Using Induction and a SAT-Solver", FMCAD 2000) for
// property 0 of g: when k steps without the bad state are never
// followed by it, and no reset state reaches it in under k steps, it is
// out of reach. The path may be taken to have no repeated state; pairs
// that must differ are added when a model repeats one.
type kind struct {
	g *aig.Graph
	r *unroller
	s *sat.Solver
	e *encoder

	k      int // steps assumed to be good
	unique bool
	ready  bool
	holds  bool // the induction step holds at k
	bad    sat.Lit
	base   *bmc // the base case, checked once the step holds
	over   bool
	extra  int64
}

func newKind(g *aig.Graph) *kind {
	d := &kind{g: g, r: newUnroller(g, false), k: 1,
		s: &sat.Solver{Budget: sat.NoLimit}, base: newBMC(g, 1)}
	d.e = newEncoder(d.r.u, d.s)
	d.frame(0)
	return d
}

func (d *kind) work() int64 {
	return d.s.Stats.Steps + d.extra + d.base.work()
}

func (d *kind) stuck() bool { return d.over }

// frame adds step k of the path, and d.bad for it.
func (d *kind) frame(k int) {
	before := d.r.u.NumNodes()
	roots := []aig.Lit{d.r.at(k, d.g.Props[0].Lit)}
	for _, c := range d.g.Constraints {
		roots = append(roots, d.r.at(k, c.Lit))
	}
	d.e.add(roots, d.r.states())
	d.bad = d.e.lit(roots[0])
	for _, c := range roots[1:] {
		d.s.AddClause(d.e.lit(c))
	}
	d.extra += 100 + int64(d.g.NumNodes()/4) +
		8*int64(d.r.u.NumNodes()-before)
}

// run implements engine: Unsat is a proof of depth d.k, Sat a trace of
// d.base.
func (d *kind) run(steps int64) sat.Status {
	end := d.work() + steps
	for !d.holds {
		if d.work() >= end {
			return sat.Unknown
		}
		if !d.ready {
			if d.r.size() > maxUnrolled {
				d.over = true
				return sat.Unknown
			}
			d.s.AddClause(d.bad ^ 1)
			d.frame(d.k)
			d.ready = true
		}
		d.s.Budget.Steps = d.s.Stats.Steps + max(end-d.work(), 0)
		switch d.s.Solve(d.bad) {
		case sat.Unknown:
			return sat.Unknown
		case sat.Unsat:
			d.holds = true
		default:
			if !d.separate() {
				d.k++
				d.ready = false
			}
		}
	}
	d.base.limit(d.k)
	st := d.base.run(end - d.work())
	switch {
	case st == sat.Sat:
		return sat.Sat
	case d.base.k >= d.k || d.base.ended:
		return sat.Unsat
	}
	// The base case may be too large to finish: then there is no proof.
	d.over = d.base.over
	return sat.Unknown
}

// separate looks for a repeated state on the path of the last model and
// demands that the two differ. It reports whether there was one.
func (d *kind) separate() bool {
	t := d.r.trace(d.k+1, func(l aig.Lit) bool {
		return d.e.has(l) && d.s.Value(d.e.peek(l))
	})
	// The path starts anywhere, not in a reset state.
	for i := range t.Init {
		t.Init[i] = d.e.has(d.r.init[i]) &&
			d.s.Value(d.e.peek(d.r.init[i]))
	}
	d.extra += int64(d.k+1) * int64(d.g.NumNodes()/8+10)
	states := statesOf(d.g, t)
	seen := map[string]int{}
	for j, st := range states {
		i, ok := seen[st]
		if !ok {
			seen[st] = j
			continue
		}
		u := d.r.u
		diff := make([]aig.Lit, len(d.g.Latches))
		for x, l := range d.g.Latches {
			n := aig.MkLit(l.Node, false)
			a := d.r.at(i, n)
			diff[x] = u.Xor(a, d.r.at(j, n))
		}
		var clause []sat.Lit
		for _, x := range diff {
			if x != aig.False {
				clause = append(clause, d.e.lit(x))
			}
		}
		slices.Sort(clause)
		d.s.AddClause(clause...)
		d.unique = true
		return true
	}
	return false
}

// statesOf returns the state before each step of t, one byte a latch.
func statesOf(g *aig.Graph, t *aig.Trace) []string {
	s := aig.NewSim(g)
	for i, b := range t.Init {
		s.SetLatch(i, word(b))
	}
	var out []string
	row := make([]byte, len(g.Latches))
	for k, in := range t.Inputs {
		if k > 0 {
			s.Step()
		}
		for i, l := range g.Latches {
			row[i] = byte(s.Value(aig.MkLit(l.Node, false)) & 1)
		}
		out = append(out, string(row))
		for i, b := range in {
			s.SetInput(i, word(b))
		}
		s.Eval()
	}
	return out
}

func word(b bool) uint64 {
	if b {
		return ^uint64(0)
	}
	return 0
}
