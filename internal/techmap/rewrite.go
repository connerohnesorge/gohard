package techmap

import "slices"

// refs counts how often the live nodes and the roots use each node.
func (g *graph) refs(roots []lit, on []bool) []int32 {
	r := make([]int32, len(g.n))
	for i := range g.n {
		if n := &g.n[i]; on[i] && n.kind >= kAnd {
			r[n.a>>1]++
			r[n.b>>1]++
			if n.kind == kCarry {
				r[n.c>>1]++
			}
		}
	}
	for _, l := range roots {
		r[l>>1]++
	}
	return r
}

// A rewriter replaces small pieces of a graph by smaller ones with the
// same function, as in Mishchenko, Chatterjee and Brayton, "DAG-aware
// AIG rewriting" (DAC 2006). It builds a new graph node by node.
type rewriter struct {
	g, h  *graph
	m     []lit // old node to new literal
	ref   []int32
	lib   *library
	gone  []uint32 // stamp per new node: it goes away if this one does
	stamp uint32
	cone  []uint32
	when  *clocked // of the new graph
	req   []int32  // of the old one
}

// clocked knows when the nodes of a growing graph are stable. Before
// mapping an and node counts as a part of a LUT.
type clocked struct {
	g   *graph
	d   delays
	and int32
	arr []int32
}

func newClocked(g *graph, d delays) *clocked {
	return &clocked{g: g, d: d, and: d.lut * 2 / 5}
}

func (c *clocked) at(l lit) int32 {
	for int(l>>1) >= len(c.arr) {
		n, t := &c.g.n[len(c.arr)], int32(0)
		switch n.kind {
		case kAnd:
			t = c.and + max(c.arr[n.a>>1], c.arr[n.b>>1])
		case kCarry:
			t = max(c.arr[n.a>>1]+c.d.carryIn,
				c.arr[n.b>>1]+c.d.carryIn, c.arr[n.c>>1]+c.d.carry)
		}
		c.arr = append(c.arr, t)
	}
	return c.arr[l>>1]
}

// required returns when each node must be stable for the last root to
// come no later than now.
func (g *graph) required(roots []lit, on []bool, d delays) []int32 {
	c := newClocked(g, d)
	last := int32(0)
	for _, r := range roots {
		last = max(last, c.at(r))
	}
	req := make([]int32, len(g.n))
	for i := range req {
		req[i] = last
	}
	for i := len(g.n) - 1; i > 0; i-- {
		n := &g.n[i]
		if !on[i] || n.kind < kAnd {
			continue
		}
		t := req[i]
		lower := func(l lit, d int32) {
			req[l>>1] = min(req[l>>1], t-d)
		}
		if n.kind == kCarry {
			lower(n.a, d.carryIn)
			lower(n.b, d.carryIn)
			lower(n.c, d.carry)
		} else {
			lower(n.a, c.and)
			lower(n.b, c.and)
		}
	}
	return req
}

// release takes away the use of the inputs of old node i and marks what
// nothing else uses, down to the leaves of the cut. It returns how many
// and nodes that are, with i.
func (r *rewriter) release(i uint32, c *cut) int {
	n := &r.g.n[i]
	r.cone = append(r.cone, i)
	if x := r.m[i]; x != none {
		r.mark(x.node())
	}
	k := 1
	for _, x := range [2]uint32{n.a.node(), n.b.node()} {
		if r.ref[x]--; r.ref[x] == 0 && r.g.n[x].kind == kAnd &&
			!c.has(x) {
			k += r.release(x, c)
		}
	}
	return k
}

func (r *rewriter) mark(n uint32) {
	for int(n) >= len(r.gone) {
		r.gone = append(r.gone, make([]uint32, len(r.gone)+64)...)
	}
	r.gone[n] = r.stamp
}

func (r *rewriter) restore() {
	for _, i := range r.cone {
		n := &r.g.n[i]
		r.ref[n.a>>1]++
		r.ref[n.b>>1]++
	}
	r.cone = r.cone[:0]
}

func (c *cut) has(n uint32) bool {
	for _, l := range c.leaves() {
		if l == n {
			return true
		}
	}
	return false
}

// reads reports whether a leaf of the cut is a node of kind k.
func (g *graph) reads(c *cut, k nodeKind) bool {
	return slices.ContainsFunc(c.leaves(), func(l uint32) bool {
		return g.n[l].kind == k
	})
}

// try returns how many nodes a form would add to the new graph, or a
// number above most, also if the result would come after the time last.
func (r *rewriter) try(f *form, at *[16]lit, most int, last int32) (
	int, int32,
) {
	add := 0
	if len(f.step)+5 > len(at) {
		return most + 1, 0
	}
	var t [16]int32
	for i := range 5 {
		if at[i] != none {
			t[i] = r.when.at(at[i])
		}
	}
	for i, s := range f.step {
		a, b := at[s[0]>>1], at[s[1]>>1]
		x := none
		if a != none && b != none {
			a, b = a^s[0]&1, b^s[1]&1
			if x = r.h.trivial(a, b); x == none {
				if a > b {
					a, b = b, a
				}
				x = r.h.find(kAnd, a, b, 0, false)
				if x == none || int(x.node()) < len(r.gone) &&
					r.gone[x.node()] == r.stamp {
					add++
				}
			}
		} else {
			add++
		}
		if add > most {
			return add, 0
		}
		at[i+5] = x
		if x != none {
			t[i+5] = r.when.at(x)
		} else {
			t[i+5] = r.when.and + max(t[s[0]>>1], t[s[1]>>1])
		}
	}
	if t[f.out>>1] > last {
		return most + 1, 0
	}
	return add, t[f.out>>1]
}

func (r *rewriter) make(f *form, at *[16]lit) lit {
	for i, s := range f.step {
		at[i+5] = r.h.and(at[s[0]>>1]^s[0]&1, at[s[1]>>1]^s[1]&1)
	}
	return at[f.out>>1] ^ f.out&1
}

// lateCost is how many nodes more a node on the longest path may cost if
// it comes earlier. For neorv32_cpu it makes the netlist two levels
// flatter for 2% more LUTs. A node that reads a carry is not worth it: as
// the sum of its inputs it shares a logic cell with the next carry, and
// in pieces it takes the carry out of its chain, which costs more time
// than it saves.
const lateCost = 3

// rewrite returns a smaller graph and the map from old to new literals.
// With zero it also makes changes that gain nothing at once: they often
// let a later pass gain. No path gets longer than the longest is.
func rewrite(g *graph, roots []lit, lib *library, d delays, zero bool) (
	*graph, []lit,
) {
	on := g.live(roots)
	r := rewriter{g: g, lib: lib, ref: g.refs(roots, on)}
	r.h, r.m = g.restart()
	r.when, r.req = newClocked(r.h, d), g.required(roots, on, d)
	cuts := smallCuts(g, on, 9)
	for i := range g.n {
		n := &g.n[i]
		if !on[i] || n.kind < kAnd {
			continue
		}
		if n.kind == kCarry || r.ref[i] == 0 {
			// Not used any more: a copy costs nothing if it stays so.
			r.m[i] = g.copyNode(r.h, r.m, i)
			continue
		}
		r.m[i] = g.copyNode(r.h, r.m, i)
		if !g.isAnd(mk(uint32(i))) || len(cuts[i]) < 2 {
			continue
		}
		last := max(r.req[i], r.when.at(r.m[i]))
		var best *form
		var bestAt [16]lit
		gain := 0
		if !zero {
			gain = 1
		}
		// A node that is late may cost more if it comes earlier.
		when := r.when.at(r.m[i])
		late := when >= r.req[i]-r.when.and/2
		cs := cuts[i]
		for k := range cs[:len(cs)-1] {
			c := &cs[k]
			if c.n < 3 && c.n > 0 && !zero {
				// Local simplification did those.
				if c.n == 2 && r.lib.costOf(c.t) <= 1 {
					continue
				}
			}
			late := late && !g.reads(c, kCarry)
			r.stamp++
			saved := r.release(uint32(i), c)
			at := [16]lit{lit0, none, none, none, none}
			for j, l := range c.leaves() {
				at[j+1] = r.m[l]
			}
			fs := r.lib.of(c.t)
			for j := range fs {
				t := at
				least := gain
				if late {
					least = min(gain, -lateCost)
				}
				add, w := r.try(&fs[j], &t, saved-least, last)
				g := saved - add
				if g < least {
					continue
				}
				better := g > gain || g == gain && (best == nil || w < when)
				if late {
					better = w < when || w == when && better
				}
				if better {
					best, bestAt, gain, when = &fs[j], at, g, w
				}
			}
			r.restore()
		}
		if best == nil {
			continue
		}
		r.h.org = n.org
		x := r.make(best, &bestAt)
		if x == r.m[i] {
			continue
		}
		r.m[i] = x
	}
	return r.h, r.m
}

// balance rebuilds every tree of ands with the early inputs deep and the
// late ones near the root. An and node counts as a part of a LUT.
func balance(g *graph, roots []lit, d delays) (*graph, []lit) {
	on := g.live(roots)
	ref := g.refs(roots, on)
	h, m := g.restart()
	lv := newClocked(h, d).at
	// inner nodes are part of the tree of the one that reads them.
	inner := make([]bool, len(g.n))
	for i := range g.n {
		if n := &g.n[i]; on[i] && n.kind == kAnd {
			for _, l := range [2]lit{n.a, n.b} {
				if !l.neg() && ref[l>>1] == 1 && g.isAnd(l) {
					inner[l>>1] = true
				}
			}
		}
	}
	for _, l := range roots {
		inner[l>>1] = false
	}
	var in, stack []lit
	for i := range g.n {
		n := &g.n[i]
		if !on[i] || n.kind < kAnd || inner[i] {
			continue
		}
		if n.kind == kCarry {
			m[i] = g.copyNode(h, m, i)
			continue
		}
		in, stack = in[:0], append(stack[:0], n.b, n.a)
		for len(stack) > 0 {
			l := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !l.neg() && inner[l>>1] {
				stack = append(stack, g.n[l>>1].b, g.n[l>>1].a)
				continue
			}
			in = append(in, l.onto(m))
		}
		h.org = n.org
		for len(in) > 1 {
			// Join the two earliest; of equal ones prefer a pair that
			// exists already.
			x, y := 0, 1
			if lv(in[1]) < lv(in[0]) {
				x, y = 1, 0
			}
			for k := 2; k < len(in); k++ {
				if v := lv(in[k]); v < lv(in[x]) {
					x, y = k, x
				} else if v < lv(in[y]) {
					y = k
				}
			}
			a := in[x]
			for k := range in {
				if k == x || lv(in[k]) != lv(in[y]) {
					continue
				}
				p, q := min(a, in[k]), max(a, in[k])
				if h.find(kAnd, p, q, 0, false) != none {
					y = k
					break
				}
			}
			p := h.and(a, in[y])
			lo, hi := min(x, y), max(x, y)
			in[lo] = p
			in = append(in[:hi], in[hi+1:]...)
		}
		m[i] = in[0]
	}
	return h, m
}
