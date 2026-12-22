package techmap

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

// try returns how many nodes a form would add to the new graph, or a
// number above most.
func (r *rewriter) try(f *form, at *[16]lit, most int) int {
	add := 0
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
			return add
		}
		at[i+5] = x
	}
	return add
}

func (r *rewriter) make(f *form, at *[16]lit) lit {
	for i, s := range f.step {
		at[i+5] = r.h.and(at[s[0]>>1]^s[0]&1, at[s[1]>>1]^s[1]&1)
	}
	return at[f.out>>1] ^ f.out&1
}

// rewrite returns a smaller graph and the map from old to new literals.
// With zero it also makes changes that gain nothing at once: they often
// let a later pass gain.
func rewrite(g *graph, roots []lit, lib *library, zero bool) (
	*graph, []lit,
) {
	on := g.live(roots)
	r := rewriter{g: g, lib: lib, ref: g.refs(roots, on)}
	r.h, r.m = g.restart()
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
		var best *form
		var bestAt [16]lit
		gain := 0
		if !zero {
			gain = 1
		}
		cs := cuts[i]
		for k := range cs[:len(cs)-1] {
			c := &cs[k]
			if c.n < 3 && c.n > 0 && !zero {
				// Local simplification did those.
				if c.n == 2 && r.lib.costOf(c.t) <= 1 {
					continue
				}
			}
			r.stamp++
			saved := r.release(uint32(i), c)
			at := [16]lit{lit0, none, none, none, none}
			for j, l := range c.leaves() {
				at[j+1] = r.m[l]
			}
			fs := r.lib.of(c.t)
			for j := range fs {
				t := at
				add := r.try(&fs[j], &t, saved-gain)
				if saved-add >= gain && (saved-add > gain ||
					best == nil) {
					best, bestAt, gain = &fs[j], at, saved-add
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
// late ones near the root. arr gives the arrival of the inputs and
// carries, in and levels.
func balance(g *graph, roots []lit) (*graph, []lit) {
	on := g.live(roots)
	ref := g.refs(roots, on)
	h, m := g.restart()
	level := make([]int32, 0, len(g.n))
	lv := func(l lit) int32 {
		for int(l>>1) >= len(level) {
			k := uint32(len(level))
			n, v := &h.n[k], int32(0)
			switch n.kind {
			case kAnd:
				v = 1 + max(level[n.a>>1], level[n.b>>1])
			case kCarry:
				v = max(level[n.a>>1], level[n.b>>1], level[n.c>>1])
			}
			level = append(level, v)
		}
		return level[l>>1]
	}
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
