package mc

import (
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v3/internal/formal/sat"
)

// prepare returns the cone of influence of property p, with the latches
// that never change replaced by constants and those that always agree,
// or always differ, by one of them.
func prepare(g *aig.Graph, p int) (*aig.Graph, *prep) {
	small, m := g.Cone([]int{p}, nil, nil)
	q := &prep{m: m}
	left := int64(corrBudget)
	same := correspond(small, &left)
	q.work = int64(g.NumNodes()) + simSteps*int64(small.NumNodes()/8) +
		corrBudget - left
	if same == nil {
		return small, q
	}
	// Carry the replacements and the facts over to g.
	repl := make([]aig.Lit, len(g.Latches))
	for i, l := range g.Latches {
		repl[i] = aig.MkLit(l.Node, false)
	}
	for i, r := range same {
		old := m.Latches[i]
		self := aig.MkLit(small.Latches[i].Node, false)
		if r == self {
			continue
		}
		a := uint32(old) << 1
		if r.Node() == 0 {
			repl[old] = r
			// The latch never has the other value.
			q.facts = append(q.facts, cube{a | uint32(r)})
			continue
		}
		rep := m.Latches[small.Index(r.Node())]
		repl[old] = aig.MkLit(g.Latches[rep].Node, r.Neg())
		b := uint32(rep)<<1 | uint32(r&1)
		q.facts = append(q.facts, cube{b ^ 1, a}, cube{b, a ^ 1})
	}
	small, q.m = g.Cone([]int{p}, nil, repl)
	return small, q
}

// Limits of correspond.
const (
	simSteps    = 64
	corrRounds  = 200
	corrBudget  = 20_000_000
	corrPerCall = 200_000
	// corrRound is the work for each node of making the graph and the
	// solver of a round.
	corrRound = 8
)

// correspond finds latches that are equal, up to sign, to an earlier
// latch or a constant in every reachable state (van Eijk, "Sequential
// Equivalence Checking without State Space Traversal", DATE 1998). It
// guesses classes by random simulation and splits them until they are
// inductive as a whole. The result gives each latch its replacement, or
// is nil when there is none or the budget left ran out.
func correspond(g *aig.Graph, left *int64) []aig.Lit {
	c := newClasses(g)
	for range corrRounds {
		repl := c.replacements()
		if repl == nil {
			return nil
		}
		if *left -= corrRound * int64(g.NumNodes()); *left <= 0 {
			return nil
		}
		in, ok := c.refuteStep(repl, left)
		if !ok {
			return nil
		}
		if in == nil {
			return repl
		}
		c.split(repl, in)
	}
	return nil
}

// classes partitions the latches. Latches of a class have the same
// value in every state seen, after negating those whose reset value
// is 1. Class 0 is the constants; free latches are alone.
type classes struct {
	g     *aig.Graph
	class []int // by latch
	n     int
	s     *aig.Sim
	rnd   *env.SplitMix64
}

func newClasses(g *aig.Graph) *classes {
	c := &classes{g: g, class: make([]int, len(g.Latches)), n: 1,
		s: aig.NewSim(g), rnd: &env.SplitMix64{State: 85}}
	for i, l := range g.Latches {
		w := word(l.Init == aig.Init1)
		if l.Init == aig.InitFree {
			w = c.rnd.Uint64()
			c.class[i] = c.n
			c.n++
		}
		c.s.SetLatch(i, w)
	}
	for range simSteps {
		for i := range g.Inputs {
			c.s.SetInput(i, c.rnd.Uint64())
		}
		c.s.Eval()
		c.refine(^uint64(0))
		c.s.Step()
	}
	return c
}

// refine splits the classes by the next states of the simulator, in the
// runs of mask.
func (c *classes) refine(mask uint64) {
	type key struct {
		class int
		word  uint64
	}
	ids := map[key]int{}
	// The constants stay class 0, and a class with a part that agrees
	// with its first latch keeps its number.
	ids[key{0, 0}] = 0
	kept := make([]bool, c.n)
	kept[0] = true
	for i, l := range c.g.Latches {
		if l.Init == aig.InitFree {
			continue // alone for good
		}
		w := (c.s.Value(l.Next) ^ word(l.Init == aig.Init1)) & mask
		k := key{c.class[i], w}
		id, ok := ids[k]
		if !ok {
			if id = k.class; kept[id] {
				id = c.n
				c.n++
			} else {
				kept[id] = true
			}
			ids[k] = id
		}
		c.class[i] = id
	}
}

// replacements gives every latch the first latch of its class, or the
// constant, with the sign that relates them. It is nil when no latch
// has a replacement.
func (c *classes) replacements() []aig.Lit {
	first := make([]int, c.n)
	out := make([]aig.Lit, len(c.class))
	changed := false
	for i, l := range c.g.Latches {
		one := l.Init == aig.Init1
		out[i] = aig.MkLit(l.Node, false)
		switch id := c.class[i]; {
		case id == 0:
			out[i] = aig.False.NotIf(one)
			changed = true
		case first[id] == 0:
			first[id] = i + 1
		default:
			r := c.g.Latches[first[id]-1]
			out[i] = aig.MkLit(r.Node, one != (r.Init == aig.Init1))
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return out
}

// refuteStep looks for a state where every replacement is right and
// inputs under which one is wrong a step later. It returns the values
// of the latches and then the inputs, nil when there are none, and
// false when the budget ran out.
func (c *classes) refuteStep(repl []aig.Lit, left *int64) ([]bool,
	bool) {
	// Each property of h says that a latch leaves its class.
	h := c.g.Clone()
	h.Props = nil
	var props []int
	for i, r := range repl {
		l := h.Latches[i]
		if r == aig.MkLit(l.Node, false) {
			continue
		}
		want := r
		if r.Node() != 0 {
			want = h.Latches[h.Index(r.Node())].Next.NotIf(r.Neg())
		}
		props = append(props, h.AddBad("", h.Xor(l.Next, want)))
	}
	small, sm := h.Cone(props, nil, repl)
	s := &sat.Solver{Budget: sat.NoLimit}
	e := newEncoder(small, s)
	for _, x := range small.Constraints {
		s.AddClause(e.lit(x.Lit))
	}
	for _, p := range small.Props {
		if p.Lit == aig.False {
			continue
		}
		l := e.lit(p.Lit)
		*left -= int64(small.NumNodes()/64) + 16
		if *left <= 0 {
			return nil, false
		}
		before := s.Stats.Steps
		s.Budget.Steps = before + min(*left, corrPerCall)
		st := s.Solve(l)
		*left -= s.Stats.Steps - before
		switch st {
		case sat.Unsat:
			s.AddClause(l ^ 1)
			continue
		case sat.Unknown:
			return nil, false
		}
		out := make([]bool, len(c.g.Latches)+len(c.g.Inputs))
		val := func(n int) bool {
			x := aig.MkLit(n, false)
			return e.has(x) && s.Value(e.peek(x))
		}
		for i, old := range sm.Latches {
			out[old] = val(small.Latches[i].Node)
		}
		for i, old := range sm.Inputs {
			out[len(c.g.Latches)+old] = val(small.Inputs[i].Node)
		}
		return out, true
	}
	return nil, true
}

// split refines the classes with a counterexample of refuteStep, and
// with 63 variations of it that satisfy the constraints.
func (c *classes) split(repl []aig.Lit, in []bool) {
	vary := func(b bool) uint64 {
		w := c.rnd.Uint64()
		w &= c.rnd.Uint64()
		w &= c.rnd.Uint64() &^ 1
		return word(b) ^ w
	}
	n := len(c.g.Latches)
	for i, l := range c.g.Latches {
		if r := repl[i]; r.Node() == 0 {
			c.s.SetLatch(i, word(r == aig.True))
		} else if r.Node() == l.Node {
			c.s.SetLatch(i, vary(in[i]))
		}
	}
	for i, r := range repl {
		if r.Node() != 0 && r.Node() != c.g.Latches[i].Node {
			c.s.SetLatch(i, c.s.Value(r))
		}
	}
	for i := range c.g.Inputs {
		c.s.SetInput(i, vary(in[n+i]))
	}
	c.s.Eval()
	mask := ^uint64(0)
	for _, x := range c.g.Constraints {
		mask &= c.s.Value(x.Lit)
	}
	c.refine(mask)
}
