package aig

import "slices"

// Lit is a node with a sign: node index times two, plus one when
// negated. The zero Lit is the constant false.
type Lit uint32

// The constants, literals of node 0.
const (
	False Lit = 0
	True  Lit = 1
)

// MaxNodes bounds the nodes of a graph, so every literal fits a Lit
// with room for the tags of inputs and latches.
const MaxNodes = 1 << 30

// MkLit returns the literal of node n, negated when neg is set.
func MkLit(n int, neg bool) Lit {
	l := Lit(n) << 1
	if neg {
		l |= 1
	}
	return l
}

// Node returns the literal's node.
func (l Lit) Node() int { return int(l >> 1) }

// Neg reports whether the literal is negated.
func (l Lit) Neg() bool { return l&1 != 0 }

// Not returns the negation of the literal.
func (l Lit) Not() Lit { return l ^ 1 }

// NotIf returns the literal, negated when c is set.
func (l Lit) NotIf(c bool) Lit {
	if c {
		return l ^ 1
	}
	return l
}

// Kind is what a node is.
type Kind uint8

// The node kinds.
const (
	Const Kind = iota
	InputNode
	LatchNode
	AndNode
)

// Init is the reset value of a latch.
type Init uint8

// The reset values.
const (
	Init0 Init = iota
	Init1
	InitFree
)

// Input is a primary input, free at every step.
type Input struct {
	Name string
	Node int
}

// Latch is a state bit.
type Latch struct {
	Name string
	Node int
	Next Lit
	Init Init
}

// PropKind says what reaching a property means.
type PropKind uint8

// The property kinds.
const (
	Bad   PropKind = iota // an assertion fails where Lit is true
	Cover                 // a cover point is hit where Lit is true
)

// Prop is a reachability property.
type Prop struct {
	Kind PropKind
	Name string
	Lit  Lit
}

// Named is a literal with a name: an output or a constraint.
type Named struct {
	Name string
	Lit  Lit
}

// Justice is a liveness property: a set of literals that are all true
// infinitely often on a counterexample.
type Justice struct {
	Name string
	Lits []Lit
}

// Tags in node.a of nodes that are not AND nodes. node.b is then the
// index into Inputs or Latches.
const (
	tagConst Lit = 0xffffffff - iota
	tagInput
	tagLatch
	tagMin = tagLatch
)

type node struct{ a, b Lit }

// Graph is an and-inverter graph with latches. The zero Graph is not
// usable; call New. A Graph is not safe for concurrent changes, and is
// safe for concurrent reads.
type Graph struct {
	Inputs      []Input
	Latches     []Latch
	Outputs     []Named
	Props       []Prop
	Constraints []Named
	Justice     []Justice
	Fairness    []Named

	nodes []node
	table []uint32 // open addressing over AND nodes, 0 is empty
	used  int
}

// New returns an empty graph.
func New() *Graph {
	return &Graph{nodes: []node{{tagConst, 0}}}
}

// Clone returns a copy that shares nothing with g.
func (g *Graph) Clone() *Graph {
	h := *g
	h.Inputs = slices.Clone(g.Inputs)
	h.Latches = slices.Clone(g.Latches)
	h.Outputs = slices.Clone(g.Outputs)
	h.Props = slices.Clone(g.Props)
	h.Constraints = slices.Clone(g.Constraints)
	h.Justice = slices.Clone(g.Justice)
	for i, j := range h.Justice {
		h.Justice[i].Lits = slices.Clone(j.Lits)
	}
	h.Fairness = slices.Clone(g.Fairness)
	h.nodes = slices.Clone(g.nodes)
	h.table = slices.Clone(g.table)
	return &h
}

// NumNodes returns the number of nodes, the constant included.
func (g *Graph) NumNodes() int { return len(g.nodes) }

// NumAnds returns the number of AND nodes.
func (g *Graph) NumAnds() int {
	return len(g.nodes) - 1 - len(g.Inputs) - len(g.Latches)
}

// Kind returns the kind of node n.
func (g *Graph) Kind(n int) Kind {
	switch a := g.nodes[n].a; {
	case a < tagMin:
		return AndNode
	case a == tagInput:
		return InputNode
	case a == tagLatch:
		return LatchNode
	}
	return Const
}

// IsAnd reports whether node n is an AND node.
func (g *Graph) IsAnd(n int) bool { return g.nodes[n].a < tagMin }

// Fanins returns the fanins of the AND node n.
func (g *Graph) Fanins(n int) (a, b Lit) {
	return g.nodes[n].a, g.nodes[n].b
}

// Index returns the index of the input or latch node n in Inputs or
// Latches.
func (g *Graph) Index(n int) int { return int(g.nodes[n].b) }

func (g *Graph) push(a, b Lit) int {
	if len(g.nodes) >= MaxNodes {
		panic("aig: too many nodes")
	}
	g.nodes = append(g.nodes, node{a, b})
	return len(g.nodes) - 1
}

// AddInput adds a primary input and returns its literal. The name may
// be empty.
func (g *Graph) AddInput(name string) Lit {
	n := g.push(tagInput, Lit(len(g.Inputs)))
	g.Inputs = append(g.Inputs, Input{Name: name, Node: n})
	return MkLit(n, false)
}

// AddLatch adds a latch that keeps its value (its next state is itself)
// until SetNext, and returns its literal.
func (g *Graph) AddLatch(name string, init Init) Lit {
	n := g.push(tagLatch, Lit(len(g.Latches)))
	l := MkLit(n, false)
	g.Latches = append(g.Latches,
		Latch{Name: name, Node: n, Next: l, Init: init})
	return l
}

// SetNext sets the next state of a latch, given by the literal AddLatch
// returned. It panics when l is not a positive latch literal.
func (g *Graph) SetNext(l, next Lit) {
	if l.Neg() || g.Kind(l.Node()) != LatchNode {
		panic("aig: SetNext of something that is not a latch")
	}
	g.Latches[g.Index(l.Node())].Next = next
}

// AddOutput adds a named output. Outputs take no part in checking.
func (g *Graph) AddOutput(name string, l Lit) {
	g.Outputs = append(g.Outputs, Named{name, l})
}

// AddBad adds an assertion that fails where l is true and returns its
// index in Props.
func (g *Graph) AddBad(name string, l Lit) int {
	g.Props = append(g.Props, Prop{Bad, name, l})
	return len(g.Props) - 1
}

// AddCover adds a cover target and returns its index in Props.
func (g *Graph) AddCover(name string, l Lit) int {
	g.Props = append(g.Props, Prop{Cover, name, l})
	return len(g.Props) - 1
}

// AddConstraint adds an invariant constraint: only traces where l is
// true at every step count.
func (g *Graph) AddConstraint(name string, l Lit) {
	g.Constraints = append(g.Constraints, Named{name, l})
}

// AddJustice adds a justice property and returns its index in Justice.
func (g *Graph) AddJustice(name string, lits ...Lit) int {
	g.Justice = append(g.Justice,
		Justice{name, append([]Lit(nil), lits...)})
	return len(g.Justice) - 1
}

// AddFairness adds a fairness constraint shared by every justice
// property.
func (g *Graph) AddFairness(name string, l Lit) {
	g.Fairness = append(g.Fairness, Named{name, l})
}

func hash2(a, b Lit) uint32 {
	h := (uint64(a)<<32 | uint64(b)) * 0x9e3779b97f4a7c15
	return uint32(h >> 32)
}

// lookup finds the AND node (a, b) with a > b, or 0.
func (g *Graph) lookup(a, b Lit) int {
	if len(g.table) == 0 {
		return 0
	}
	mask := uint32(len(g.table) - 1)
	for i := hash2(a, b) & mask; ; i = (i + 1) & mask {
		n := g.table[i]
		if n == 0 {
			return 0
		}
		if g.nodes[n] == (node{a, b}) {
			return int(n)
		}
	}
}

func (g *Graph) insert(n int) {
	if (g.used+1)*2 > len(g.table) {
		old := g.table
		g.table = make([]uint32, max(64, 2*len(old)))
		for _, m := range old {
			if m != 0 {
				g.place(m)
			}
		}
	}
	g.place(uint32(n))
	g.used++
}

func (g *Graph) place(n uint32) {
	mask := uint32(len(g.table) - 1)
	nd := g.nodes[n]
	i := hash2(nd.a, nd.b) & mask
	for g.table[i] != 0 {
		i = (i + 1) & mask
	}
	g.table[i] = n
}

// rawAnd adds the node (a, b) as it is, without simplification. A
// repeated node is added again and the hash table keeps the first.
func (g *Graph) rawAnd(a, b Lit) Lit {
	if a < b {
		a, b = b, a
	}
	n := g.push(a, b)
	if g.lookup(a, b) == 0 {
		g.insert(n)
	}
	return MkLit(n, false)
}

// And returns the conjunction of a and b, simplified over two levels
// (Brummayer and Biere, "Local two-level And-Inverter Graph
// minimization without blowup", 2006) and hashed.
func (g *Graph) And(a, b Lit) Lit {
	for {
		if a < b {
			a, b = b, a
		}
		switch {
		case b == False || a == b^1:
			return False
		case b == True || a == b:
			return a
		}
		na, nb, r, done := g.twoLevel(a, b)
		if done {
			return r
		}
		if na == a && nb == b || na == b && nb == a {
			break
		}
		a, b = na, nb
	}
	if n := g.lookup(a, b); n != 0 {
		return MkLit(n, false)
	}
	n := g.push(a, b)
	g.insert(n)
	return MkLit(n, false)
}

// twoLevel applies the two-level rules to a & b. It returns either the
// result, with done set, or an equivalent pair: the same one when no
// rule applies. A new pair always replaces an operand by one of its
// fanins, so repeating it ends.
func (g *Graph) twoLevel(a, b Lit) (na, nb, r Lit, done bool) {
	an, bn := g.nodes[a>>1], g.nodes[b>>1]
	aAnd, bAnd := an.a < tagMin, bn.a < tagMin
	if aAnd {
		if x, y, r, done, hit := one(a, an, b); hit {
			return x, y, r, done
		}
	}
	if bAnd {
		if x, y, r, done, hit := one(b, bn, a); hit {
			return x, y, r, done
		}
	}
	if !aAnd || !bAnd {
		return a, b, 0, false
	}
	switch {
	case !a.Neg() && !b.Neg():
		// (p & q) & (r & s): a contradiction, or a shared operand.
		if an.a == bn.a^1 || an.a == bn.b^1 ||
			an.b == bn.a^1 || an.b == bn.b^1 {
			return 0, 0, False, true
		}
		switch {
		case an.a == bn.a || an.b == bn.a:
			return a, bn.b, 0, false
		case an.a == bn.b || an.b == bn.b:
			return a, bn.a, 0, false
		}
	case a.Neg() && b.Neg():
		// !(p & q) & !(p & !q) is !p.
		switch {
		case an.a == bn.a && an.b == bn.b^1,
			an.a == bn.b && an.b == bn.a^1:
			return 0, 0, an.a ^ 1, true
		case an.b == bn.b && an.a == bn.a^1,
			an.b == bn.a && an.a == bn.b^1:
			return 0, 0, an.b ^ 1, true
		}
	case a.Neg():
		return mixed(a, an, b, bn)
	default:
		return mixed(b, bn, a, an)
	}
	return a, b, 0, false
}

// mixed handles n = !(p & q) with m = r & s.
func mixed(n Lit, nn node, m Lit, mn node) (x, y, r Lit, done bool) {
	switch {
	case nn.a == mn.a^1 || nn.a == mn.b^1 ||
		nn.b == mn.a^1 || nn.b == mn.b^1:
		return 0, 0, m, true
	case nn.a == mn.a || nn.a == mn.b:
		return nn.b ^ 1, m, 0, false
	case nn.b == mn.a || nn.b == mn.b:
		return nn.a ^ 1, m, 0, false
	}
	return n, m, 0, false
}

// one applies the rules between the AND node a and any literal b.
func one(a Lit, an node, b Lit) (x, y, r Lit, done, hit bool) {
	if !a.Neg() {
		switch {
		case an.a == b^1 || an.b == b^1:
			return 0, 0, False, true, true
		case an.a == b || an.b == b:
			return 0, 0, a, true, true
		}
		return 0, 0, 0, false, false
	}
	switch {
	case an.a == b^1 || an.b == b^1:
		return 0, 0, b, true, true
	case an.a == b:
		return an.b ^ 1, b, 0, false, true
	case an.b == b:
		return an.a ^ 1, b, 0, false, true
	}
	return 0, 0, 0, false, false
}

// Or returns the disjunction of a and b.
func (g *Graph) Or(a, b Lit) Lit { return g.And(a^1, b^1) ^ 1 }

// Implies returns !a | b.
func (g *Graph) Implies(a, b Lit) Lit { return g.And(a, b^1) ^ 1 }

// Xor returns the exclusive or of a and b.
func (g *Graph) Xor(a, b Lit) Lit {
	neg := (a^b)&1 != 0
	a, b = a&^1, b&^1
	return g.And(g.And(a, b)^1, g.And(a^1, b^1)^1).NotIf(neg)
}

// Eq returns the equivalence of a and b.
func (g *Graph) Eq(a, b Lit) Lit { return g.Xor(a, b) ^ 1 }

// Mux returns t when s is true and e otherwise.
func (g *Graph) Mux(s, t, e Lit) Lit {
	switch {
	case t == e:
		return t
	case t == e^1:
		return g.Xor(s, e)
	}
	return g.Or(g.And(s, t), g.And(s^1, e))
}

// AndN returns the conjunction of the literals as a balanced tree, True
// for none.
func (g *Graph) AndN(ls ...Lit) Lit {
	switch len(ls) {
	case 0:
		return True
	case 1:
		return ls[0]
	}
	m := len(ls) / 2
	return g.And(g.AndN(ls[:m]...), g.AndN(ls[m:]...))
}

// OrN returns the disjunction of the literals, False for none.
func (g *Graph) OrN(ls ...Lit) Lit {
	switch len(ls) {
	case 0:
		return False
	case 1:
		return ls[0]
	}
	m := len(ls) / 2
	return g.Or(g.OrN(ls[:m]...), g.OrN(ls[m:]...))
}
