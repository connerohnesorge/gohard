package aig

import (
	"errors"
	"fmt"
)

// LiveToSafe returns the graph whose only property, a bad state, is
// reachable exactly when justice property j of g has a counterexample
// (Biere, Artho and Schuppan, "Liveness Checking as Safety Checking",
// 2002). An extra input picks a step whose state is saved; the bad
// state is being in the saved state again after every justice and
// fairness literal was true at some step in between.
//
// The new graph has the inputs of g and then the extra one, and the
// latches of g, then a copy of each, then one that says a state is
// saved, then one per justice literal and fairness constraint.
func (g *Graph) LiveToSafe(j int) *Graph {
	out := New()
	to := make([]Lit, len(g.nodes))
	for _, in := range g.Inputs {
		to[in.Node] = out.AddInput(in.Name)
	}
	pick := out.AddInput("save")
	for _, l := range g.Latches {
		to[l.Node] = out.AddLatch(l.Name, l.Init)
	}
	copies := make([]Lit, len(g.Latches))
	for i, l := range g.Latches {
		name := ""
		if l.Name != "" {
			name = "saved " + l.Name
		}
		copies[i] = out.AddLatch(name, Init0)
	}
	saved := out.AddLatch("saved", Init0)
	for n, nd := range g.nodes {
		if nd.a < tagMin {
			to[n] = out.And(to[nd.a>>1]^nd.a&1, to[nd.b>>1]^nd.b&1)
		}
	}
	get := func(l Lit) Lit { return to[l>>1] ^ l&1 }
	save := out.And(pick, saved^1)
	in := out.Or(save, saved)
	out.SetNext(saved, in)
	same := []Lit{saved}
	for i, l := range g.Latches {
		now := to[l.Node]
		out.SetNext(now, get(l.Next))
		out.SetNext(copies[i], out.Mux(save, now, copies[i]))
		same = append(same, out.Eq(now, copies[i]))
	}
	for i, l := range g.justiceLits(j) {
		seen := out.AddLatch(fmt.Sprintf("seen %d", i), Init0)
		out.SetNext(seen, out.And(in, out.Or(seen, get(l))))
		same = append(same, seen)
	}
	out.AddBad(g.Justice[j].Name, out.AndN(same...))
	for _, c := range g.Constraints {
		out.AddConstraint(c.Name, get(c.Lit))
	}
	return out
}

// LassoOf turns a trace of g.LiveToSafe(j) that reaches its property
// into the lasso of g that it stands for.
func (g *Graph) LassoOf(t *Trace) (*Trace, error) {
	out := &Trace{Init: t.Init[:len(g.Latches)], Loop: -1}
	last := t.Steps() - 1
	for k, in := range t.Inputs[:max(last, 0)] {
		out.Inputs = append(out.Inputs, in[:len(g.Inputs)])
		if in[len(g.Inputs)] && out.Loop < 0 {
			out.Loop = k
		}
	}
	if out.Loop < 0 {
		return nil, errors.New("the trace saves no state")
	}
	return out, nil
}
