package model

import (
	"math"
	"math/bits"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// This file decides whether the design contradicts what looks like a
// reset: if some register or latch gets a constant at the other level
// only, that one may as well be the active one. And if it is one
// with a clock, a register has to get one at its level only. One that
// only enables gate has to reach a register at all, and no register may
// have such a one at the other level. A proof that starts
// with the wrong level leaves out real runs, so it is decided exactly and
// not from the shape of the logic, and in doubt the input is no reset.

const (
	// contradictRounds times 64 random states sort out nearly all.
	contradictRounds = 8
	// contradictSteps bounds the search for all resets of a model.
	contradictSteps = 1 << 26
	// legalRounds are the tries for a legal state.
	legalRounds = 16
)

// keeper is a register or latch, or a part of one.
type keeper struct {
	node ts.Node // its state
	// next is what a clock edge gives it, or what a latch gets.
	next []aig.Lit
	// rst is a reset without a clock, on the same in bits, and gate one
	// that an enable gates, or else False.
	rst, gate ts.Node
	on        aig.Lit
}

// source is an input bit, or a bit of a register that has its value or
// the inverse after each edge.
type source struct {
	node ts.Node // the input or state
	bit  int
	lit  aig.Lit
	neg  bool
}

// confirmed returns those of rs that the design does not contradict, as
// deep as something is reset through a chain.
func (b *builder) confirmed(f *frame, rs []reset) (out []reset) {
	if len(rs) == 0 {
		return nil
	}
	c, ks, at := b.keepers(f)
	if c == nil {
		return nil
	}
	for _, r := range rs {
		if depth, ok := b.agrees(c, ks, at, r); ok {
			r.depth = min(r.depth, depth)
			out = append(out, r)
		}
	}
	return out
}

// keepers returns the registers and latches in bits, and the literals of
// the inputs and states. The result is nil if they are too large.
func (b *builder) keepers(f *frame) (*constants, []keeper,
	map[ts.Node][]aig.Lit,
) {
	s := *b.s
	var ks []keeper
	var nexts []ts.Node
	add := func(node, next, rst, gate ts.Node) {
		ks = append(ks, keeper{node: node, rst: rst, gate: gate})
		nexts = append(nexts, next)
	}
	no := b.s.Bool(false)
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 || b.m.Watches(b.m.Cell(e.cell).Y) {
			continue
		}
		rst, gate := no, no
		switch r := b.m.Cell(e.cell).Reg; r.Reset {
		case rtl.ResetAsync, rtl.ResetLoad:
			rst = f.active(e.cell)
		case rtl.ResetSync:
			if r.EnGatesReset && len(r.En) > 0 {
				gate = f.active(e.cell)
			}
		}
		add(b.regs[i], f.next(i), rst, gate)
	}
	for i, id := range b.latches {
		rst := no
		if b.m.Cell(id).Reg.Reset == rtl.ResetAsync {
			rst = f.active(id)
		}
		add(b.hold[i], f.latch(i), rst, no)
	}
	// What has an illegal code is no state that a design is in.
	var types []ts.Named
	var typed []ts.Node
	legal := func(net rtl.NetID, v ts.Node) {
		if ok := b.inType(v, b.m.Net(net).Type); !b.s.True(ok) {
			types = append(types, ts.Named{Name: "type", Node: ok})
			typed = append(typed, v)
		}
	}
	for i, v := range b.in {
		if v != 0 {
			legal(rtl.NetID(i), v)
		}
	}
	for i := range b.elems {
		legal(b.elems[i].net, b.regs[i])
	}
	for i, id := range b.latches {
		legal(b.m.Cell(id).Y, b.hold[i])
	}
	// The logic alone, without what follows from it.
	s = *b.s
	s.Props, s.Outputs, s.Constraints = nil, nil, types
	s.Justice, s.Fairness = nil, nil
	for i := range ks {
		for _, n := range []ts.Node{ks[i].rst, nexts[i]} {
			s.Outputs = append(s.Outputs, ts.Named{Name: "$", Node: n})
		}
	}
	s.States = slices.Clone(s.States)
	for i := range s.States {
		s.States[i].Next = s.States[i].Node
	}
	m, err := s.Blast(aig.MaxNodes)
	if err != nil {
		return nil, nil, nil
	}
	outs := m.Graph.Outputs
	take := func(w int) (ls []aig.Lit) {
		for _, o := range outs[:w] {
			ls = append(ls, o.Lit)
		}
		outs = outs[w:]
		return ls
	}
	for i := range ks {
		ks[i].on = take(1)[0]
		ks[i].next = take(s.Width(nexts[i]))
	}
	at := map[ts.Node][]aig.Lit{}
	ins, regs := map[ts.Node][]int{}, map[ts.Node][]int{}
	for i, x := range m.InputBits {
		n := s.Inputs[x.Var].Node
		at[n] = append(at[n], aig.MkLit(m.Graph.Inputs[i].Node, false))
		ins[n] = append(ins[n], i)
	}
	for i, x := range m.LatchBits {
		n := s.States[x.Var].Node
		at[n] = append(at[n], aig.MkLit(m.Graph.Latches[i].Node, false))
		regs[n] = append(regs[n], i)
	}
	c := newConstants(m.Graph)
	for i, v := range typed {
		ok := m.Graph.Constraints[i].Lit
		c.legal = append(c.legal, codes{ok, ins[v], regs[v]})
		c.s.AddClause(c.lit(ok))
	}
	return c, ks, at
}

// agrees reports whether nothing contradicts r, and through how many
// registers it resets others.
func (b *builder) agrees(c *constants, ks []keeper,
	at map[ts.Node][]aig.Lit, r reset,
) (deep int, ok bool) {
	in := b.s.Inputs[r.input].Node
	from := []source{{in, r.bit.bit, at[in][r.bit.bit], false}}
	sure, gated, end := !r.weak, false, 1
	other := false // a gated one at the other level
	for k, depth := 0, 0; k < len(from); k++ {
		if k == end {
			depth, end = depth+1, len(from)
		}
		x := from[k]
		high := r.low == x.neg // the level of x that resets
		c.force(x.lit)
		for i := range ks {
			q := &ks[i]
			// Always active at the other level only?
			off := c.value(q.on, x.lit, !high)
			on := c.value(q.on, x.lit, high)
			if off != never && off != varies && on != always {
				return 0, false
			}
			if on == always && off != always {
				deep = max(deep, depth)
			}
			if b.dependsOn(q.rst, in, x.node) {
				continue // it is in the other branch of that reset
			}
			with := c.differs(q.next, x.lit, high)
			without := c.differs(q.next, x.lit, !high)
			if with != sat.Unsat && without != sat.Sat {
				return 0, false
			}
			if with == sat.Unsat && without == sat.Sat {
				sure, deep = true, max(deep, depth)
			}
			if gate := b.dependsOn(q.gate, in, x.node); gate || !sure {
				with = c.loads(q.next, at[q.node], x.lit, high)
				without = c.loads(q.next, at[q.node], x.lit, !high)
				if gate && with == sat.Unsat && without == sat.Sat {
					gated, deep = true, max(deep, depth)
				}
				other = other || without != sat.Sat && with != sat.Unsat
			}
			if depth == maxDepth {
				continue
			}
			for j, l := range q.next {
				lo := c.value(l, x.lit, false)
				hi := c.value(l, x.lit, true)
				if lo == unknown || hi == unknown {
					return 0, false
				}
				y := source{q.node, j, at[q.node][j], x.neg != (lo == always)}
				if (lo == never && hi == always ||
					lo == always && hi == never) &&
					!slices.ContainsFunc(from, func(z source) bool {
						return z.lit == y.lit
					}) {
					from = append(from, y)
				}
			}
		}
	}
	return deep, sure || gated && !other
}

// dependsOn reports whether n reads one of two inputs or states.
func (b *builder) dependsOn(n ts.Node, x, y ts.Node) bool {
	found := false
	b.s.Leaves(func(v *ts.Var, _ bool) {
		found = found || v.Node == x || v.Node == y
	}, n)
	return found
}

// constants asks which literals have one value whatever the inputs and
// states are, except for one literal that has a level.
type constants struct {
	g     *aig.Graph
	legal []codes
	sims  [2][]run // by the level
	s     sat.Solver
	vars  []sat.Lit // by node, 0 if it has none
}

// codes is an input or a state that has codes without a value. ok says
// that it has none of them and reads nothing else.
type codes struct {
	ok              aig.Lit
	inputs, latches []int
}

// run is 64 random states, of which those in ok are legal.
type run struct {
	*aig.Sim
	ok uint64
}

func newConstants(g *aig.Graph) *constants {
	c := &constants{g: g, vars: make([]sat.Lit, g.NumNodes())}
	c.s.Budget = sat.Budget{Conflicts: -1, Steps: contradictSteps}
	return c
}

// force simulates the graph with l, an input or a latch, at each level.
func (c *constants) force(l aig.Lit) {
	for level := range c.sims {
		rnd := env.SplitMix64{State: 1}
		c.sims[level] = nil
		for range contradictRounds {
			sim := run{aig.NewSim(c.g), 0}
			at := func(n int) uint64 {
				if n != l.Node() {
					return rnd.Uint64()
				}
				return -(uint64(level) ^ uint64(l&1))
			}
			for i, x := range c.g.Inputs {
				sim.SetInput(i, at(x.Node))
			}
			for i, x := range c.g.Latches {
				sim.SetLatch(i, at(x.Node))
			}
			for k := 0; k < legalRounds && !c.redraw(&sim, at); k++ {
			}
			sim.Eval()
			sim.ok = math.MaxUint64
			for _, x := range c.legal {
				sim.ok &= sim.Value(x.ok)
			}
			c.sims[level] = append(c.sims[level], sim)
		}
	}
}

// redraw simulates and draws again what is illegal. It returns whether
// nothing was.
func (c *constants) redraw(sim *run, at func(n int) uint64) bool {
	sim.Eval()
	sim.ok = math.MaxUint64
	for _, x := range c.legal {
		sim.ok &= sim.Value(x.ok)
	}
	if sim.ok == math.MaxUint64 {
		return true
	}
	for _, x := range c.legal {
		ok := sim.Value(x.ok)
		again := func(n int) uint64 {
			return sim.Value(aig.MkLit(n, false))&ok | at(n)&^ok
		}
		for _, i := range x.inputs {
			sim.SetInput(i, again(c.g.Inputs[i].Node))
		}
		for _, i := range x.latches {
			sim.SetLatch(i, again(c.g.Latches[i].Node))
		}
	}
	return false
}

// differs reports whether some of ls has both values while on, for which
// force was called, has the level: Unsat says that all are constant.
func (c *constants) differs(ls []aig.Lit, on aig.Lit, level bool) sat.Status {
	at := 0
	if level {
		at = 1
	}
	var differ []sat.Lit
	for _, l := range ls {
		var seen [2]bool
		for _, sim := range c.sims[at] {
			seen[0] = seen[0] || sim.ok&^sim.Value(l) != 0
			seen[1] = seen[1] || sim.ok&sim.Value(l) != 0
		}
		if seen[0] && seen[1] {
			return sat.Sat
		}
		if !seen[0] && !seen[1] {
			return sat.Unknown // no state was legal
		}
		v := 0
		if seen[1] {
			v = 1
		}
		if n := l.Node(); n != 0 {
			differ = append(differ, c.lit(l)^sat.Lit(v))
		}
	}
	any := sat.MkLit(c.s.NewVar(), false)
	c.s.AddClause(append(differ, any.Not())...)
	return c.s.Solve(any, c.lit(on)^sat.Lit(1-at))
}

// loads returns Unsat if next, which a register with the state was has
// after an edge, is was or one constant while on has the level, and not
// always was. An enable gates that constant.
func (c *constants) loads(next, was []aig.Lit, on aig.Lit, level bool,
) sat.Status {
	at := 0
	if level {
		at = 1
	}
	val := make([]byte, len(next))
	found := false
	for _, sim := range c.sims[at] {
		moves := uint64(0)
		for i := range next {
			moves |= sim.Value(next[i]) ^ sim.Value(was[i])
		}
		for lanes := moves & sim.ok; lanes != 0; lanes &= lanes - 1 {
			k := bits.TrailingZeros64(lanes)
			for i := range next {
				v := byte(sim.Value(next[i]) >> k & 1)
				if found && val[i] != v {
					return sat.Sat
				}
				val[i] = v
			}
			found = true
		}
	}
	if !found {
		// It keeps its value, as far as the simulation shows.
		return sat.Sat
	}
	// Some bit is not that of the constant, and some not the old one.
	other := []sat.Lit{sat.MkLit(c.s.NewVar(), true)}
	moved := []sat.Lit{sat.MkLit(c.s.NewVar(), true)}
	for i := range next {
		n, w := c.lit(next[i]), c.lit(was[i])
		other = append(other, n^sat.Lit(val[i]))
		d := sat.MkLit(c.s.NewVar(), false) // only if n and w differ
		c.s.AddClause(d.Not(), n, w)
		c.s.AddClause(d.Not(), n.Not(), w.Not())
		moved = append(moved, d)
	}
	c.s.AddClause(other...)
	c.s.AddClause(moved...)
	return c.s.Solve(other[0].Not(), moved[0].Not(),
		c.lit(on)^sat.Lit(1-at))
}

// What value returns.
const (
	varies = iota
	never  // 1
	always // 1
	unknown
)

// value says which values l has while on has the level.
func (c *constants) value(l, on aig.Lit, level bool) int {
	switch c.differs([]aig.Lit{l}, on, level) {
	case sat.Sat:
		return varies
	case sat.Unknown:
		return unknown
	}
	at := 0
	if level {
		at = 1
	}
	for _, sim := range c.sims[at] {
		if sim.ok&sim.Value(l) != 0 {
			return always
		}
	}
	return never
}

// lit returns the literal of the solver for l, with its cone.
func (c *constants) lit(l aig.Lit) sat.Lit {
	todo := []int{l.Node()}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		if c.vars[n] != 0 {
			todo = todo[:len(todo)-1]
			continue
		}
		if !c.g.IsAnd(n) {
			c.vars[n] = sat.MkLit(c.s.NewVar(), false) + 2
			if n == 0 {
				c.s.AddClause((c.vars[n] - 2).Not())
			}
			continue
		}
		x, y := c.g.Fanins(n)
		if c.vars[x.Node()] == 0 || c.vars[y.Node()] == 0 {
			todo = append(todo, x.Node(), y.Node())
			continue
		}
		v := sat.MkLit(c.s.NewVar(), false)
		c.vars[n] = v + 2
		p, q := c.peek(x), c.peek(y)
		c.s.AddClause(v.Not(), p)
		c.s.AddClause(v.Not(), q)
		c.s.AddClause(v, p.Not(), q.Not())
	}
	return c.peek(l)
}

func (c *constants) peek(l aig.Lit) sat.Lit {
	return (c.vars[l.Node()] - 2) ^ sat.Lit(l&1)
}
