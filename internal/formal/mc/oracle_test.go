package mc

import (
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
)

// explicit is the reference model of the engines (P4): the whole
// transition table of a small graph, by evaluating every state under
// every input.
type explicit struct {
	g     *aig.Graph
	reset []int // the reset states
	// By state, then input vector: the next state, or -1 when a
	// constraint fails, and whether the property holds.
	next [][]int
	bad  [][]bool
	// live has a bit per justice literal of property 0 and fairness
	// constraint.
	live [][]uint
}

func enumerate(g *aig.Graph, prop int) *explicit {
	x := &explicit{g: g}
	s := aig.NewSim(g)
	var lits []aig.Lit
	if len(g.Justice) > 0 {
		lits = append(lits, g.Justice[0].Lits...)
	}
	for _, f := range g.Fairness {
		lits = append(lits, f.Lit)
	}
	for st := range 1 << len(g.Latches) {
		isReset := true
		for i, l := range g.Latches {
			v := st>>i&1 == 1
			if l.Init != aig.InitFree && v != (l.Init == aig.Init1) {
				isReset = false
			}
		}
		if isReset {
			x.reset = append(x.reset, st)
		}
		var next []int
		var bad []bool
		var live []uint
		for in := range 1 << len(g.Inputs) {
			for i := range g.Latches {
				s.SetLatch(i, word(st>>i&1 == 1))
			}
			for i := range g.Inputs {
				s.SetInput(i, word(in>>i&1 == 1))
			}
			s.Eval()
			n := 0
			for i, l := range g.Latches {
				n |= int(s.Value(l.Next)&1) << i
			}
			for _, c := range g.Constraints {
				if s.Value(c.Lit)&1 == 0 {
					n = -1
				}
			}
			w := uint(0)
			for i, l := range lits {
				w |= uint(s.Value(l)&1) << i
			}
			next = append(next, n)
			live = append(live, w)
			bad = append(bad,
				n >= 0 && s.Value(g.Props[prop].Lit)&1 == 1)
		}
		x.next = append(x.next, next)
		x.bad = append(x.bad, bad)
		x.live = append(x.live, live)
	}
	return x
}

// steps returns the length of the shortest trace to the property, or 0.
func (x *explicit) steps() int {
	seen := make([]bool, len(x.next))
	level := x.reset
	for _, s := range level {
		seen[s] = true
	}
	for n := 1; len(level) > 0; n++ {
		var next []int
		for _, s := range level {
			for in, t := range x.next[s] {
				if x.bad[s][in] {
					return n
				}
				if t >= 0 && !seen[t] {
					seen[t] = true
					next = append(next, t)
				}
			}
		}
		level = next
	}
	return 0
}

// lasso reports whether justice property 0 has a counterexample: a
// reachable state that returns to itself having seen every literal.
func (x *explicit) lasso() bool {
	reach := make([]bool, len(x.next))
	todo := append([]int(nil), x.reset...)
	for _, s := range todo {
		reach[s] = true
	}
	for len(todo) > 0 {
		s := todo[0]
		todo = todo[1:]
		for _, t := range x.next[s] {
			if t >= 0 && !reach[t] {
				reach[t] = true
				todo = append(todo, t)
			}
		}
	}
	all := uint(1)<<(len(x.g.Justice[0].Lits)+len(x.g.Fairness)) - 1
	type node struct {
		s int
		w uint
	}
	for s, ok := range reach {
		if !ok {
			continue
		}
		seen := map[node]bool{}
		todo := []node{{s, 0}}
		for len(todo) > 0 {
			n := todo[0]
			todo = todo[1:]
			for in, t := range x.next[n.s] {
				if t < 0 {
					continue
				}
				m := node{t, n.w | x.live[n.s][in]}
				if m.s == s && m.w == all {
					return true
				}
				if !seen[m] {
					seen[m] = true
					todo = append(todo, m)
				}
			}
		}
	}
	return false
}

// proves reports whether a certificate of depth 0 is one, by its
// definition.
func (x *explicit) proves(c *proof.Certificate) bool {
	holds := func(s int) bool {
		for _, cl := range c.Clauses {
			ok := false
			for _, l := range cl {
				ok = ok || s>>l.Latch&1 == 1 == l.Value
			}
			if !ok {
				return false
			}
		}
		return true
	}
	for _, s := range x.reset {
		if !holds(s) {
			return false
		}
	}
	for s := range x.next {
		if !holds(s) {
			continue
		}
		for in, t := range x.next[s] {
			if x.bad[s][in] || t >= 0 && !holds(t) {
				return false
			}
		}
	}
	return true
}

// randomModel returns a small sequential graph. Its property and
// constraint are conjunctions and disjunctions of several literals, so
// both verdicts and long traces are common.
func randomModel(seed uint64, latches int) *aig.Graph {
	r := &env.SplitMix64{State: seed}
	g := aig.New()
	lits := []aig.Lit{}
	for range 1 + env.Intn(r, 3) {
		lits = append(lits, g.AddInput(""))
	}
	for range latches {
		init := aig.Init(env.Intn(r, 7))
		if init > aig.InitFree {
			init = aig.Init0
		}
		lits = append(lits, g.AddLatch("", init))
	}
	pick := func() aig.Lit {
		return lits[env.Intn(r, len(lits))].NotIf(env.Intn(r, 2) == 1)
	}
	for range env.Intn(r, 6*latches) {
		if env.Intn(r, 4) == 0 {
			lits = append(lits, g.Xor(pick(), pick()))
		} else {
			lits = append(lits, g.And(pick(), pick()))
		}
	}
	for _, l := range g.Latches {
		n := aig.MkLit(l.Node, false)
		switch env.Intn(r, 3) {
		case 0:
			g.SetNext(n, pick())
		case 1:
			g.SetNext(n, g.Xor(n, pick()))
		default:
			g.SetNext(n, g.Mux(pick(), pick(), n))
		}
	}
	bad := []aig.Lit{}
	for range 1 + env.Intn(r, 6) {
		bad = append(bad, pick())
	}
	g.AddBad("p", g.AndN(bad...))
	for range env.Intn(r, 3) {
		g.AddConstraint("", g.OrN(pick(), pick(), pick()))
	}
	g.AddJustice("live", pick(), g.And(pick(), pick()))
	if env.Intn(r, 2) == 0 {
		g.AddFairness("", pick())
	}
	return g
}
