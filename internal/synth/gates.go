package synth

import (
	"encoding/binary"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// A bit is one bit of a symbolic value: a constant, a bit of a net, or
// a clock edge (edge). Vectors of bits are least significant first,
// like rtl.Sig.
type bit int64

// The constant bits. All nine std_ulogic values are kept apart, so a
// value the design computes from constants is the simulator's; toRTL
// maps them to the five values of the IR.
const (
	b0 bit = iota
	b1
	bX
	bZ
	bDash
	bU
	bW
	bL
	bH
	bConsts
)

// stdBits maps std_ulogic positions (U X 0 1 Z W L H -) to bits.
var stdBits = [9]bit{bU, bX, b0, b1, bZ, bW, bL, bH, bDash}

const netShift = 24

func netBit(n rtl.NetID, i int) bit { return bit(n)<<netShift | bit(i) }

func (b bit) isConst() bool { return b >= 0 && b < bConsts }

// known reports whether b is 0 or 1.
func (b bit) known() bool { return b == b0 || b == b1 }

// dontCare reports whether any hardware value may stand for b.
func (b bit) dontCare() bool {
	return b == bX || b == bDash || b == bU || b == bW
}

func (b bit) isNet() bool  { return b >= 1<<netShift }
func (b bit) isEdge() bool { return b < 0 }

func (b bit) net() (rtl.NetID, int) {
	return rtl.NetID(b >> netShift), int(b & (1<<netShift - 1))
}

func (b bit) rtl() rtl.Bit {
	switch b {
	case b0, bL:
		return rtl.Zero
	case b1, bH:
		return rtl.One
	case bZ:
		return rtl.Z
	case bDash:
		return rtl.Dash
	}
	return rtl.X
}

// An edge is a condition that holds at a clock edge only (LRM's
// "synchronous" conditions): the edge itself and an enable.
type edge struct {
	kind edgeKind
	clk  bit
	en   bit
}

type edgeKind uint8

const (
	edgeRise edgeKind = iota
	edgeFall
	edgeEvent // clk'event: either edge, only useful with a level of clk
	edgeBad   // a use of an edge that is no hardware; en is unused
)

// gate is the definition of a one-bit gate output, for the rewrites
// that look through control logic.
type gate struct {
	op      gateOp
	a, b, s bit
}

type gateOp uint8

const (
	gNot gateOp = iota + 1
	gAnd
	gOr
	gXor
	gMux // s ? a : b
)

type gateKey struct {
	op      gateOp
	a, b, s bit
}

// gates builds the cells of a module. Equal operations on equal bits
// are one cell, constants fold, and one-bit control logic is kept in a
// form implied and assume understand.
type gates struct {
	*rtl.Builder
	memo  map[gateKey]bit
	vec   map[string][]bit
	defs  map[bit]gate
	edges []edge
	// exact keeps each unknown constant in the cells: a proof has to hold
	// for all that it may be, not for what makes the logic smallest.
	exact bool
	// bad is set when a clock edge reaches a cell as data.
	bad  bool
	key  []byte
	roms map[string]rtl.CellID // by width and contents
}

func newGates(b *rtl.Builder) *gates {
	return &gates{Builder: b, memo: map[gateKey]bit{},
		vec: map[string][]bit{}, defs: map[bit]gate{}}
}

func (g *gates) edge(e edge) bit {
	if e.kind != edgeBad && e.en == b0 {
		return b0
	}
	for i, x := range g.edges {
		if x == e {
			return bit(-1 - i)
		}
	}
	g.edges = append(g.edges, e)
	return bit(-len(g.edges))
}

func (g *gates) edgeOf(b bit) edge { return g.edges[-1-b] }

func (g *gates) badEdge() bit { return g.edge(edge{kind: edgeBad}) }

// sig converts bits to an operand.
func (g *gates) sig(bs []bit) rtl.Sig {
	var out rtl.Sig
	for i := 0; i < len(bs); {
		j := i + 1
		b := bs[i]
		if b.isNet() {
			for j < len(bs) && bs[j] == b+bit(j-i) {
				j++
			}
			n, lo := b.net()
			out = append(out, rtl.Chunk{Net: n, Lo: lo, Width: j - i})
			i = j
			continue
		}
		for j < len(bs) && !bs[j].isNet() {
			j++
		}
		c := make([]byte, j-i)
		for k := i; k < j; k++ {
			if bs[k].isEdge() {
				g.bad = true
				c[j-1-k] = 'x'
				continue
			}
			c[j-1-k] = bs[k].rtl().String()[0]
		}
		out = append(out, rtl.Chunk{Width: j - i, Const: rtl.Const(c)})
		i = j
	}
	return out
}

func constOf(bs []bit) rtl.Const {
	c := make([]byte, len(bs))
	for i, b := range bs {
		c[len(bs)-1-i] = b.rtl().String()[0]
	}
	return rtl.Const(c)
}

func netBits(n rtl.NetID, w int) []bit {
	out := make([]bit, w)
	for i := range out {
		out[i] = netBit(n, i)
	}
	return out
}

func constBits(v uint64, w int) []bit {
	out := make([]bit, w)
	for i := range out {
		if i < 64 && v>>i&1 != 0 {
			out[i] = b1
		}
	}
	return out
}

func fill(b bit, w int) []bit {
	out := make([]bit, w)
	for i := range out {
		out[i] = b
	}
	return out
}

func allKnown(bs []bit) bool {
	for _, b := range bs {
		if !b.known() {
			return false
		}
	}
	return true
}

func allConst(bs []bit) bool {
	for _, b := range bs {
		if !b.isConst() {
			return false
		}
	}
	return true
}

func toUint(bs []bit) uint64 {
	var v uint64
	for i, b := range bs {
		if b == b1 && i < 64 {
			v |= 1 << i
		}
	}
	return v
}

// extend returns bs in w bits.
func extend(bs []bit, w int, signed bool) []bit {
	if len(bs) >= w {
		return bs[:w]
	}
	f := b0
	if signed && len(bs) > 0 {
		f = bs[len(bs)-1]
	}
	out := slices.Clone(bs)
	for len(out) < w {
		out = append(out, f)
	}
	return out
}

// unsure reports whether bs has an unknown constant that proofs look at.
// Two cells with one have two unknown values.
func (g *gates) unsure(bs ...bit) bool {
	return g.exact && slices.ContainsFunc(bs, bit.dontCare)
}

// free reports whether the logic may give b the value it likes.
func (g *gates) free(b bit) bool { return !g.exact && b.dontCare() }

// cell adds the cell c with an output of w bits unless there is one
// already. key makes the operands' widths part of the identity.
func (g *gates) cell(c rtl.Cell, w int, ops ...[]bit) []bit {
	g.key = append(g.key[:0], byte(c.Kind), 0)
	k := g.key
	if c.Signed {
		k[1] = 1
	}
	k = binary.AppendUvarint(k, uint64(w))
	own := false
	for _, o := range ops {
		own = own || g.unsure(o...)
		k = binary.AppendUvarint(k, uint64(len(o)))
		for _, b := range o {
			k = binary.AppendVarint(k, int64(b))
		}
	}
	g.key = k
	if y, ok := g.vec[string(k)]; ok && !own {
		return y
	}
	_, n := g.Cell(c, 0, w)
	y := netBits(n, w)
	g.vec[string(k)] = y
	return y
}

func (g *gates) gate1(op gateOp, a, b, s bit) bit {
	k := gateKey{op, a, b, s}
	if y, ok := g.memo[k]; ok && !g.unsure(a, b, s) {
		return y
	}
	one := func(b bit) rtl.Sig { return g.sig([]bit{b}) }
	c := rtl.Cell{A: one(a)}
	switch op {
	case gNot:
		c.Kind = rtl.Not
	case gAnd:
		c.Kind, c.B = rtl.And, one(b)
	case gOr:
		c.Kind, c.B = rtl.Or, one(b)
	case gXor:
		c.Kind, c.B = rtl.Xor, one(b)
	case gMux:
		c = rtl.Cell{Kind: rtl.Mux, A: one(b), B: one(a), S: one(s)}
	}
	_, n := g.Cell(c, 0, 1)
	y := netBit(n, 0)
	g.memo[k] = y
	g.defs[y] = gate{op, a, b, s}
	if op == gNot {
		g.memo[gateKey{gNot, y, 0, 0}] = a
	}
	return y
}

// norm maps the weak and unknown constants to 0, 1 and x.
func norm(b bit) bit {
	switch {
	case b == bL:
		return b0
	case b == bH:
		return b1
	case b.isConst() && b != b1 && b != b0:
		return bX
	}
	return b
}

func (g *gates) not(a bit) bit {
	switch a = norm(a); {
	case a == b0:
		return b1
	case a == b1:
		return b0
	case a == bX:
		return bX
	case a.isEdge():
		return g.badEdge()
	}
	return g.gate1(gNot, a, 0, 0)
}

// isNot reports whether a and b are complements by construction.
func (g *gates) isNot(a, b bit) bool {
	if d := g.defs[a]; d.op == gNot && d.a == b {
		return true
	}
	d := g.defs[b]
	return d.op == gNot && d.a == a
}

func (g *gates) and(a, b bit) bit {
	a, b = norm(a), norm(b)
	switch {
	case a == b0 || b == b0:
		return b0
	case a == b1:
		return b
	case b == b1:
		return a
	case a.isEdge() || b.isEdge():
		return g.andEdge(a, b)
	case a == b:
		return a
	case g.unsure(a, b):
		return g.gate1(gAnd, min(a, b), max(a, b), 0)
	case a == bX || b == bX:
		return bX
	case g.isNot(a, b):
		return b0
	case a > b:
		a, b = b, a
	}
	// x and (x and y), x and not (x and y) are common in nested ifs.
	for range 2 {
		if d := g.defs[b]; d.op == gAnd && (d.a == a || d.b == a) {
			return b
		}
		if d := g.defs[b]; d.op == gOr && (d.a == a || d.b == a) {
			return a
		}
		a, b = b, a
	}
	return g.gate1(gAnd, a, b, 0)
}

func (g *gates) andEdge(a, b bit) bit {
	if !a.isEdge() {
		a, b = b, a
	}
	e := g.edgeOf(a)
	if e.kind == edgeBad {
		return a
	}
	if b.isEdge() {
		f := g.edgeOf(b)
		if f.kind == edgeBad {
			return b
		}
		if f.clk != e.clk {
			return g.badEdge()
		}
		en := g.and(e.en, f.en)
		switch {
		case e.kind == f.kind || f.kind == edgeEvent:
			return g.edge(edge{e.kind, e.clk, en})
		case e.kind == edgeEvent:
			return g.edge(edge{f.kind, e.clk, en})
		}
		return b0
	}
	if e.kind == edgeEvent {
		// The level of the clock may be anywhere in a conjunction.
		rest, hi, lo := g.without(b, e.clk)
		switch {
		case hi && lo:
			return b0
		case hi:
			return g.edge(edge{edgeRise, e.clk, g.and(e.en, rest)})
		case lo:
			return g.edge(edge{edgeFall, e.clk, g.and(e.en, rest)})
		}
	}
	return g.edge(edge{e.kind, e.clk, g.and(e.en, b)})
}

// without splits the conjunction b into its factor clk or not clk and
// the rest.
func (g *gates) without(b, clk bit) (rest bit, hi, lo bool) {
	if b == clk {
		return b1, true, false
	}
	if g.isNot(b, clk) {
		return b1, false, true
	}
	d := g.defs[b]
	if d.op != gAnd {
		return b, false, false
	}
	x, h1, l1 := g.without(d.a, clk)
	y, h2, l2 := g.without(d.b, clk)
	return g.and(x, y), h1 || h2, l1 || l2
}

func (g *gates) or(a, b bit) bit {
	a, b = norm(a), norm(b)
	switch {
	case a == b1 || b == b1:
		return b1
	case a == b0:
		return b
	case b == b0:
		return a
	case a == b:
		return a
	case a.isEdge() || b.isEdge():
		return g.badEdge()
	case g.unsure(a, b):
		return g.gate1(gOr, min(a, b), max(a, b), 0)
	case a == bX || b == bX:
		return bX
	case g.isNot(a, b):
		return b1
	case a > b:
		a, b = b, a
	}
	for range 2 {
		d := g.defs[b]
		if d.op == gOr && (d.a == a || d.b == a) {
			return b
		}
		if d.op == gAnd {
			switch {
			case d.a == a || d.b == a:
				return a
			case g.isNot(d.a, a): // a or (not a and y)
				return g.or(a, d.b)
			case g.isNot(d.b, a):
				return g.or(a, d.a)
			}
		}
		a, b = b, a
	}
	return g.gate1(gOr, a, b, 0)
}

func (g *gates) xor(a, b bit) bit {
	a, b = norm(a), norm(b)
	switch {
	case a.isEdge() || b.isEdge():
		return g.badEdge()
	case a == bX || b == bX:
		return bX
	case a == b0:
		return b
	case b == b0:
		return a
	case a == b1:
		return g.not(b)
	case b == b1:
		return g.not(a)
	case a == b:
		return b0
	case g.isNot(a, b):
		return b1
	case a > b:
		a, b = b, a
	}
	return g.gate1(gXor, a, b, 0)
}

// mux is s ? a : b.
func (g *gates) mux(s, a, b bit) bit {
	s = norm(s)
	if s.isConst() || a == b {
		if s == b1 {
			return a
		}
		return b
	}
	if s.isEdge() || a.isEdge() || b.isEdge() {
		if b == b0 {
			return g.and(s, a)
		}
		return g.badEdge()
	}
	if d := g.defs[s]; d.op == gNot {
		s, a, b = d.a, b, a
	}
	a, b = norm(a), norm(b)
	// Under s, a nested choice on s is decided.
	if d := g.defs[a]; d.op == gMux && d.s == s {
		a = d.a
	}
	if d := g.defs[b]; d.op == gMux && d.s == s {
		b = d.b
	}
	switch {
	case a == b || b == bX && !g.exact:
		return a
	case a == bX && !g.exact:
		return b
	case a == b1:
		return g.or(s, b)
	case a == b0:
		return g.and(g.not(s), b)
	case b == b1:
		return g.or(g.not(s), a)
	case b == b0:
		return g.and(s, a)
	case a == s:
		return g.or(s, b)
	case b == s:
		return g.and(s, a)
	}
	return g.gate1(gMux, a, b, s)
}

// muxv is s ? a : b on vectors of one width; only the bits that differ
// take a cell.
func (g *gates) muxv(s bit, a, b []bit) []bit {
	if s = norm(s); s.isConst() {
		if s == b1 {
			return a
		}
		return b
	}
	if len(a) == 1 {
		return []bit{g.mux(s, a[0], b[0])}
	}
	if d := g.defs[s]; d.op == gNot {
		s, a, b = d.a, b, a
	}
	out := make([]bit, len(a))
	var at []int
	for i := range a {
		x, y := a[i], b[i]
		switch {
		case x == y || g.free(y) && !x.isEdge():
			out[i] = x
		case g.free(x):
			out[i] = y
		case x.isEdge() || y.isEdge():
			out[i] = g.mux(s, x, y)
		default:
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return out
	}
	if len(at) == 1 {
		out[at[0]] = g.mux(s, a[at[0]], b[at[0]])
		return out
	}
	x, y := make([]bit, len(at)), make([]bit, len(at))
	for j, i := range at {
		x[j], y[j] = a[i], b[i]
	}
	r := g.cell(rtl.Cell{Kind: rtl.Mux, A: g.sig(y), B: g.sig(x),
		S: g.sig([]bit{s})}, len(at), y, x, []bit{s})
	for j, i := range at {
		out[i] = r[j]
	}
	return out
}

// pmuxv is the case whose condition holds, or def. At most one
// condition holds.
func (g *gates) pmuxv(def []bit, conds []bit, cases [][]bit) []bit {
	var cs []bit
	var vs [][]bit
next:
	for i, c := range conds {
		if c = norm(c); c == b0 || c == bX || slices.Equal(cases[i], def) {
			continue
		}
		if c == b1 {
			return cases[i]
		}
		for j := range vs {
			if slices.Equal(vs[j], cases[i]) {
				cs[j] = g.or(cs[j], c)
				continue next
			}
		}
		cs, vs = append(cs, c), append(vs, cases[i])
	}
	if len(cs) < 3 || len(def) == 1 {
		out := def
		for i, c := range slices.Backward(cs) {
			out = g.muxv(c, vs[i], out)
		}
		return out
	}
	out := make([]bit, len(def))
	var at []int
	for i := range def {
		same, x := true, def[i]
		for _, v := range vs {
			switch {
			case v[i] == x || g.free(v[i]):
			case g.free(x):
				x = v[i]
			default:
				same = false
			}
		}
		if same {
			out[i] = x
		} else {
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return out
	}
	pick := func(v []bit) []bit {
		o := make([]bit, len(at))
		for j, i := range at {
			o[j] = v[i]
		}
		return o
	}
	d := pick(def)
	var flat []bit
	for _, v := range vs {
		flat = append(flat, pick(v)...)
	}
	r := g.cell(rtl.Cell{Kind: rtl.Pmux, A: g.sig(d), B: g.sig(flat),
		S: g.sig(cs)}, len(at), d, flat, cs)
	for j, i := range at {
		out[i] = r[j]
	}
	return out
}

// pmux is pmuxv on one bit of control logic.
func (g *gates) pmux(def bit, conds, cases []bit) bit {
	// Conditions of equal cases are joined first, so that covering all
	// of them gives a constant.
	var cs, vs []bit
next:
	for i, c := range conds {
		if cases[i] == def {
			continue
		}
		for j := range vs {
			if vs[j] == cases[i] {
				cs[j] = g.or(cs[j], c)
				continue next
			}
		}
		cs, vs = append(cs, c), append(vs, cases[i])
	}
	out := def
	for i, c := range slices.Backward(cs) {
		out = g.mux(c, vs[i], out)
	}
	return out
}

// bitwise applies a two-operand gate to vectors.
func (g *gates) bitwise(k rtl.Kind, a, b []bit) []bit {
	one := func(x, y bit) bit {
		switch k {
		case rtl.And:
			return g.and(x, y)
		case rtl.Or:
			return g.or(x, y)
		case rtl.Xnor:
			return g.not(g.xor(x, y))
		}
		return g.xor(x, y)
	}
	// Bits with a constant operand need no gate but at most a not.
	out := make([]bit, len(a))
	var at []int
	for i := range a {
		x, y := norm(a[i]), norm(b[i])
		if x.isConst() || y.isConst() || x == y || len(a) == 1 {
			out[i] = one(x, y)
		} else {
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return out
	}
	x, y := make([]bit, len(at)), make([]bit, len(at))
	for j, i := range at {
		x[j], y[j] = a[i], b[i]
	}
	r := g.cell(rtl.Cell{Kind: k, A: g.sig(x), B: g.sig(y)}, len(at), x, y)
	for j, i := range at {
		out[i] = r[j]
	}
	return out
}

func (g *gates) notv(a []bit) []bit {
	if len(a) == 1 {
		return []bit{g.not(a[0])}
	}
	out := make([]bit, len(a))
	var x []bit
	for i, b := range a {
		if b.isNet() {
			x = append(x, b)
		} else {
			out[i] = g.not(b)
		}
	}
	if len(x) == 0 {
		return out
	}
	r := g.cell(rtl.Cell{Kind: rtl.Not, A: g.sig(x)}, len(x), x)
	j := 0
	for i, b := range a {
		if b.isNet() {
			out[i] = r[j]
			j++
		}
	}
	return out
}

// reduce is the and, or or xor of all bits of a.
func (g *gates) reduce(k rtl.Kind, a []bit) bit {
	var x []bit
	inv := false
	for _, b := range a {
		b = norm(b)
		switch {
		case k == rtl.ReduceAnd && b == b0:
			return b0
		case k == rtl.ReduceOr && b == b1:
			return b1
		case b == b0, k == rtl.ReduceAnd && b == b1:
		case b == b1:
			inv = !inv
		default:
			x = append(x, b)
		}
	}
	var y bit
	switch {
	case len(x) == 0:
		y = b0
		if k == rtl.ReduceAnd {
			y = b1
		}
	case len(x) == 1:
		y = x[0]
	case len(x) == 2 && k == rtl.ReduceAnd:
		y = g.and(x[0], x[1])
	case len(x) == 2 && k == rtl.ReduceOr:
		y = g.or(x[0], x[1])
	case len(x) == 2:
		y = g.xor(x[0], x[1])
	case slices.Contains(x, bX) && (!g.exact || k == rtl.ReduceXor):
		y = bX
	default:
		y = g.cell(rtl.Cell{Kind: k, A: g.sig(x)}, 1, x)[0]
	}
	if inv {
		return g.not(y)
	}
	return y
}

// eq compares vectors of one width.
func (g *gates) eq(a, b []bit) bit {
	var x, y []bit
	diff := false
	for i := range a {
		p, q := norm(a[i]), norm(b[i])
		switch {
		case p == q && p != bX:
		case p.known() && q.known(), g.isNot(p, q):
			diff = true
		default:
			x, y = append(x, p), append(y, q)
		}
	}
	switch {
	case diff:
		return b0
	case len(x) == 0:
		return b1
	case len(x) == 1:
		return g.not(g.xor(x[0], y[0]))
	}
	if allConst(x) { // constants second: one form of each comparison
		x, y = y, x
	}
	return g.cell(rtl.Cell{Kind: rtl.Eq, A: g.sig(x), B: g.sig(y)},
		1, x, y)[0]
}

// less is a < b, or a <= b if orEq.
func (g *gates) less(a, b []bit, signed, orEq bool) bit {
	if allKnown(a) && allKnown(b) && len(a) <= 64 {
		x, y := toUint(a), toUint(b)
		if signed {
			flip := uint64(1) << (len(a) - 1)
			x, y = x^flip, y^flip
		}
		if x < y || orEq && x == y {
			return b1
		}
		return b0
	}
	if slices.Equal(a, b) && !slices.Contains(a, bX) {
		if orEq {
			return b1
		}
		return b0
	}
	if !signed && allKnown(b) && !slices.Contains(b, b1) {
		if !orEq {
			return b0 // a < 0
		}
		return g.eq(a, b)
	}
	k := rtl.Lt
	if orEq {
		k = rtl.Le
	}
	return g.cell(rtl.Cell{Kind: k, A: g.sig(a), B: g.sig(b),
		Signed: signed}, 1, a, b)[0]
}

// add is a + b, or a - b if sub, in the operands' common width.
func (g *gates) add(a, b []bit, sub bool) []bit {
	if !sub && allConst(a) {
		a, b = b, a
	}
	if allKnown(a) && allKnown(b) && len(a) <= 64 {
		if sub {
			return constBits(toUint(a)-toUint(b), len(a))
		}
		return constBits(toUint(a)+toUint(b), len(a))
	}
	// The low bits where b is 0 pass through.
	n := 0
	for n < len(b) && b[n] == b0 {
		n++
	}
	if n == len(b) {
		return a
	}
	k := rtl.Add
	if sub {
		k = rtl.Sub
	}
	x, y := a[n:], b[n:]
	r := g.cell(rtl.Cell{Kind: k, A: g.sig(x), B: g.sig(y)}, len(x), x, y)
	return append(slices.Clone(a[:n]), r...)
}

func (g *gates) mul(w int, a, b []bit, signed bool) []bit {
	if allConst(a) {
		a, b = b, a
	}
	if allKnown(b) {
		ones, at := 0, 0
		for i, x := range b {
			if x == b1 {
				ones++
				at = i
			}
		}
		neg := signed && len(b) > 0 && b[len(b)-1] == b1
		if ones == 0 {
			return fill(b0, w)
		}
		if ones == 1 && !neg { // a power of two
			e := extend(a, max(w-at, 0), signed)
			return append(fill(b0, min(at, w)), e...)
		}
		if allKnown(a) && w <= 64 {
			x := toUint(extend(a, 64, signed))
			y := toUint(extend(b, 64, signed))
			return constBits(x*y, w)
		}
	}
	return g.cell(rtl.Cell{Kind: rtl.Mul, A: g.sig(a), B: g.sig(b),
		Signed: signed}, w, a, b)
}

// div is one of Div, Mod and ModFloor on operands of one width.
func (g *gates) div(k rtl.Kind, a, b []bit, signed bool) []bit {
	if allKnown(b) && (!signed || b[len(b)-1] == b0) {
		ones, at := 0, 0
		for i, x := range b {
			if x == b1 {
				ones++
				at = i
			}
		}
		if ones == 1 && (!signed || k == rtl.ModFloor) {
			if k == rtl.Div {
				return extend(slices.Clone(a[at:]), len(a), false)
			}
			return extend(slices.Clone(a[:at]), len(a), false)
		}
	}
	return g.cell(rtl.Cell{Kind: k, A: g.sig(a), B: g.sig(b),
		Signed: signed}, len(a), a, b)
}

// shift is a shifted by the unsigned amount by. Kinds: Shl, Shr, Sshr.
func (g *gates) shift(k rtl.Kind, a, by []bit) []bit {
	f := b0
	if k == rtl.Sshr {
		f = a[len(a)-1]
	}
	if allKnown(by) {
		n := len(a)
		if v := toUint(by); v < uint64(n) {
			n = int(v)
		}
		if k == rtl.Shl {
			return append(fill(b0, n), a[:len(a)-n]...)
		}
		return append(slices.Clone(a[n:]), fill(f, n)...)
	}
	return g.cell(rtl.Cell{Kind: k, A: g.sig(a), B: g.sig(by)}, len(a),
		a, by)
}

// bmux reads word s of a, of w bits; words outside a are x.
func (g *gates) bmux(w int, a, s []bit) []bit {
	for len(s) > 0 && s[len(s)-1] == b0 {
		s = s[:len(s)-1]
	}
	if len(a) < w {
		return fill(bX, w)
	}
	if len(s) == 0 {
		return a[:w]
	}
	if allKnown(s) {
		v := toUint(s)
		if v >= uint64(len(a)/w) {
			return fill(bX, w)
		}
		return a[int(v)*w : (int(v)+1)*w]
	}
	n := len(a) / w
	for len(s) > 1 && 1<<(len(s)-1) >= n {
		s = s[:len(s)-1] // the rest is out of range
	}
	if len(s) == 1 {
		hi := fill(bX, w)
		if g.exact {
			hi = a[:w] // no word: a runtime error in VHDL
		}
		if n > 1 {
			hi = a[w : 2*w]
		}
		return g.muxv(s[0], hi, a[:w])
	}
	// Bits that are the same in every word need no mux.
	out := make([]bit, w)
	var at []int
	for i := range w {
		x, same := a[i], true
		for j := 1; j < n; j++ {
			switch y := a[j*w+i]; {
			case y == x || g.free(y):
			case g.free(x):
				x = y
			default:
				same = false
			}
		}
		if same {
			out[i] = x
		} else {
			at = append(at, i)
		}
	}
	if len(at) == 0 {
		return out
	}
	full := make([]bit, 0, len(at)<<len(s))
	for j := range 1 << len(s) {
		for _, i := range at {
			if j < n {
				full = append(full, a[j*w+i])
			} else {
				full = append(full, bX)
			}
		}
	}
	r := g.cell(rtl.Cell{Kind: rtl.Bmux, A: g.sig(full), S: g.sig(s)},
		len(at), full, s)
	for j, i := range at {
		out[i] = r[j]
	}
	return out
}

// shiftx is a[by+w-1:by].
func (g *gates) shiftx(w int, a, by []bit) []bit {
	return g.cell(rtl.Cell{Kind: rtl.Shiftx, A: g.sig(a), B: g.sig(by)},
		w, a, by)
}

// assume rewrites the control bit x for the case that z is v: values
// for the other case do not matter to the caller.
func (g *gates) assume(x, z bit, v bool) bit {
	as := map[bit]bit{}
	g.fact(as, z, v)
	return g.subst(x, as, map[bit]bit{}, new(int))
}

// fact records what follows from z being v.
func (g *gates) fact(as map[bit]bit, z bit, v bool) {
	if !z.isNet() {
		return
	}
	c := b0
	if v {
		c = b1
	}
	if _, ok := as[z]; ok {
		return
	}
	as[z] = c
	switch d := g.defs[z]; {
	case d.op == gNot:
		g.fact(as, d.a, !v)
	case d.op == gAnd && v, d.op == gOr && !v:
		g.fact(as, d.a, v)
		g.fact(as, d.b, v)
	}
}

const substLimit = 4096

func (g *gates) subst(x bit, as, done map[bit]bit, n *int) bit {
	if c, ok := as[x]; ok {
		return c
	}
	d := g.defs[x]
	if d.op == 0 || *n > substLimit {
		return x
	}
	if y, ok := done[x]; ok {
		return y
	}
	*n++
	var y bit
	a := g.subst(d.a, as, done, n)
	switch d.op {
	case gNot:
		y = g.not(a)
	case gAnd:
		y = g.and(a, g.subst(d.b, as, done, n))
	case gOr:
		y = g.or(a, g.subst(d.b, as, done, n))
	case gXor:
		y = g.xor(a, g.subst(d.b, as, done, n))
	case gMux:
		y = g.mux(g.subst(d.s, as, done, n), a, g.subst(d.b, as, done, n))
	}
	done[x] = y
	return y
}

// never reports whether a and b are never both 1, as far as the
// structure of the control logic shows it.
func (g *gates) never(a, b bit) bool {
	return g.and(a, b) == b0 || g.assume(a, b, true) == b0 ||
		g.assume(b, a, true) == b0
}

// rom reads word s of the constant table a, words of w bits. Reads of
// one table share a memory.
func (g *gates) rom(w int, a, s []bit) []bit {
	n := len(a) / w
	key := append(binary.AppendUvarint(nil, uint64(w)),
		constOf(a)...)
	id, ok := g.roms[string(key)]
	if !ok {
		m := rtl.Memory{Depth: n, Width: w, InitFrom: rtl.InitDecl}
		for i := range n {
			m.Init = append(m.Init, rtl.Word{Addr: i,
				Data: constOf(a[i*w : (i+1)*w])})
		}
		id = g.Memory("$rom$"+g.Hint, m)
		if g.roms == nil {
			g.roms = map[string]rtl.CellID{}
		}
		g.roms[string(key)] = id
	}
	m := g.M.Cell(id).Mem
	addr := g.sig(s)
	for _, r := range m.Reads {
		if r.Addr.Same(addr) {
			return netBits(r.Data, w)
		}
	}
	y := g.Net(g.M.Cell(id).Name+"_y", w)
	m.Reads = append(m.Reads, rtl.ReadPort{Addr: addr, Data: y,
		Srcs: slices.Clone(g.Srcs)})
	return netBits(y, w)
}
