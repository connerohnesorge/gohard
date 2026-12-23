package mc

import (
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

// Verdict is the outcome of a check.
type Verdict uint8

// The verdicts.
const (
	// Unknown: the budget or the depth ran out. Result.Safe says how
	// far the property is known to be out of reach.
	Unknown Verdict = iota
	// Holds: no trace reaches the property. The assertion is proved, or
	// the cover target is unreachable. proof.Check has accepted
	// Result.Proof.
	Holds
	// Reached: Result.Trace reaches the property. The assertion is
	// refuted, or the cover target is covered.
	Reached
)

func (v Verdict) String() string {
	switch v {
	case Holds:
		return "holds"
	case Reached:
		return "reached"
	}
	return "unknown"
}

// Engine is one of the algorithms.
type Engine uint8

// The engines.
const (
	BMC Engine = iota
	KInduction
	PDR
)

func (e Engine) String() string {
	switch e {
	case BMC:
		return "bmc"
	case KInduction:
		return "k-induction"
	case PDR:
		return "pdr"
	}
	return "none"
}

// DefaultBudget is the step budget per engine when Options has none:
// about a minute of one core on a 2020s machine.
const DefaultBudget = 2_000_000_000

// Options configures a check. The zero value runs every engine within
// DefaultBudget, one after the other.
type Options struct {
	// Engines are the engines to run, the preferred ones first; none
	// means BMC, KInduction and PDR.
	Engines []Engine
	// Depth is the number of steps BMC looks at; 0 is no limit.
	Depth int
	// Budget is the number of steps each engine may take.
	Budget int64
	// Jobs runs the engines, at most Limit at once; nil is
	// env.Sequential.
	Jobs  env.Jobs
	Limit int
	// Stop, when set, is polled every few million steps; the check ends
	// with Unknown once it returns true. With Jobs it may be called by
	// several at once.
	Stop func() bool
}

// Result is the outcome of a check.
type Result struct {
	Verdict Verdict
	// Engine is the engine the verdict is from.
	Engine Engine
	// Trace reaches the property at its last step, or is a lasso for a
	// justice property.
	Trace *aig.Trace
	// Shortest reports that no shorter trace reaches the property.
	Shortest bool
	// Proof is the certificate of a Holds verdict.
	Proof *proof.Certificate
	// Safe is the number of first steps at which the property is known
	// to be false on every trace.
	Safe int
	// Steps is the work of all engines, and that before they start.
	Steps int64
}

// engine is a check that runs in slices. run goes on for about steps
// more steps and returns Unknown when they did not suffice. A stuck
// engine has no more to do and no verdict.
type engine interface {
	run(steps int64) sat.Status
	work() int64
	stuck() bool
}

// Check decides whether property p of g can be reached. The error is an
// internal one: a trace or certificate that does not pass its check.
func Check(g *aig.Graph, p int, o Options) (*Result, error) {
	small, m := prepare(g, p)
	r := &Result{Steps: m.work}
	if small.Props[0].Lit == aig.False {
		r.Verdict, r.Engine = Holds, KInduction
		r.Proof = m.certificate(g, p, nil, 0, false)
		return r.confirm(g)
	}
	o = o.defaults()
	engines := make([]engine, len(o.Engines))
	base := -1
	for i, e := range o.Engines {
		switch e {
		case BMC:
			engines[i] = newBMC(small, o.Depth)
			base = i
		case KInduction:
			engines[i] = newKind(small)
		default:
			engines[i] = newPDR(small)
		}
	}
	win, st := portfolio(engines, o)
	if win >= 0 {
		r.Engine = o.Engines[win]
	}
	var t *aig.Trace
	switch st {
	case sat.Sat:
		r.Verdict = Reached
		switch e := engines[win].(type) {
		case *bmc:
			t, r.Shortest = e.trace, true
		case *kind:
			t, r.Shortest = e.base.trace, true
		case *pdr:
			t = e.trace
			if base >= 0 {
				if b, ok := engines[base].(*bmc); ok {
					t, r.Shortest = shorten(b, t, e.work(), o)
				}
			}
		}
	case sat.Unsat:
		r.Verdict = Holds
		switch e := engines[win].(type) {
		case *kind:
			r.Proof = m.certificate(g, p, nil, e.k, e.unique)
		case *pdr:
			r.Proof = m.certificate(g, p, e.invariant, 0, false)
		}
	}
	for _, e := range engines {
		r.Steps += e.work()
		if b, ok := e.(*bmc); ok && st == sat.Unknown {
			r.Safe = b.k
		}
	}
	if t != nil {
		r.Trace = canonical(g, p, m.trace(g, t))
		r.Safe = 0
		if r.Shortest {
			r.Safe = t.Steps() - 1
		}
		if err := g.CheckTrace(p, r.Trace); err != nil {
			return nil, fmt.Errorf("%v gave a trace that does not "+
				"replay: %w", r.Engine, err)
		}
	}
	return r.confirm(g)
}

// confirm runs the certificate checker on a Holds verdict. A proof too
// large to check is no verdict, and one that fails is an error.
func (r *Result) confirm(g *aig.Graph) (*Result, error) {
	if r.Verdict != Holds {
		return r, nil
	}
	err := proof.Check(g, r.Proof, 0)
	if errors.Is(err, proof.ErrBudget) {
		r.Verdict, r.Proof = Unknown, nil
		return r, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%v gave a proof that does not check: %w",
			r.Engine, err)
	}
	return r, nil
}

func (o Options) defaults() Options {
	if len(o.Engines) == 0 {
		o.Engines = []Engine{BMC, KInduction, PDR}
	}
	if o.Budget <= 0 {
		o.Budget = DefaultBudget
	}
	if o.Jobs == nil {
		o.Jobs = env.Sequential{}
	}
	return o
}

// firstRound is the step budget of the first round. Every round has a
// quarter more than the one before, up to lastRound, so the round that
// ends a check, which waits for every engine, is a fifth of the work at
// most. pollSteps is the work between two calls of Stop, about a tenth of
// a second.
const (
	firstRound = 20_000
	lastRound  = 20_000_000
	pollSteps  = 4_000_000
)

// inductionShare is the step budget of k-induction next to other
// engines: what it can prove, it mostly proves early.
const inductionShare = 100_000_000

// portfolio runs the engines in rounds. It returns the first engine in
// the list that finished, in the earliest round where one did, and its
// answer, or -1 and Unknown.
func portfolio(engines []engine, o Options) (int, sat.Status) {
	slice := int64(firstRound)
	for {
		if o.Stop != nil && o.Stop() {
			return -1, sat.Unknown
		}
		var live []int
		for i, e := range engines {
			limit := o.Budget
			if o.Engines[i] == KInduction && len(engines) > 1 {
				limit = min(limit, inductionShare)
			}
			if !e.stuck() && e.work() < limit {
				live = append(live, i)
			}
		}
		if len(live) == 0 {
			return -1, sat.Unknown
		}
		sts := make([]sat.Status, len(live))
		o.Jobs.Run(o.Limit, len(live), func(i int) {
			e := engines[live[i]]
			sts[i] = o.run(e, min(slice, o.Budget-e.work()))
		})
		for i, st := range sts {
			if st != sat.Unknown {
				return live[i], st
			}
		}
		slice = min(slice+slice/4, lastRound)
	}
}

// run lets e do steps, and polls Stop while it does.
func (o Options) run(e engine, steps int64) sat.Status {
	for end := e.work() + steps; ; {
		from := e.work()
		st := e.run(min(pollSteps, end-from))
		if st != sat.Unknown || e.work() >= end || e.work() == from ||
			o.Stop != nil && o.Stop() {
			return st
		}
	}
}

// shorten looks for a trace shorter than t with half the work that
// found t. It reports whether the trace it returns is a shortest one.
func shorten(b *bmc, t *aig.Trace, work int64, o Options) (*aig.Trace,
	bool,
) {
	b.limit(t.Steps() - 1)
	if o.run(b, work/2) == sat.Sat {
		return b.trace, true
	}
	return t, b.k >= b.max
}

// CheckJustice decides whether justice property j of g has a
// counterexample: a lasso on which its literals and the fairness
// constraints hold again and again. It checks the safety property of
// g.LiveToSafe(j), and the certificate of a Holds verdict is about that
// graph's property 0.
func CheckJustice(g *aig.Graph, j int, o Options) (*Result, error) {
	safe := g.LiveToSafe(j)
	r, err := Check(safe, 0, o)
	if err != nil || r.Trace == nil {
		return r, err
	}
	if r.Trace, err = g.LassoOf(r.Trace); err == nil {
		err = g.CheckLasso(j, r.Trace)
	}
	if err != nil {
		return nil, fmt.Errorf("%v gave a lasso that does not replay: %w",
			r.Engine, err)
	}
	return r, nil
}

// prep relates the graph the engines see to the one given to Check.
type prep struct {
	m *aig.Map
	// facts are cubes over the latches of the given graph that the
	// reduction relies on being unreachable.
	facts []cube
	work  int64 // that it took
}

// trace carries a trace of the reduced graph over to g, with every
// input the reduction dropped at 0.
func (q *prep) trace(g *aig.Graph, t *aig.Trace) *aig.Trace {
	out := &aig.Trace{Init: make([]bool, len(g.Latches)), Loop: -1}
	for i, l := range g.Latches {
		out.Init[i] = l.Init == aig.Init1
	}
	for i, old := range q.m.Latches {
		out.Init[old] = t.Init[i]
	}
	for _, in := range t.Inputs {
		row := make([]bool, len(g.Inputs))
		for i, old := range q.m.Inputs {
			row[old] = in[i]
		}
		out.Inputs = append(out.Inputs, row)
	}
	return out
}

// certificate states the proof over the latches of g.
func (q *prep) certificate(g *aig.Graph, p int, inv []cube, depth int,
	unique bool) *proof.Certificate {
	c := &proof.Certificate{Property: g.Props[p].Name, Index: p,
		Depth: depth, Unique: unique}
	add := func(x cube) {
		cl := make(proof.Clause, len(x))
		for i, l := range x {
			cl[i] = proof.LatchLit{Latch: int(l >> 1), Value: l&1 != 0}
		}
		c.Clauses = append(c.Clauses, cl)
	}
	for _, x := range q.facts {
		add(x)
	}
	for _, x := range inv {
		y := make(cube, len(x))
		for i, l := range x {
			y[i] = uint32(q.m.Latches[l>>1])<<1 | l&1
		}
		slices.Sort(y)
		add(y)
	}
	c.Canonical()
	return c
}
