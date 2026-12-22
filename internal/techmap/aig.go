package techmap

import "errors"

// A lit is a node of a graph with a sign: twice the index, plus one if
// inverted. Node 0 is the constant 0.
type lit uint32

const (
	lit0 lit = 0
	lit1 lit = 1
	// litX is an unknown bit while a word operator is taken apart: the
	// operators choose the cheapest value. No node has it as an input.
	litX lit = 1<<32 - 4
	// none marks a literal that no longer exists.
	none lit = 1<<32 - 1
)

func mk(n uint32) lit          { return lit(n << 1) }
func (l lit) node() uint32     { return uint32(l >> 1) }
func (l lit) neg() bool        { return l&1 != 0 }
func (l lit) not() lit         { return l ^ 1 }
func (l lit) notIf(b bool) lit { return l ^ b2l(b) }
func (l lit) onto(m []lit) lit { return m[l>>1] ^ l&1 }
func (l lit) constant() bool   { return l <= 1 }
func (l lit) known() bool      { return l < litX }
func b2l(b bool) lit {
	if b {
		return 1
	}
	return 0
}

type nodeKind uint8

const (
	kConst nodeKind = iota
	// kIn is a bit that something else drives: a port, a register or a
	// block.
	kIn
	// kAnd is the conjunction of a and b.
	kAnd
	// kCarry is the majority of a, b and c that a SB_CARRY computes. No
	// LUT ever covers it.
	kCarry
)

type node struct {
	a, b, c lit
	kind    nodeKind
	// org is the cell of the flat design the node was made for.
	org int32
}

// A graph is an and-inverter graph with carry nodes. Equal nodes exist
// once, and every node comes after those it reads.
type graph struct {
	n     []node
	table []uint32 // open addressing over the and and carry nodes
	used  int
	org   int32 // of the nodes added now
	limit int
}

var errLimit = errors.New("the design has too many gates")

func newGraph(limit int) *graph {
	return &graph{
		n: make([]node, 1, 1024), table: make([]uint32, 1024),
		limit: limit,
	}
}

// full reports whether the graph has reached its limit. It then stops
// growing, and what it computes is meaningless.
func (g *graph) full() bool { return len(g.n) > g.limit }

func hash3(a, b, c lit) uint32 {
	h := uint64(a)*0x9e3779b97f4a7c15 ^ uint64(b)*0xc2b2ae3d27d4eb4f ^
		uint64(c)*0x165667b19e3779f9
	return uint32(h>>32) ^ uint32(h)
}

func (g *graph) input() lit {
	if g.full() {
		return lit0
	}
	g.n = append(g.n, node{kind: kIn, org: g.org})
	return mk(uint32(len(g.n) - 1))
}

// find returns the node with these inputs, adding it if add is set.
func (g *graph) find(k nodeKind, a, b, c lit, add bool) lit {
	mask := uint32(len(g.table) - 1)
	i := hash3(a, b, c+lit(k)) & mask
	for ; g.table[i] != 0; i = (i + 1) & mask {
		n := &g.n[g.table[i]]
		if n.a == a && n.b == b && n.c == c && n.kind == k {
			return mk(g.table[i])
		}
	}
	if !add {
		return none
	}
	if g.full() {
		return lit0
	}
	id := uint32(len(g.n))
	g.n = append(g.n, node{a, b, c, k, g.org})
	g.table[i] = id
	if g.used++; 2*g.used > len(g.table) {
		g.grow()
	}
	return mk(id)
}

func (g *graph) grow() {
	g.table = make([]uint32, 2*len(g.table))
	mask := uint32(len(g.table) - 1)
	for id := range g.n {
		n := &g.n[id]
		if n.kind != kAnd && n.kind != kCarry {
			continue
		}
		i := hash3(n.a, n.b, n.c+lit(n.kind)) & mask
		for g.table[i] != 0 {
			i = (i + 1) & mask
		}
		g.table[i] = uint32(id)
	}
}

func (g *graph) isAnd(l lit) bool { return g.n[l>>1].kind == kAnd }

// trivial returns a & b if that needs no node.
func (g *graph) trivial(a, b lit) lit {
	switch {
	case a > b:
		a, b = b, a
	}
	switch {
	case a == lit0 || a == b.not():
		return lit0
	case a == lit1 || a == b:
		return b
	}
	return none
}

// and returns a & b. Beyond the constants it looks one level down, as
// in Brummayer and Biere, "Local two-level and-inverter graph
// minimization without blowup" (2006).
func (g *graph) and(a, b lit) lit {
	for {
		if x := g.trivial(a, b); x != none {
			return x
		}
		if a > b {
			a, b = b, a
		}
		x, y, changed := g.level2(a, b)
		if !changed {
			return g.find(kAnd, a, b, 0, true)
		}
		a, b = x, y
	}
}

// level2 returns two literals with the same conjunction as a and b that
// are nearer to the inputs, if there are any.
func (g *graph) level2(a, b lit) (lit, lit, bool) {
	for range 2 {
		if n := &g.n[a>>1]; n.kind == kAnd {
			if !a.neg() {
				switch {
				case n.a == b.not() || n.b == b.not():
					return lit0, lit0, true
				case n.a == b || n.b == b:
					return a, a, true
				}
				if m := &g.n[b>>1]; m.kind == kAnd {
					if !b.neg() {
						if n.a == m.a.not() || n.a == m.b.not() ||
							n.b == m.a.not() || n.b == m.b.not() {
							return lit0, lit0, true
						}
					} else {
						switch {
						case n.a == m.a.not() || n.a == m.b.not() ||
							n.b == m.a.not() || n.b == m.b.not():
							return a, a, true
						case n.a == m.a || n.b == m.a:
							return a, m.b.not(), true
						case n.a == m.b || n.b == m.b:
							return a, m.a.not(), true
						}
					}
				}
			} else {
				switch {
				case n.a == b.not() || n.b == b.not():
					return b, b, true
				case n.a == b:
					return n.b.not(), b, true
				case n.b == b:
					return n.a.not(), b, true
				}
				if m := &g.n[b>>1]; b.neg() && m.kind == kAnd {
					switch {
					case n.a == m.a && n.b == m.b.not(),
						n.a == m.b && n.b == m.a.not():
						return n.a.not(), n.a.not(), true
					case n.b == m.a && n.a == m.b.not(),
						n.b == m.b && n.a == m.a.not():
						return n.b.not(), n.b.not(), true
					}
				}
			}
		}
		a, b = b, a
	}
	return a, b, false
}

func (g *graph) or(a, b lit) lit { return g.and(a.not(), b.not()).not() }

func (g *graph) xor(a, b lit) lit {
	return g.and(g.and(a, b).not(), g.and(a.not(), b.not()).not())
}

// mux is b if s is 1 and a if it is 0.
func (g *graph) mux(s, a, b lit) lit {
	switch {
	case a == b:
		return a
	case a == b.not():
		return g.xor(s, a)
	}
	return g.and(g.and(s, b).not(), g.and(s.not(), a).not()).not()
}

// maj is the majority of three bits as ordinary logic.
func (g *graph) maj(a, b, c lit) lit {
	return g.or(g.and(a, b), g.and(c, g.or(a, b)))
}

// carry is the majority of three bits as a SB_CARRY, unless it is one
// of them. c is the carry input.
func (g *graph) carry(a, b, c lit) lit {
	switch {
	case a == b || a == c:
		return a
	case b == c:
		return b
	case a == b.not():
		return c
	case a == c.not():
		return b
	case b == c.not():
		return a
	}
	if c.neg() && g.n[c>>1].kind == kCarry {
		// The majority of the inverses is the inverse: a chain goes on
		// from the plain carry.
		return g.carry(a.not(), b.not(), c.not()).not()
	}
	if a > b {
		a, b = b, a
	}
	// A carry chain starts from a constant if it can.
	if a.constant() && g.n[c>>1].kind != kCarry {
		a, c = c, a
		if a > b {
			a, b = b, a
		}
	}
	return g.find(kCarry, a, b, c, true)
}

// live returns which nodes the roots need.
func (g *graph) live(roots []lit) []bool {
	on := make([]bool, len(g.n))
	for _, r := range roots {
		on[r>>1] = true
	}
	for i := len(g.n) - 1; i > 0; i-- {
		n := &g.n[i]
		if on[i] && n.kind >= kAnd {
			on[n.a>>1], on[n.b>>1] = true, true
			if n.kind == kCarry {
				on[n.c>>1] = true
			}
		}
	}
	return on
}

// size counts the and nodes that the roots need.
func (g *graph) size(roots []lit) int {
	n := 0
	for i, x := range g.live(roots) {
		if x && g.n[i].kind == kAnd {
			n++
		}
	}
	return n
}

// restart returns an empty graph with the inputs of g, in their order,
// and the map from old to new literals with the inputs filled in.
func (g *graph) restart() (*graph, []lit) {
	h := newGraph(g.limit)
	m := make([]lit, len(g.n))
	for i := range g.n {
		m[i] = none
		if g.n[i].kind == kIn {
			h.org = g.n[i].org
			m[i] = h.input()
		}
	}
	m[0] = lit0
	return h, m
}

// copyNode builds node i of g in h from its mapped inputs.
func (g *graph) copyNode(h *graph, m []lit, i int) lit {
	n := &g.n[i]
	h.org = n.org
	if n.kind == kCarry {
		return h.carry(n.a.onto(m), n.b.onto(m), n.c.onto(m))
	}
	return h.and(n.a.onto(m), n.b.onto(m))
}
