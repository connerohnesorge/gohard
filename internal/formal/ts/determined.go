package ts

import (
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// FirstState is the name of the state that Determined adds: 1 in the
// first step.
const FirstState = "$first_step"

// Determined returns a system with the same runs in which every state
// starts at 0s and 1s: the free bits of a state are read from an input
// in the first step. Many tools take a free first value wrongly or not
// at all; yosys-abc proves false properties of such latches. The inputs
// it adds come last, with Kind Power, and are named after the state.
// inits gives the input of each state, by index, or -1. The result has
// at most limit nodes.
func (s *System) Determined(limit int) (out *System, inits []int,
	err error,
) {
	out = New(limit)
	err = Guard(func() error {
		inits = s.determined(out)
		return nil
	})
	return out, inits, err
}

func (s *System) determined(out *System) (inits []int) {
	to := make([]Node, len(s.exprs))
	for _, v := range s.Inputs {
		to[v.Node] = out.AddInput(v.Name, s.Width(v.Node), v.Kind, v.Srcs)
	}
	names := map[string]bool{}
	for _, l := range [][]Var{s.Inputs, s.States} {
		for _, v := range l {
			names[v.Name] = true
		}
	}
	unique := func(base string) string {
		name := base
		for i := 2; names[name]; i++ {
			name = fmt.Sprintf("%s$%d", base, i)
		}
		names[name] = true
		return name
	}
	states := make([]Node, len(s.States))
	free := false
	for i, v := range s.States {
		init := []byte(v.Init)
		for j, c := range init {
			if c == 'x' {
				init[j], free = '0', true
			}
		}
		states[i] = out.AddState(v.Name, rtl.Const(init), v.Srcs)
	}
	var first Node
	if free {
		first = out.AddState(unique(FirstState), "1", nil)
		out.SetNext(first, out.Bool(false))
	}
	for i, v := range s.States {
		to[v.Node] = states[i]
		inits = append(inits, -1)
		if v.Init.Defined() {
			continue
		}
		mask := []byte(v.Init)
		for j, c := range mask {
			mask[j] = '0'
			if c == 'x' {
				mask[j] = '1'
			}
		}
		w := len(mask)
		inits[i] = len(out.Inputs)
		in := out.AddInput(unique(v.Name+".init"), w, Power, v.Srcs)
		to[v.Node] = out.Or(states[i], out.And(out.Repeat(first, w),
			out.And(in, out.Const(rtl.Const(mask)))))
	}
	s.copyTo(out, to)
	for i, v := range s.States {
		out.SetNext(states[i], to[v.Next])
	}
	return inits
}

// copyTo adds the logic of s to out, where to has the leaves, and the
// roots but for the next states.
func (s *System) copyTo(out *System, to []Node) {
	for _, n := range s.cone(s.Roots(), func(n Node) bool {
		return to[n] != 0
	}) {
		e := &s.exprs[n]
		to[n] = out.apply(e, to[e.A], to[e.B], to[e.C])
	}
	for _, p := range s.Props {
		p.Bad = to[p.Bad]
		out.Props = append(out.Props, p)
	}
	for _, l := range []struct {
		from []Named
		to   *[]Named
	}{
		{s.Constraints, &out.Constraints}, {s.Outputs, &out.Outputs},
		{s.Justice, &out.Justice}, {s.Fairness, &out.Fairness},
	} {
		for _, x := range l.from {
			x.Node = to[x.Node]
			*l.to = append(*l.to, x)
		}
	}
}

// apply builds the operator of e over other operands.
func (s *System) apply(e *Expr, a, b, c Node) Node {
	switch e.Op {
	case Const:
		return s.Const(e.Val)
	case Not:
		return s.Not(a)
	case RedXor:
		return s.RedXor(a)
	case And:
		return s.And(a, b)
	case Or:
		return s.Or(a, b)
	case Xor:
		return s.Xor(a, b)
	case Add:
		return s.Add(a, b)
	case Mul:
		return s.Mul(a, b)
	case UDiv:
		return s.UDiv(a, b)
	case URem:
		return s.URem(a, b)
	case Shl, Lshr, Ashr:
		return s.Shift(e.Op, a, b)
	case Eq:
		return s.Eq(a, b)
	case Ult:
		return s.Ult(a, b)
	case Slt:
		return s.Slt(a, b)
	case Concat:
		return s.Concat(a, b)
	case Slice:
		return s.Slice(a, e.Lo, e.Width)
	case Ite:
		return s.Ite(c, a, b)
	}
	panic("ts: no operator")
}

// Reached returns the nodes that the roots depend on, operands first.
func (s *System) Reached() []Node {
	return s.cone(s.Roots(), func(Node) bool { return false })
}
