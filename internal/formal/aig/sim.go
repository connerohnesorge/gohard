package aig

import (
	"errors"
	"fmt"
)

// Trace is a finite run: a start state and one input vector per step.
// With Loop >= 0 it is a lasso: the state after the last step is the
// state at step Loop, and steps Loop to the last repeat forever.
type Trace struct {
	Init   []bool   // the value of each latch at step 0
	Inputs [][]bool // per step, the value of each input
	Loop   int
}

// Steps returns the number of steps.
func (t *Trace) Steps() int { return len(t.Inputs) }

// Sim evaluates a graph on 64 independent runs at once, one per bit.
type Sim struct {
	g    *Graph
	vals []uint64
	next []uint64
}

// NewSim returns a simulator of g with every input and latch at 0.
func NewSim(g *Graph) *Sim {
	return &Sim{g: g, vals: make([]uint64, len(g.nodes)),
		next: make([]uint64, len(g.Latches))}
}

// SetInput sets the word of input i.
func (s *Sim) SetInput(i int, w uint64) { s.vals[s.g.Inputs[i].Node] = w }

// SetLatch sets the word of latch i.
func (s *Sim) SetLatch(i int, w uint64) { s.vals[s.g.Latches[i].Node] = w }

// Eval computes every AND node from the inputs and latches.
func (s *Sim) Eval() {
	v := s.vals
	for i, nd := range s.g.nodes {
		if nd.a < tagMin {
			a := v[nd.a>>1] ^ -uint64(nd.a&1)
			b := v[nd.b>>1] ^ -uint64(nd.b&1)
			v[i] = a & b
		}
	}
}

// Value returns the word of a literal after Eval.
func (s *Sim) Value(l Lit) uint64 { return s.vals[l>>1] ^ -uint64(l&1) }

// Step moves every latch to its next state. Call Eval first.
func (s *Sim) Step() {
	for i := range s.g.Latches {
		s.next[i] = s.Value(s.g.Latches[i].Next)
	}
	for i := range s.g.Latches {
		s.vals[s.g.Latches[i].Node] = s.next[i]
	}
}

// load checks the shape and the start state of a trace.
func (s *Sim) load(t *Trace) error {
	g := s.g
	if len(t.Init) != len(g.Latches) {
		return fmt.Errorf("trace has %d latch values, the model %d latches",
			len(t.Init), len(g.Latches))
	}
	for i, l := range g.Latches {
		if l.Init != InitFree && t.Init[i] != (l.Init == Init1) {
			return fmt.Errorf("latch %d does not start in its reset value",
				i)
		}
		s.SetLatch(i, word(t.Init[i]))
	}
	for k, in := range t.Inputs {
		if len(in) != len(g.Inputs) {
			return fmt.Errorf("step %d has %d input values, "+
				"the model %d inputs", k, len(in), len(g.Inputs))
		}
	}
	return nil
}

func word(b bool) uint64 {
	if b {
		return ^uint64(0)
	}
	return 0
}

// step evaluates step k of t and checks the constraints.
func (s *Sim) step(t *Trace, k int) error {
	for i, b := range t.Inputs[k] {
		s.SetInput(i, word(b))
	}
	s.Eval()
	for i, c := range s.g.Constraints {
		if s.Value(c.Lit)&1 == 0 {
			return fmt.Errorf("constraint %d fails at step %d", i, k)
		}
	}
	return nil
}

// CheckTrace replays t and returns nil exactly when it is a trace of
// the model on which property p is reached at the last step.
func (g *Graph) CheckTrace(p int, t *Trace) error {
	if t.Steps() == 0 {
		return errors.New("the trace has no step")
	}
	s := NewSim(g)
	if err := s.load(t); err != nil {
		return err
	}
	for k := range t.Inputs {
		if k > 0 {
			s.Step()
		}
		if err := s.step(t, k); err != nil {
			return err
		}
	}
	if s.Value(g.Props[p].Lit)&1 == 0 {
		return fmt.Errorf("property %d is not reached at step %d", p,
			t.Steps()-1)
	}
	return nil
}

// Reaches reports whether t reaches property p at its last step whatever
// value the inputs have that free holds of, by index: it computes over
// 0, 1 and "not known", so false may be wrong.
func (g *Graph) Reaches(p int, t *Trace, free func(i int) bool) bool {
	if g.CheckTrace(p, t) != nil {
		return false
	}
	type rails struct{ is1, is0 bool }
	v := make([]rails, len(g.nodes))
	v[0].is0 = true
	of := func(l Lit) rails {
		x := v[l>>1]
		if l&1 != 0 {
			x.is1, x.is0 = x.is0, x.is1
		}
		return x
	}
	for i, l := range g.Latches {
		v[l.Node] = rails{t.Init[i], !t.Init[i]}
	}
	next := make([]rails, len(g.Latches))
	for k, in := range t.Inputs {
		if k > 0 {
			for i, l := range g.Latches {
				next[i] = of(l.Next)
			}
			for i, l := range g.Latches {
				v[l.Node] = next[i]
			}
		}
		for i, b := range in {
			v[g.Inputs[i].Node] = rails{}
			if !free(i) {
				v[g.Inputs[i].Node] = rails{b, !b}
			}
		}
		for i, nd := range g.nodes {
			if nd.a < tagMin {
				a, b := of(nd.a), of(nd.b)
				v[i] = rails{a.is1 && b.is1, a.is0 || b.is0}
			}
		}
		for _, c := range g.Constraints {
			if !of(c.Lit).is1 {
				return false
			}
		}
	}
	return of(g.Props[p].Lit).is1
}

// CheckLasso replays the lasso t and returns nil exactly when it is a
// trace of the model that closes at t.Loop and on whose loop every
// literal of justice property j and every fairness constraint is true
// at least once.
func (g *Graph) CheckLasso(j int, t *Trace) error {
	if t.Loop < 0 || t.Loop >= t.Steps() {
		return errors.New("the trace has no loop")
	}
	lits := g.justiceLits(j)
	seen := make([]bool, len(lits))
	s := NewSim(g)
	if err := s.load(t); err != nil {
		return err
	}
	start := make([]uint64, len(g.Latches))
	for k := range t.Inputs {
		if k == t.Loop {
			for i, l := range g.Latches {
				start[i] = s.vals[l.Node]
			}
		}
		if err := s.step(t, k); err != nil {
			return err
		}
		for i, l := range lits {
			if k >= t.Loop && s.Value(l)&1 != 0 {
				seen[i] = true
			}
		}
		s.Step()
	}
	for i, l := range g.Latches {
		if s.vals[l.Node] != start[i] {
			return fmt.Errorf("latch %d differs at the ends of the loop", i)
		}
	}
	for i, ok := range seen {
		if !ok {
			return fmt.Errorf("justice literal %d is never true in the loop",
				i)
		}
	}
	return nil
}

// justiceLits returns the literals of justice property j followed by
// the fairness constraints.
func (g *Graph) justiceLits(j int) []Lit {
	lits := append([]Lit(nil), g.Justice[j].Lits...)
	for _, f := range g.Fairness {
		lits = append(lits, f.Lit)
	}
	return lits
}
