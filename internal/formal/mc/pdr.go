package mc

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// pdr is IC3 (Bradley, "SAT-Based Model Checking without Unrolling",
// VMCAI 2011) in the property-directed form of Eén, Mishchenko and
// Brayton ("Efficient Implementation of Property Directed
// Reachability", FMCAD 2011), with counterexamples to generalization
// (Hassan, Bradley and Somenzi, FMCAD 2013). It decides property 0 of
// g.
//
// frames[k] holds the clauses known to hold in every state reachable in
// at most k steps and not known for k+1; the set F(k) is the clauses of
// frames k and up. Each k has a solver with F(k), the constraints and,
// as needed, the next-state functions.
type pdr struct {
	g      *aig.Graph
	bad    aig.Lit
	frames [][]clause
	solve  []*frameSolver
	lift   *lifter
	reset  []int8 // by latch: 1, -1, or 0 for a free reset
	act    []int64
	inc    int64

	queue   []*obligation // a binary heap
	seq     int
	pushing int      // the frame propagation goes on from, 0 when blocking
	todo    []clause // the clauses of it left to try
	ctg     bool     // use counterexamples to generalization

	left  int64 // steps of this slice
	steps int64 // steps ever

	trace     *aig.Trace
	invariant []cube
}

// obligation is a cube of states that reach the bad state: under in
// they step into next, or are bad themselves when next is nil.
type obligation struct {
	c     cube
	in    []bool
	next  *obligation
	level int
	depth int
	seq   int
}

type frameSolver struct {
	s     *sat.Solver
	e     *encoder
	temps int
	act   sat.Lit // guards the clause of the last query, 0 for none
	steps int64   // steps of the solver already counted
}

func newPDR(g *aig.Graph) *pdr {
	p := &pdr{g: g, bad: g.Props[0].Lit, lift: newLifter(g), inc: 1,
		act: make([]int64, 2*len(g.Latches)), ctg: true}
	for _, l := range g.Latches {
		r := int8(-1)
		switch l.Init {
		case aig.Init1:
			r = 1
		case aig.InitFree:
			r = 0
		}
		p.reset = append(p.reset, r)
	}
	p.addFrame()
	return p
}

func (p *pdr) addFrame() {
	p.frames = append(p.frames, nil)
	p.solve = append(p.solve, nil)
}

// solver returns the solver of F(k), made new when too many of its
// clauses are leftovers of old queries.
func (p *pdr) solver(k int) *frameSolver {
	if f := p.solve[k]; f != nil && f.temps < 1000 {
		return f
	}
	s := &sat.Solver{Budget: sat.NoLimit}
	f := &frameSolver{s: s, e: newEncoder(p.g, s)}
	p.charge(int64(p.g.NumNodes() / 8))
	p.solve[k] = f
	if k == 0 {
		for i, r := range p.reset {
			if r != 0 {
				s.AddClause(f.state(uint32(i)<<1) ^ sat.Lit((1-r)/2))
			}
		}
	}
	for _, c := range p.g.Constraints {
		s.AddClause(f.e.lit(c.Lit))
	}
	for _, cs := range p.frames[k:] {
		for _, c := range cs {
			f.block(c.c)
		}
	}
	return f
}

// state returns the solver literal of a cube literal now, and next the
// one after a step.
func (f *frameSolver) state(l uint32) sat.Lit {
	n := f.e.g.Latches[l>>1].Node
	return f.e.lit(aig.MkLit(n, l&1 != 0))
}

func (f *frameSolver) next(l uint32) sat.Lit {
	return f.e.lit(f.e.g.Latches[l>>1].Next.NotIf(l&1 != 0))
}

// block adds the negation of the cube.
func (f *frameSolver) block(c cube) {
	ls := make([]sat.Lit, len(c), len(c)+1)
	for i, l := range c {
		ls[i] = f.state(l) ^ 1
	}
	f.s.AddClause(ls...)
}

// query runs the solver within the slice.
func (p *pdr) query(f *frameSolver, as []sat.Lit) sat.Status {
	if p.left <= 0 {
		return sat.Unknown
	}
	f.s.Budget.Steps = f.s.Stats.Steps + p.left
	st := f.s.Solve(as...)
	d := f.s.Stats.Steps - f.steps + 16
	f.steps = f.s.Stats.Steps
	p.charge(d)
	return st
}

// charge counts work done outside the solvers.
func (p *pdr) charge(steps int64) {
	p.left -= steps
	p.steps += steps
}

func (p *pdr) work() int64 { return p.steps }

func (p *pdr) stuck() bool { return false }

// touchesReset reports whether a reset state is in the cube.
func (p *pdr) touchesReset(c cube) bool {
	for _, l := range c {
		want := int8(1 - 2*int8(l&1))
		if r := p.reset[l>>1]; r != 0 && r != want {
			return false
		}
	}
	return true
}

// blocked asks whether no state of F(k-1) outside c steps into c. When
// it is so it returns a part of c for which it is so too and that has
// no reset state. Otherwise the solver of k-1 holds a model.
func (p *pdr) blocked(c cube, k int) (cube, sat.Status) {
	f := p.solver(k - 1)
	f.release()
	act := sat.MkLit(f.s.NewVar(), false)
	f.act = act
	f.temps++
	as := make([]sat.Lit, 0, len(c)+1)
	ls := make([]sat.Lit, 0, len(c)+1)
	for _, l := range c {
		ls = append(ls, f.state(l)^1)
	}
	f.s.AddClause(append(ls, act^1)...)
	as = append(as, act)
	for _, l := range c {
		as = append(as, f.next(l))
	}
	st := p.query(f, as)
	if st != sat.Unsat {
		return nil, st
	}
	core := f.s.Core()
	var small cube
	for i, l := range c {
		if slices.Contains(core, as[i+1]) {
			small = append(small, l)
		}
	}
	if p.touchesReset(small) {
		small = p.avoidReset(small, c)
	}
	return small, sat.Unsat
}

// release drops the clause of the last query for good.
func (f *frameSolver) release() {
	if f.act != 0 {
		f.s.AddClause(f.act ^ 1)
		f.act = 0
	}
}

// avoidReset adds to part one literal of c that no reset state has.
func (p *pdr) avoidReset(part, c cube) cube {
	for _, l := range c {
		if !p.touchesReset(cube{l}) {
			out := append(slices.Clone(part), l)
			slices.Sort(out)
			return slices.Compact(out)
		}
	}
	return c
}

// predecessor lifts the model of the solver of frame k to a cube of
// states that step into c, or are bad when c is nil, and its inputs.
func (p *pdr) predecessor(k int, c cube) (cube, []bool) {
	e := p.solve[k].e
	leaf := func(n int) bool {
		l := aig.MkLit(n, false)
		return e.has(l) && e.s.Value(e.peek(l))
	}
	var want []aig.Lit
	if c == nil {
		want = append(want, p.bad)
	}
	for _, l := range c {
		want = append(want, p.g.Latches[l>>1].Next)
	}
	for _, x := range p.g.Constraints {
		want = append(want, x.Lit)
	}
	in := make([]bool, len(p.g.Inputs))
	for i, x := range p.g.Inputs {
		in[i] = leaf(x.Node)
	}
	c = p.lift.lift(want, leaf, nil)
	p.charge(int64(p.lift.seen / 4))
	return c, in
}

// run goes on for about steps more steps: Sat with p.trace, Unsat with
// p.invariant, or Unknown when the steps ran out.
func (p *pdr) run(steps int64) sat.Status {
	p.left = steps
	for {
		if p.pushing > 0 {
			switch p.propagate() {
			case sat.Unknown:
				return sat.Unknown
			case sat.Unsat:
				return sat.Unsat
			}
			p.pushing = 0
		}
		for len(p.queue) > 0 {
			switch p.handle() {
			case sat.Unknown:
				return sat.Unknown
			case sat.Sat:
				return sat.Sat
			}
		}
		top := len(p.frames) - 1
		f := p.solver(top)
		switch p.query(f, []sat.Lit{f.e.lit(p.bad)}) {
		case sat.Unknown:
			return sat.Unknown
		case sat.Sat:
			c, in := p.predecessor(top, nil)
			p.push(&obligation{c: c, in: in, level: top})
		default:
			p.addFrame()
			p.pushing = 1
		}
	}
}

// handle works on the first obligation. Sat means it is reachable.
func (p *pdr) handle() sat.Status {
	o := p.queue[0]
	if o.level == 0 || p.touchesReset(o.c) {
		p.trace = p.buildTrace(o)
		return sat.Sat
	}
	if p.known(o.c, o.level) {
		p.pop()
		p.later(o)
		return sat.Unsat
	}
	small, st := p.blocked(o.c, o.level)
	switch st {
	case sat.Unknown:
		return sat.Unknown
	case sat.Sat:
		c, in := p.predecessor(o.level-1, o.c)
		p.push(&obligation{c: c, in: in, next: o, level: o.level - 1,
			depth: o.depth + 1})
		return sat.Unsat
	}
	small = p.generalize(small, o.level, 0)
	k := o.level
	for k < len(p.frames)-1 {
		c, st := p.blocked(small, k+1)
		if st != sat.Unsat {
			break
		}
		small = c
		k++
	}
	p.add(small, k)
	p.pop()
	o.level = k
	p.later(o)
	return sat.Unsat
}

// later puts a blocked obligation back for the next frame.
func (p *pdr) later(o *obligation) {
	if o.level < len(p.frames)-1 {
		o.level++
		p.push(o)
	}
}

// known reports whether F(k) excludes the cube by a single clause.
func (p *pdr) known(c cube, k int) bool {
	x := clause{c, c.sign()}
	for _, cs := range p.frames[k:] {
		for _, d := range cs {
			if d.subsumes(x) {
				return true
			}
		}
	}
	return false
}

// add records that no state reachable in k steps is in c.
func (p *pdr) add(c cube, k int) {
	x := clause{c, c.sign()}
	for i := 1; i <= k; i++ {
		p.frames[i] = slices.DeleteFunc(p.frames[i],
			func(d clause) bool { return x.subsumes(d) })
	}
	p.frames[k] = append(p.frames[k], x)
	for i := 1; i <= k; i++ {
		if p.solve[i] != nil {
			p.solve[i].block(c)
		}
	}
	for _, l := range c {
		p.act[l] += p.inc
	}
	p.inc += p.inc>>5 + 1
	if p.inc > 1<<40 {
		for i := range p.act {
			p.act[i] >>= 30
		}
		p.inc = p.inc>>30 + 1
	}
}

// Limits of the counterexamples to generalization.
const (
	ctgDepth = 1
	ctgMax   = 3
)

// generalize drops literals of c while no state of F(k-1) outside the
// cube steps into it. When the steps run out it returns what it has.
func (p *pdr) generalize(c cube, k, depth int) cube {
	order := slices.Clone(c)
	slices.SortStableFunc(order, func(a, b uint32) int {
		switch x, y := p.act[a], p.act[b]; {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return int(a) - int(b)
	})
	fails := 0
	for _, l := range order {
		i, ok := slices.BinarySearch(c, l)
		if !ok || len(c) == 1 {
			continue
		}
		d := c.without(i)
		if p.touchesReset(d) {
			continue
		}
		if s, ok := p.down(d, k, depth); ok {
			c = s
			fails = 0
		} else if fails++; p.left <= 0 {
			break
		}
	}
	return c
}

// down reports whether c, or a part of it, can be blocked at k,
// blocking the counterexamples it meets on the way when it may.
func (p *pdr) down(c cube, k, depth int) (cube, bool) {
	ctgs := 0
	for {
		s, st := p.blocked(c, k)
		if st == sat.Unsat {
			return s, true
		}
		if st == sat.Unknown || !p.ctg || depth >= ctgDepth ||
			ctgs >= ctgMax || k < 2 {
			return nil, false
		}
		// Try to block the predecessor itself.
		g, _ := p.predecessor(k-1, c)
		if p.touchesReset(g) {
			return nil, false
		}
		s, st = p.blocked(g, k-1)
		if st != sat.Unsat {
			return nil, false
		}
		ctgs++
		j := k - 1
		for j < len(p.frames)-1 && j < k {
			t, st := p.blocked(s, j+1)
			if st != sat.Unsat {
				break
			}
			s = t
			j++
		}
		p.add(p.generalize(s, j, depth+1), j)
	}
}

// propagate moves clauses to the next frame where they still hold.
// Unsat means two frames became equal, so the property holds.
func (p *pdr) propagate() sat.Status {
	for ; p.pushing < len(p.frames)-1; p.pushing++ {
		k := p.pushing
		if p.todo == nil {
			p.todo = slices.Clone(p.frames[k])
		}
		for ; len(p.todo) > 0; p.todo = p.todo[1:] {
			x := p.todo[0]
			if !slices.ContainsFunc(p.frames[k], func(d clause) bool {
				return slices.Equal(d.c, x.c)
			}) {
				continue // subsumed by a clause moved before it
			}
			f := p.solver(k)
			as := make([]sat.Lit, len(x.c))
			for i, l := range x.c {
				as[i] = f.next(l)
			}
			switch p.query(f, as) {
			case sat.Unknown:
				return sat.Unknown
			case sat.Unsat:
				p.add(x.c, k+1)
			}
		}
		p.todo = nil
		if len(p.frames[k]) == 0 {
			for _, cs := range p.frames[k+1:] {
				for _, c := range cs {
					p.invariant = append(p.invariant, c.c)
				}
			}
			return sat.Unsat
		}
	}
	return sat.Sat
}

// buildTrace runs the model from a reset state in the obligation
// through the inputs of the chain.
func (p *pdr) buildTrace(o *obligation) *aig.Trace {
	t := &aig.Trace{Loop: -1}
	for _, r := range p.reset {
		t.Init = append(t.Init, r > 0)
	}
	for _, l := range o.c {
		t.Init[l>>1] = l&1 == 0
	}
	for ; o != nil; o = o.next {
		t.Inputs = append(t.Inputs, o.in)
	}
	return t
}

func before(a, b *obligation) bool {
	if a.level != b.level {
		return a.level < b.level
	}
	if a.depth != b.depth {
		return a.depth < b.depth
	}
	return a.seq > b.seq
}

func (p *pdr) push(o *obligation) {
	p.seq++
	o.seq = p.seq
	q := append(p.queue, o)
	for i := len(q) - 1; i > 0; {
		j := (i - 1) / 2
		if !before(q[i], q[j]) {
			break
		}
		q[i], q[j] = q[j], q[i]
		i = j
	}
	p.queue = q
}

func (p *pdr) pop() {
	q := p.queue
	n := len(q) - 1
	q[0] = q[n]
	q[n] = nil
	q = q[:n]
	for i := 0; ; {
		c := 2*i + 1
		if c >= n {
			break
		}
		if c+1 < n && before(q[c+1], q[c]) {
			c++
		}
		if !before(q[c], q[i]) {
			break
		}
		q[i], q[c] = q[c], q[i]
		i = c
	}
	p.queue = q
}
