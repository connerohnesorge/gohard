package proof

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// ErrBudget means that a check needed more steps than allowed, so the
// certificate is neither confirmed nor refuted.
var ErrBudget = errors.New("the proof check ran out of steps")

// DefaultBudget is the solver step budget of each query of Check.
const DefaultBudget = 2_000_000_000

// Check returns nil when c proves that its property of g is never
// reached. Each query may take budget solver steps; 0 is
// DefaultBudget.
func Check(g *aig.Graph, c *Certificate, budget int64) error {
	if c.Index < 0 || c.Index >= len(g.Props) || c.Depth < 0 {
		return fmt.Errorf("the certificate is not about this model")
	}
	for _, cl := range c.Clauses {
		for _, l := range cl {
			if l.Latch < 0 || l.Latch >= len(g.Latches) {
				return fmt.Errorf("the model has no latch %d", l.Latch)
			}
		}
	}
	if budget <= 0 {
		budget = DefaultBudget
	}
	bad := g.Props[c.Index].Lit
	q := newQuery(g, budget)
	q.reset()
	q.anyFails(0, c.Clauses)
	if err := q.refute(); err != nil {
		return fmt.Errorf("initiation: %w", err)
	}
	q = newQuery(g, budget)
	q.assume(0, c.Clauses)
	q.constrain(0)
	q.anyFails(1, c.Clauses)
	if err := q.refute(); err != nil {
		return fmt.Errorf("consecution: %w", err)
	}
	if c.Depth == 0 {
		q := newQuery(g, budget)
		q.assume(0, c.Clauses)
		q.constrain(0)
		q.add(q.at(0, bad))
		if err := q.refute(); err != nil {
			return fmt.Errorf("safety: %w", err)
		}
		return nil
	}
	q = newQuery(g, budget)
	q.reset()
	var some []sat.Lit
	var before sat.Lit
	for k := range c.Depth {
		// holds: the constraints hold up to step k. Later ones may still
		// fail and end the trace.
		holds, v := q.fresh(), q.fresh()
		for _, x := range g.Constraints {
			q.add(holds^1, q.at(k, x.Lit))
		}
		if k > 0 {
			q.add(holds^1, before)
		}
		before = holds
		q.add(v^1, holds)
		q.add(v^1, q.at(k, bad))
		some = append(some, v)
	}
	q.add(some...)
	if err := q.refute(); err != nil {
		return fmt.Errorf("base case: %w", err)
	}
	q = newQuery(g, budget)
	for k := range c.Depth + 1 {
		q.assume(k, c.Clauses)
		q.constrain(k)
		if k < c.Depth {
			q.add(q.at(k, bad) ^ 1)
		} else {
			q.add(q.at(k, bad))
		}
	}
	if c.Unique {
		q.distinct(c.Depth+1, support(g, c.Index))
	}
	if err := q.refute(); err != nil {
		return fmt.Errorf("induction step: %w", err)
	}
	return nil
}

// query is a formula over the steps of the model, every gate as three
// clauses.
type query struct {
	g    *aig.Graph
	s    *sat.Solver
	r    *RUP
	vars [][]sat.Lit // by step and node: literal + 1, or 0
}

func newQuery(g *aig.Graph, budget int64) *query {
	r := &RUP{}
	return &query{g: g, r: r, s: &sat.Solver{Trace: r,
		Budget: sat.Budget{Conflicts: -1, Steps: budget}}}
}

func (q *query) fresh() sat.Lit { return sat.MkLit(q.s.NewVar(), false) }

func (q *query) add(lits ...sat.Lit) { q.s.AddClause(lits...) }

// at returns the literal of l at step k. A latch at step k > 0 is its
// next state at k-1; at step 0 it is free.
func (q *query) at(k int, l aig.Lit) sat.Lit {
	return q.lit(k, l.Node(), !l.Neg())
}

func (q *query) lit(k, node int, value bool) sat.Lit {
	for len(q.vars) <= k {
		q.vars = append(q.vars, make([]sat.Lit, q.g.NumNodes()))
	}
	type ref struct{ k, n int }
	stack := []ref{{k, node}}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		vs := q.vars[x.k]
		if vs[x.n] != 0 {
			stack = stack[:len(stack)-1]
			continue
		}
		need := func(k int, l aig.Lit) (sat.Lit, bool) {
			v := q.vars[k][l.Node()]
			if v == 0 {
				stack = append(stack, ref{k, l.Node()})
				return 0, false
			}
			return (v - 1) ^ sat.Lit(l&1), true
		}
		switch kind := q.g.Kind(x.n); {
		case kind == aig.LatchNode && x.k > 0:
			l := q.g.Latches[q.g.Index(x.n)]
			if v, ok := need(x.k-1, l.Next); ok {
				vs[x.n] = v + 1
			}
		case kind == aig.AndNode:
			a, b := q.g.Fanins(x.n)
			p, ok1 := need(x.k, a)
			r, ok2 := need(x.k, b)
			if ok1 && ok2 {
				o := q.fresh()
				q.add(o^1, p)
				q.add(o^1, r)
				q.add(o, p^1, r^1)
				vs[x.n] = o + 1
			}
		default:
			v := q.fresh()
			if kind == aig.Const {
				q.add(v ^ 1)
			}
			vs[x.n] = v + 1
		}
	}
	v := q.vars[k][node] - 1
	if !value {
		v ^= 1
	}
	return v
}

// reset makes step 0 a reset state.
func (q *query) reset() {
	for _, l := range q.g.Latches {
		if l.Init != aig.InitFree {
			q.add(q.lit(0, l.Node, l.Init == aig.Init1))
		}
	}
}

func (q *query) constrain(k int) {
	for _, c := range q.g.Constraints {
		q.add(q.at(k, c.Lit))
	}
}

func (q *query) assume(k int, cls []Clause) {
	for _, cl := range cls {
		var ls []sat.Lit
		for _, l := range cl {
			ls = append(ls, q.lit(k, q.g.Latches[l.Latch].Node, l.Value))
		}
		q.add(ls...)
	}
}

// anyFails says that at step k one of the clauses is false.
func (q *query) anyFails(k int, cls []Clause) {
	var some []sat.Lit
	for _, cl := range cls {
		v := q.fresh()
		for _, l := range cl {
			q.add(v^1, q.lit(k, q.g.Latches[l.Latch].Node, l.Value)^1)
		}
		some = append(some, v)
	}
	q.add(some...)
}

// distinct makes the states of the first n steps differ pairwise in the
// given latches.
func (q *query) distinct(n int, latches []int) {
	for j := range n {
		for i := range j {
			var some []sat.Lit
			for _, l := range latches {
				node := q.g.Latches[l].Node
				a, b := q.lit(i, node, true), q.lit(j, node, true)
				d := q.fresh()
				q.add(d^1, a, b)
				q.add(d^1, a^1, b^1)
				some = append(some, d)
			}
			q.add(some...)
		}
	}
}

// refute returns nil when the formula has no model, by a proof that RUP
// has checked.
func (q *query) refute() error {
	switch q.s.Solve() {
	case sat.Sat:
		return errors.New("there is a counterexample")
	case sat.Unknown:
		return ErrBudget
	}
	if q.r.Err != nil {
		return q.r.Err
	}
	if !q.r.Implied(nil) {
		return errors.New("the solver gave no proof")
	}
	return nil
}

// support returns the latches that the property and the constraints
// depend on, through any number of steps.
func support(g *aig.Graph, prop int) []int {
	seen := make([]bool, g.NumNodes())
	stack := []int{g.Props[prop].Lit.Node()}
	for _, c := range g.Constraints {
		stack = append(stack, c.Lit.Node())
	}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[n] {
			continue
		}
		seen[n] = true
		switch g.Kind(n) {
		case aig.AndNode:
			a, b := g.Fanins(n)
			stack = append(stack, a.Node(), b.Node())
		case aig.LatchNode:
			stack = append(stack, g.Latches[g.Index(n)].Next.Node())
		}
	}
	var out []int
	for i, l := range g.Latches {
		if seen[l.Node] {
			out = append(out, i)
		}
	}
	return out
}
