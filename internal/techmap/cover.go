package techmap

import (
	"cmp"
	"slices"
)

// delays are the times the cover is made for, in picoseconds. They hold
// an average connection; estimate computes better ones afterwards.
type delays struct {
	lut      int32 // from any net through a connection and a LUT
	carryIn  int32 // from any net to a carry output
	carry    int32 // from one carry output to the next
	carryOut int32 // from a carry output through the LUT beside it
}

// A cover chooses a cut for every node that becomes a net.
type cover struct {
	g     *graph
	roots []lit
	d     delays
	on    []bool
	cuts  [][]cut
	best  []uint8 // the chosen cut of an and node
	ref   []int32 // uses of the net of the node
	arr   []int32 // when the net of the node is stable
	req   []int32
	est   []int64 // estimated uses, by 256
	flow  []int64 // area flow, by 1024
}

const (
	flowUnit = 1024
	never    = 1 << 30
)

// newCover prepares the choice of LUTs for g. arr gives the arrival of
// the inputs, nil for 0.
func newCover(g *graph, roots []lit, d delays, arr []int32, most int) *cover {
	c := &cover{g: g, roots: roots, d: d, on: g.live(roots)}
	n := len(g.n)
	c.cuts = smallCuts(g, c.on, most)
	c.best = make([]uint8, n)
	c.ref, c.arr, c.req = make([]int32, n), make([]int32, n), make([]int32, n)
	c.est, c.flow = make([]int64, n), make([]int64, n)
	copy(c.arr, arr)
	next := g.chains(c.on)
	for i := range c.cuts {
		for k := range c.cuts[i] {
			c.cuts[i][k].apart = g.apart(&c.cuts[i][k], next)
		}
	}
	for i, x := range g.refs(roots, c.on) {
		c.est[i] = int64(max(x, 1)) * 256
	}
	return c
}

// from is the arrival at the output of a LUT that leaf l gives.
func (c *cover) from(l uint32) int32 {
	if c.g.n[l].kind == kCarry {
		return c.arr[l] + c.d.carryOut
	}
	return c.arr[l] + c.d.lut
}

func (c *cover) cutArrival(k *cut) int32 {
	t := int32(0)
	for _, l := range k.leaves() {
		t = max(t, c.from(l))
	}
	return t
}

func (c *cover) carryArrival(n *node) int32 {
	t := max(c.arr[n.a>>1], c.arr[n.b>>1]) + c.d.carryIn
	if n.c.constant() {
		return t
	}
	if c.g.n[n.c>>1].kind == kCarry {
		return max(t, c.arr[n.c>>1]+c.d.carry)
	}
	return max(t, c.arr[n.c>>1]+c.d.carryIn+c.d.carry)
}

// chains returns for every carry node the one that goes on from it, 0 if
// there is none.
func (g *graph) chains(on []bool) []uint32 {
	next := make([]uint32, len(g.n))
	for i := range g.n {
		if on[i] && g.n[i].kind == kCarry {
			next[g.n[i].c>>1] = uint32(i)
		}
	}
	return next
}

// apart reports whether a LUT with this cut reads a carry without
// reading what the next cell of the chain reads. The carry then has to
// leave the chain, which takes one more logic cell, and that of the next
// carry stays half empty.
func (g *graph) apart(k *cut, next []uint32) bool {
	for _, l := range k.leaves() {
		if g.n[l].kind == kCarry && next[l] != 0 {
			return !g.fits(k, next[l])
		}
	}
	return false
}

// fits reports whether a LUT with this cut can share a logic cell with
// the carry node i: its pins I1 to I3 are the inputs of the carry.
func (g *graph) fits(k *cut, i uint32) bool {
	n := &g.n[i]
	free := int(k.n) - 1
	for _, l := range [2]lit{n.a, n.b} {
		if l.constant() {
			continue
		}
		if !k.has(l.node()) {
			return false
		}
		free--
	}
	return free <= 1 && k.has(n.c.node())
}

// cost is what the LUT itself takes, in flow units.
func (c *cut) cost() int64 {
	if c.apart {
		return 3 * flowUnit
	}
	return flowUnit
}

func (c *cover) cutFlow(k *cut) int64 {
	f := k.cost()
	for _, l := range k.leaves() {
		f += c.flow[l]
	}
	return f
}

// choices returns the cuts of node i that a LUT can implement.
func (c *cover) choices(i int) []cut {
	cs := c.cuts[i]
	return cs[:len(cs)-1]
}

// forward chooses a cut for every node, by delay first or else by area
// flow within the required times.
func (c *cover) forward(delay bool) {
	for i := range c.g.n {
		n := &c.g.n[i]
		if !c.on[i] {
			continue
		}
		switch n.kind {
		case kCarry:
			c.arr[i] = c.carryArrival(n)
			f := c.flow[n.a>>1] + c.flow[n.b>>1] + c.flow[n.c>>1]
			c.flow[i] = f * 256 / c.est[i]
		case kAnd:
			bt, bf := int32(never), int64(1)<<60
			for k := range c.choices(i) {
				x := &c.cuts[i][k]
				t, f := c.cutArrival(x), c.cutFlow(x)
				better := f < bf || f == bf && t < bt
				if delay {
					better = t < bt || t == bt && f < bf
				} else if t > c.req[i] || bt > c.req[i] {
					better = t < bt
				}
				if better {
					bt, bf, c.best[i] = t, f, uint8(k)
				}
			}
			c.arr[i], c.flow[i] = bt, bf*256/c.est[i]
		}
	}
}

// use adds (or takes away) one use of the net of node i and returns the
// LUTs that this adds (or frees).
func (c *cover) use(i uint32, add int32) int64 {
	n := &c.g.n[i]
	if add < 0 {
		c.ref[i]--
	}
	first := c.ref[i] == 0
	if add > 0 {
		c.ref[i]++
	}
	if !first || n.kind < kAnd {
		return 0
	}
	if n.kind == kCarry {
		return c.use(n.a.node(), add) + c.use(n.b.node(), add) +
			c.use(n.c.node(), add)
	}
	return c.useCut(&c.cuts[i][c.best[i]], add)
}

func (c *cover) useCut(k *cut, add int32) int64 {
	a := k.cost()
	for _, l := range k.leaves() {
		a += c.use(l, add)
	}
	return a
}

// count sets the uses of every net from the chosen cuts and returns the
// number of logic cells for LUTs.
func (c *cover) count() int {
	clear(c.ref)
	a := int64(0)
	for _, r := range c.roots {
		a += c.use(r.node(), 1)
	}
	return int(a / flowUnit)
}

// luts returns the number of LUTs of the cover.
func (c *cover) luts() int {
	n := 0
	for i := range c.g.n {
		if c.ref[i] > 0 && c.g.n[i].kind == kAnd {
			n++
		}
	}
	return n
}

// latest returns the arrival of the last root.
func (c *cover) latest() int32 {
	t := int32(0)
	for _, r := range c.roots {
		t = max(t, c.arr[r.node()])
	}
	return t
}

// require computes when every net has to be stable for the roots to be
// so at the time t. Unused nets have no limit.
func (c *cover) require(t int32) {
	for i := range c.req {
		c.req[i] = never
	}
	for _, r := range c.roots {
		c.req[r.node()] = t
	}
	lower := func(l uint32, t int32) { c.req[l] = min(c.req[l], t) }
	for i := len(c.g.n) - 1; i > 0; i-- {
		n := &c.g.n[i]
		if c.ref[i] == 0 || n.kind < kAnd {
			continue
		}
		t := c.req[i]
		if n.kind == kCarry {
			lower(n.a.node(), t-c.d.carryIn)
			lower(n.b.node(), t-c.d.carryIn)
			d := c.d.carry
			if c.g.n[n.c>>1].kind != kCarry {
				d += c.d.carryIn
			}
			lower(n.c.node(), t-d)
			continue
		}
		for _, l := range c.cuts[i][c.best[i]].leaves() {
			if c.g.n[l].kind == kCarry {
				lower(l, t-c.d.carryOut)
			} else {
				lower(l, t-c.d.lut)
			}
		}
	}
}

// blend moves the estimated uses towards those of the present cover.
func (c *cover) blend() {
	for i := range c.est {
		c.est[i] = max((c.est[i]+2*256*int64(c.ref[i]))/3, 256)
	}
}

// exact improves the cover by the true number of LUTs that each change
// of one cut frees and adds.
func (c *cover) exact() {
	for i := range c.g.n {
		n := &c.g.n[i]
		if !c.on[i] {
			continue
		}
		if n.kind == kCarry {
			c.arr[i] = c.carryArrival(n)
			continue
		}
		if n.kind != kAnd {
			continue
		}
		used := c.ref[i] > 0
		if used {
			c.useCut(&c.cuts[i][c.best[i]], -1)
		}
		bt, ba, bf := int32(never), int64(1)<<60, int64(1)<<60
		for k := range c.choices(i) {
			x := &c.cuts[i][k]
			t := c.cutArrival(x)
			if t > c.req[i] && t >= bt {
				continue
			}
			a := c.useCut(x, 1)
			c.useCut(x, -1)
			f := c.cutFlow(x)
			if bt > c.req[i] || cmp.Or(cmp.Compare(a, ba),
				cmp.Compare(f, bf), cmp.Compare(t, bt)) < 0 {
				bt, ba, bf, c.best[i] = t, a, f, uint8(k)
			}
		}
		c.arr[i], c.flow[i] = bt, bf*256/c.est[i]
		if used {
			c.useCut(&c.cuts[i][c.best[i]], 1)
		}
	}
}

// solve chooses the cuts: the shortest paths first, then as few LUTs as
// fit in the longest one plus slack percent. It returns the number of
// LUTs and the latest arrival.
func (c *cover) solve(slack, rounds int) (luts int, last int32) {
	c.forward(true)
	c.count()
	t := c.latest()
	t += int32(int64(t) * int64(slack) / 100)
	for range rounds {
		c.require(t)
		c.blend()
		c.forward(false)
		c.count()
	}
	best, saved := never, []uint8(nil)
	for range 2 * rounds {
		c.require(t)
		c.exact()
		if n := c.count(); n < best {
			best, saved = n, slices.Clone(c.best)
		}
	}
	copy(c.best, saved)
	c.count()
	c.arrive()
	return best, c.latest()
}

// arrive computes the arrivals of the chosen cover.
func (c *cover) arrive() {
	for i := range c.g.n {
		n := &c.g.n[i]
		if !c.on[i] {
			continue
		}
		if n.kind == kCarry {
			c.arr[i] = c.carryArrival(n)
		} else if n.kind == kAnd {
			c.arr[i] = c.cutArrival(&c.cuts[i][c.best[i]])
		}
	}
}
