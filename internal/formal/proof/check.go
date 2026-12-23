package proof

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v3/internal/formal/sat"
)

// ErrBudget means that a check needed more steps than allowed, so the
// certificate is neither confirmed nor refuted.
var ErrBudget = errors.New("the proof check ran out of steps")

// errSat means that a query has a model.
var errSat = errors.New("there is a counterexample")

// DefaultBudget is the step budget of each query of Check.
const DefaultBudget = 2_000_000_000

// stepsPerVar is what a variable of a query costs of its budget, which
// bounds the memory of a check, and maxEntries bounds its tables.
const (
	stepsPerVar = 500
	maxEntries  = 1 << 27
)

// Check returns nil when c proves that its property of g is never
// reached. Each query may take budget solver steps; 0 is
// DefaultBudget. A certificate too deep for that is an ErrBudget.
func Check(g *aig.Graph, c *Certificate, budget int64) error {
	if c.Index < 0 || c.Index >= len(g.Props) || c.Depth < 0 {
		return errors.New("the certificate is not about this model")
	}
	if name := g.Props[c.Index].Name; c.Property != name {
		return fmt.Errorf("the certificate is about %q, but property %d "+
			"of the model is %q", c.Property, c.Index, name)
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
		if q.full() {
			return fmt.Errorf("base case: %w", ErrBudget)
		}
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
	var states []int
	if c.Unique {
		states = support(g, c)
	}
	for k := range c.Depth + 1 {
		if q.full() {
			return fmt.Errorf("induction step: %w", ErrBudget)
		}
		q.assume(k, c.Clauses)
		q.constrain(k)
		if k < c.Depth {
			q.add(q.at(k, bad) ^ 1)
		} else {
			q.add(q.at(k, bad))
		}
		for _, l := range states {
			q.latch(k, l)
		}
	}
	err := q.refute()
	if c.Unique {
		err = q.refuteUnique(c.Depth+1, states, err)
	}
	if err != nil {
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

// full reports whether the formula is as large as the budget allows.
func (q *query) full() bool {
	return int64(q.s.NumVars()) > q.s.Budget.Steps/stepsPerVar ||
		len(q.vars)*q.g.NumNodes() > maxEntries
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

// latch returns the literal of the latch with index l at step k.
func (q *query) latch(k, l int) sat.Lit {
	return q.lit(k, q.g.Latches[l].Node, true)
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

// refuteUnique goes on from err, the answer of refute: while a model
// has two steps of the first n with the same values of the given
// latches, it adds that these two differ. Adding only the pairs that
// matter keeps the formula small, and a formula with fewer of them is
// harder to refute, not easier.
func (q *query) refuteUnique(n int, latches []int, err error) error {
	for errors.Is(err, errSat) {
		type pair struct{ i, j int }
		var same []pair
		first := map[string]int{}
		row := make([]byte, len(latches))
		for k := range n {
			for x, l := range latches {
				row[x] = 0
				if q.s.Value(q.latch(k, l)) {
					row[x] = 1
				}
			}
			if i, ok := first[string(row)]; ok {
				same = append(same, pair{i, k})
			} else {
				first[string(row)] = k
			}
		}
		if len(same) == 0 {
			return err
		}
		for _, p := range same {
			if q.full() {
				return ErrBudget
			}
			q.differ(p.i, p.j, latches)
		}
		err = q.refute()
	}
	return err
}

// differ says that steps i and j differ in one of the latches.
func (q *query) differ(i, j int, latches []int) {
	var some []sat.Lit
	for _, l := range latches {
		a, b := q.latch(i, l), q.latch(j, l)
		d := q.fresh()
		q.add(d^1, a, b)
		q.add(d^1, a^1, b^1)
		some = append(some, d)
	}
	q.add(some...)
}

// refute returns nil when the formula has no model, by a proof that RUP
// has checked.
func (q *query) refute() error {
	switch q.s.Solve() {
	case sat.Sat:
		return errSat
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

// support returns latches that decide, through any number of steps,
// whether the property and the constraints hold. A latch that the
// clauses make constant, or equal to an earlier one up to sign, is
// replaced by that: the clauses hold in every reachable state. So when
// two states of a trace agree in these latches, the steps between them
// can be cut out, and a shortest trace has no such pair.
func support(g *aig.Graph, c *Certificate) []int {
	same := agreements(g, c.Clauses)
	seen := make([]bool, g.NumNodes())
	stack := []int{g.Props[c.Index].Lit.Node()}
	for _, x := range g.Constraints {
		stack = append(stack, x.Lit.Node())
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
			i := g.Index(n)
			if r := same[i]; r != i {
				seen[n] = false
				if r >= 0 {
					stack = append(stack, g.Latches[r].Node)
				}
				continue
			}
			stack = append(stack, g.Latches[i].Next.Node())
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

// agreements returns for each latch the first one that the clauses say
// has always its value or always the other, itself when there is none,
// and -1 for a constant.
func agreements(g *aig.Graph, cls []Clause) []int {
	same := make([]int, len(g.Latches))
	for i := range same {
		same[i] = i
	}
	pairs := map[[2]LatchLit]bool{}
	for _, cl := range cls {
		if len(cl) != 2 || cl[0].Latch == cl[1].Latch {
			continue
		}
		a, b := cl[0], cl[1]
		if a.Latch > b.Latch {
			a, b = b, a
		}
		pairs[[2]LatchLit{a, b}] = true
		a.Value, b.Value = !a.Value, !b.Value
		if pairs[[2]LatchLit{a, b}] {
			same[b.Latch] = min(same[b.Latch], a.Latch)
		}
	}
	for _, cl := range cls {
		if len(cl) == 1 {
			same[cl[0].Latch] = -1
		}
	}
	return same
}
