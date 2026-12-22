package mc

import "github.com/connerohnesorge/gohard/v2/internal/formal/aig"

// canonical clears every input and free reset value of t that reaching
// property p does not need, so what is left set matters. It walks back
// from the last step and keeps, at each gate, the fanin that needs the
// fewest ones, repeating while that clears more.
func canonical(g *aig.Graph, p int, t *aig.Trace) *aig.Trace {
	for range 4 {
		next := sparse(g, p, t)
		if ones(next) >= ones(t) {
			break
		}
		t = next
	}
	return t
}

func ones(t *aig.Trace) int {
	n := 0
	for _, row := range append([][]bool{t.Init}, t.Inputs...) {
		for _, b := range row {
			if b {
				n++
			}
		}
	}
	return n
}

func sparse(g *aig.Graph, p int, t *aig.Trace) *aig.Trace {
	states := statesOf(g, t)
	out := &aig.Trace{Init: make([]bool, len(t.Init)), Loop: t.Loop,
		Inputs: make([][]bool, len(t.Inputs))}
	want := []aig.Lit{g.Props[p].Lit}
	l := newLifter(g)
	l.latchCost = 1
	l.inputCost = 1
	for k := len(t.Inputs) - 1; k >= 0; k-- {
		for _, c := range g.Constraints {
			want = append(want, c.Lit)
		}
		row := make([]bool, len(g.Inputs))
		c := l.lift(want, func(n int) bool {
			if g.Kind(n) == aig.InputNode {
				return t.Inputs[k][g.Index(n)]
			}
			return states[k][g.Index(n)] == 1
		}, row)
		out.Inputs[k] = row
		want = want[:0]
		for _, x := range c {
			if k == 0 {
				out.Init[x>>1] = x&1 == 0
			} else {
				want = append(want, g.Latches[x>>1].Next)
			}
		}
	}
	for i, x := range g.Latches {
		if x.Init != aig.InitFree {
			out.Init[i] = x.Init == aig.Init1
		}
	}
	return out
}
