package mc

import (
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
)

// lifter shrinks a state to a cube of latch values that alone, under
// the same inputs, give the wanted literals their values.
type lifter struct {
	g     *aig.Graph
	val   []uint8 // by node: 0 unknown, 1 false, 2 true
	cost  []int32 // of justifying the value
	keep  []bool
	nodes []int // nodes evaluated, fanins first
	seen  int   // nodes the last lift evaluated
	stack []int

	// The cost of a latch, and of an input that is 1.
	latchCost, inputCost int32
}

func newLifter(g *aig.Graph) *lifter {
	n := g.NumNodes()
	return &lifter{g: g, val: make([]uint8, n), cost: make([]int32, n),
		keep: make([]bool, n), latchCost: 1}
}

func truth(b bool) uint8 {
	if b {
		return 2
	}
	return 1
}

const maxCost = 1 << 28

// eval computes the value of node n and the cost of justifying it, from
// the leaf values that leaf gives.
func (l *lifter) eval(n int, leaf func(n int) bool) {
	l.stack = append(l.stack, n)
	for len(l.stack) > 0 {
		n := l.stack[len(l.stack)-1]
		if l.val[n] != 0 {
			l.stack = l.stack[:len(l.stack)-1]
			continue
		}
		switch l.g.Kind(n) {
		case aig.Const:
			l.val[n], l.cost[n] = 1, 0
		case aig.InputNode:
			l.val[n], l.cost[n] = truth(leaf(n)), 0
			if l.val[n] == 2 {
				l.cost[n] = l.inputCost
			}
		case aig.LatchNode:
			l.val[n], l.cost[n] = truth(leaf(n)), l.latchCost
		default:
			a, b := l.g.Fanins(n)
			if l.val[a.Node()] == 0 || l.val[b.Node()] == 0 {
				l.stack = append(l.stack, b.Node(), a.Node())
				continue
			}
			ca, cb := l.cost[a.Node()], l.cost[b.Node()]
			switch va, vb := l.is(a), l.is(b); {
			case va && vb:
				l.val[n], l.cost[n] = 2, min(ca+cb, maxCost)
			case va:
				l.val[n], l.cost[n] = 1, cb
			case vb:
				l.val[n], l.cost[n] = 1, ca
			default:
				l.val[n], l.cost[n] = 1, min(ca, cb)
			}
		}
		l.nodes = append(l.nodes, n)
	}
}

func (l *lifter) is(x aig.Lit) bool {
	return l.val[x.Node()] == 2 != x.Neg()
}

// lift returns a cube of the latch values that justify the values of
// the wanted literals under the values of leaf. When in is not nil, it
// sets the entries of the inputs that are 1 and take part.
func (l *lifter) lift(want []aig.Lit, leaf func(n int) bool,
	in []bool) cube {
	for _, w := range want {
		l.eval(w.Node(), leaf)
		l.keep[w.Node()] = true
	}
	var c cube
	for i := len(l.nodes) - 1; i >= 0; i-- {
		n := l.nodes[i]
		keep := l.keep[n]
		v := l.val[n]
		if keep && l.g.Kind(n) == aig.LatchNode {
			x := uint32(l.g.Index(n)) << 1
			if v == 1 {
				x |= 1
			}
			c = append(c, x)
		}
		if keep && in != nil && v == 2 &&
			l.g.Kind(n) == aig.InputNode {
			in[l.g.Index(n)] = true
		}
		if keep && l.g.IsAnd(n) {
			a, b := l.g.Fanins(n)
			an, bn := a.Node(), b.Node()
			switch {
			case v == 2:
				l.keep[an], l.keep[bn] = true, true
			case l.is(a):
				l.keep[bn] = true
			case l.is(b):
				l.keep[an] = true
			case l.keep[an] || l.keep[bn]:
				// One fanin is justified already.
			case l.cost[an] <= l.cost[bn]:
				l.keep[an] = true
			default:
				l.keep[bn] = true
			}
		}
	}
	for _, n := range l.nodes {
		l.val[n], l.keep[n] = 0, false
	}
	l.seen = len(l.nodes)
	l.nodes = l.nodes[:0]
	slices.Sort(c)
	return c
}
