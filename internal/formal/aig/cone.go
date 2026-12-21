package aig

// Map relates a graph made by Cone to the graph it came from.
type Map struct {
	Inputs  []int // new input index -> old input index
	Latches []int // new latch index -> old latch index
}

// Cone returns the cone of influence of the given properties and
// justice properties (in that order), rebuilt with And, and the map of
// its inputs and latches. Every constraint is kept with its cone, and
// the fairness constraints when there is a justice property.
//
// repl may give, per latch, the literal (the constant, a latch, or its
// negation) the latch always equals, which then takes its place; a
// latch without one has its own literal. Chains are followed. The
// caller vouches for the equalities. repl may be nil.
func (g *Graph) Cone(props, justice []int, repl []Lit) (*Graph, *Map) {
	res := func(l Lit) Lit {
		for repl != nil && g.Kind(l.Node()) == LatchNode {
			r := repl[g.Index(l.Node())].NotIf(l.Neg())
			if r == l {
				break
			}
			l = r
		}
		return l
	}
	mark := make([]bool, len(g.nodes))
	mark[0] = true
	var stack []int
	visit := func(l Lit) {
		if n := res(l).Node(); !mark[n] {
			mark[n] = true
			stack = append(stack, n)
		}
	}
	for _, p := range props {
		visit(g.Props[p].Lit)
	}
	for _, c := range g.Constraints {
		visit(c.Lit)
	}
	for _, j := range justice {
		for _, l := range g.justiceLits(j) {
			visit(l)
		}
	}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch nd := g.nodes[n]; {
		case nd.a < tagMin:
			visit(nd.a)
			visit(nd.b)
		case nd.a == tagLatch:
			visit(g.Latches[nd.b].Next)
		}
	}
	out, m := New(), &Map{}
	to := make([]Lit, len(g.nodes))
	for i, in := range g.Inputs {
		if mark[in.Node] {
			to[in.Node] = out.AddInput(in.Name)
			m.Inputs = append(m.Inputs, i)
		}
	}
	for i, l := range g.Latches {
		if mark[l.Node] {
			to[l.Node] = out.AddLatch(l.Name, l.Init)
			m.Latches = append(m.Latches, i)
		}
	}
	get := func(l Lit) Lit {
		l = res(l)
		return to[l.Node()].NotIf(l.Neg())
	}
	for n, nd := range g.nodes {
		if nd.a < tagMin && mark[n] {
			to[n] = out.And(get(nd.a), get(nd.b))
		}
	}
	for i, old := range m.Latches {
		out.Latches[i].Next = get(g.Latches[old].Next)
	}
	for _, p := range props {
		q := g.Props[p]
		out.Props = append(out.Props, Prop{q.Kind, q.Name, get(q.Lit)})
	}
	for _, c := range g.Constraints {
		if l := get(c.Lit); l != True {
			out.AddConstraint(c.Name, l)
		}
	}
	for _, j := range justice {
		ls := make([]Lit, len(g.Justice[j].Lits))
		for i, l := range g.Justice[j].Lits {
			ls[i] = get(l)
		}
		out.AddJustice(g.Justice[j].Name, ls...)
	}
	if len(justice) > 0 {
		for _, f := range g.Fairness {
			out.AddFairness(f.Name, get(f.Lit))
		}
	}
	return out, m
}

// OutputsAsBad turns the outputs into bad-state properties when the
// graph has no property of any kind, which is how AIGER files older
// than 1.9 state one.
func (g *Graph) OutputsAsBad() {
	if len(g.Props) > 0 || len(g.Justice) > 0 {
		return
	}
	for _, o := range g.Outputs {
		g.AddBad(o.Name, o.Lit)
	}
	g.Outputs = nil
}
