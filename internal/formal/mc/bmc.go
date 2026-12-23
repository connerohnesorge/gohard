package mc

import (
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// bmc is bounded model checking of property 0 of g. It asks for the bad
// state at the next frame, or, once frames get expensive, at any of the
// next few, which costs little more than the last of them alone. When
// there is one it looks for an earlier one among them, so its
// counterexample is a shortest one.
type bmc struct {
	g    *aig.Graph
	r    *unroller
	s    *sat.Solver
	e    *encoder
	k    int  // frames 0 to k-1 are safe
	max  int  // frames to check, 0 for no limit
	over bool // there is nothing left to check
	// ended says that the constraints end every trace before frame k.
	ended bool

	// The group of frames being checked: bads[i] says that frame k+i is
	// bad and that every constraint holds up to it.
	n     int   // the size of the next group
	grow  int64 // the steps of a group that make the next one larger
	bads  []aig.Lit
	goal  sat.Lit // one of bads
	began int64   // solver steps when the group was made
	trace *aig.Trace

	extra int64 // steps spent outside the solver
	room  int   // maxUnrolled, less in tests
}

// Groups grow by a frame, up to maxGroup, after each group that took
// growGroup steps.
const (
	maxGroup  = 4
	growGroup = 2_000_000
)

func newBMC(g *aig.Graph, depth int) *bmc {
	b := &bmc{g: g, r: newUnroller(g, true), max: depth, n: 1,
		grow: growGroup, room: maxUnrolled,
		s: &sat.Solver{Budget: sat.NoLimit}}
	b.e = newEncoder(b.r.u, b.s)
	return b
}

func (b *bmc) work() int64 { return b.s.Stats.Steps + b.extra }

func (b *bmc) stuck() bool { return b.over }

// limit changes the number of frames to check, and drops the group in
// hand, which may reach beyond it.
func (b *bmc) limit(depth int) {
	if b.max != depth {
		b.max, b.over = depth, false
		b.bads, b.trace = nil, nil
	}
}

// maxUnrolled bounds the nodes of an unrolling, table entries included,
// and so its memory.
const maxUnrolled = 1 << 27

// run implements engine. It returns Sat with b.trace set, and never
// Unsat: when every frame below max is safe, no trace is longer than k,
// or the unrolling is too large, it is stuck.
func (b *bmc) run(steps int64) sat.Status {
	end := b.work() + steps
	for b.max == 0 || b.k < b.max {
		if b.bads == nil {
			if b.r.size() > b.room {
				break
			}
			b.group()
		}
		b.s.Budget.Steps = b.s.Stats.Steps + max(end-b.work(), 0)
		switch b.s.Solve(b.goal) {
		case sat.Unknown:
			return sat.Unknown
		case sat.Sat:
			if b.earlier() {
				continue
			}
			return sat.Sat
		}
		if b.trace != nil {
			return sat.Sat // nothing before it is bad
		}
		if len(b.s.Core()) == 0 {
			b.max, b.ended = b.k, true
			break
		}
		b.s.AddClause(b.goal ^ 1)
		if b.s.Stats.Steps-b.began >= b.grow && b.n < maxGroup {
			b.n++
		}
		b.k += len(b.bads)
		b.bads = nil
	}
	b.over = true
	return sat.Unknown
}

// group adds the next frames to the solver.
func (b *bmc) group() {
	b.began = b.s.Stats.Steps
	n := b.n
	if b.max > 0 {
		n = min(n, b.max-b.k)
	}
	before := b.r.u.NumNodes()
	// Every trace of interest goes through frame k, and the ones before
	// it, so their constraints hold for good.
	var hold []aig.Lit
	for k := max(b.k-maxGroup, 0); k <= b.k; k++ {
		for _, c := range b.g.Constraints {
			hold = append(hold, b.r.at(k, c.Lit))
		}
	}
	ok := aig.True
	for i := range n {
		for _, c := range b.g.Constraints {
			if i > 0 {
				ok = b.r.u.And(ok, b.r.at(b.k+i, c.Lit))
			}
		}
		b.bads = append(b.bads,
			b.r.u.And(ok, b.r.at(b.k+i, b.g.Props[0].Lit)))
	}
	b.aim(append(hold, b.bads...))
	for _, c := range hold {
		b.s.AddClause(b.e.lit(c))
	}
	b.extra += int64(n)*(100+int64(b.g.NumNodes()/4)) +
		8*int64(b.r.u.NumNodes()-before)
}

// aim makes b.goal say that one of b.bads holds, and gives the literals
// of with a variable.
func (b *bmc) aim(with []aig.Lit) {
	one := b.r.u.OrN(b.bads...)
	b.e.add(append(with, one), b.r.states())
	b.goal = b.e.lit(one)
}

// earlier reads the trace of a model, to its first bad frame. It
// reports whether the group has frames before that one, and then aims
// at those.
func (b *bmc) earlier() bool {
	i := 0
	for !b.s.Value(b.e.peek(b.bads[i])) {
		i++
	}
	b.trace = b.r.trace(b.k+i+1, func(l aig.Lit) bool {
		return b.e.has(l) && b.s.Value(b.e.peek(l))
	})
	b.bads = b.bads[:i]
	if i > 0 {
		b.aim(nil)
	}
	return i > 0
}
