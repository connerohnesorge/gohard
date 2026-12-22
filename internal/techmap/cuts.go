package techmap

import "math/bits"

// A table is the truth table of a function of up to four variables: bit
// i is the value for the inputs i. Unused variables do not matter.
type table uint16

var varTable = [4]table{0xaaaa, 0xcccc, 0xf0f0, 0xff00}

// swap exchanges the variables i and i+1.
func (t table) swap(i int) table {
	switch i {
	case 0:
		return t&0x9999 | t&0x2222<<1 | t&0x4444>>1
	case 1:
		return t&0xc3c3 | t&0x0c0c<<2 | t&0x3030>>2
	}
	return t&0xf00f | t&0x00f0<<4 | t&0x0f00>>4
}

// cofactor returns the function with variable i fixed to v.
func (t table) cofactor(i int, v bool) table {
	s := 1 << i
	if v {
		t &= varTable[i]
		return t | t>>s
	}
	t &^= varTable[i]
	return t | t<<s
}

// needs reports whether the function depends on variable i.
func (t table) needs(i int) bool {
	return t.cofactor(i, false) != t.cofactor(i, true)
}

func (t table) notIf(b bool) table {
	if b {
		return ^t
	}
	return t
}

// A cut is a set of nodes that together determine a node.
type cut struct {
	leaf [4]uint32 // ascending
	n    uint8
	t    table // the node as a function of the leaves
	sig  uint32
	// apart: the LUT reads a carry but cannot sit beside the next cell
	// of its chain.
	apart bool
}

func (c *cut) leaves() []uint32 { return c.leaf[:c.n] }

func signature(ls []uint32) uint32 {
	s := uint32(0)
	for _, l := range ls {
		s |= 1 << (l & 31)
	}
	return s
}

func self(n uint32) cut {
	return cut{
		leaf: [4]uint32{n}, n: 1, t: varTable[0], sig: 1 << (n & 31),
	}
}

// stretch rewrites the table of c for the leaves to, which contain
// those of c.
func (c *cut) stretch(to []uint32) table {
	t, j := c.t, len(to)-1
	for i := int(c.n) - 1; i >= 0; i-- {
		for to[j] != c.leaf[i] {
			j--
		}
		for k := i; k < j; k++ {
			t = t.swap(k)
		}
		j--
	}
	return t
}

// join returns the cut of a node a & b made of a cut of each input.
func join(x, y *cut, a, b lit) (cut, bool) {
	if bits.OnesCount32(x.sig|y.sig) > 4 {
		return cut{}, false
	}
	var c cut
	i, j := uint8(0), uint8(0)
	for i < x.n || j < y.n {
		if c.n == 4 {
			return cut{}, false
		}
		switch {
		case j == y.n || i < x.n && x.leaf[i] < y.leaf[j]:
			c.leaf[c.n] = x.leaf[i]
			i++
		case i == x.n || y.leaf[j] < x.leaf[i]:
			c.leaf[c.n] = y.leaf[j]
			j++
		default:
			c.leaf[c.n] = x.leaf[i]
			i, j = i+1, j+1
		}
		c.n++
	}
	c.sig = x.sig | y.sig
	c.t = x.stretch(c.leaves()).notIf(a.neg()) &
		y.stretch(c.leaves()).notIf(b.neg())
	return c, true
}

// trim removes the leaves the function does not depend on.
func (c *cut) trim() {
	for i := int(c.n) - 1; i >= 0; i-- {
		if c.t.needs(i) {
			continue
		}
		for k := i; k+1 < int(c.n); k++ {
			c.leaf[k] = c.leaf[k+1]
			c.t = c.t.swap(k)
		}
		c.n--
		c.leaf[c.n] = 0
		c.sig = signature(c.leaves())
	}
}

// within reports whether every leaf of c is one of d.
func (c *cut) within(d *cut) bool {
	if c.n > d.n || c.sig&^d.sig != 0 {
		return false
	}
	j := uint8(0)
	for _, l := range c.leaves() {
		for j < d.n && d.leaf[j] < l {
			j++
		}
		if j == d.n || d.leaf[j] != l {
			return false
		}
	}
	return true
}

// smallCuts returns for every node up to most cuts, those with few
// leaves first and the node itself last.
func smallCuts(g *graph, on []bool, most int) [][]cut {
	out := make([][]cut, len(g.n))
	pool := make([]cut, 0, 1<<14)
	var list []cut
	for i := range g.n {
		n := &g.n[i]
		if i > 0 && !on[i] {
			continue
		}
		list = list[:0]
		if n.kind == kAnd {
			for x := range out[n.a>>1] {
				for y := range out[n.b>>1] {
					c, ok := join(&out[n.a>>1][x], &out[n.b>>1][y],
						n.a, n.b)
					if ok {
						c.trim()
						list = addCut(list, c, most-1)
					}
				}
			}
		}
		if i > 0 {
			list = append(list, self(uint32(i)))
		} else {
			list = append(list, cut{})
		}
		if len(pool)+len(list) > cap(pool) {
			pool = make([]cut, 0, 1<<14)
		}
		k := len(pool)
		pool = append(pool, list...)
		out[i] = pool[k:len(pool):len(pool)]
	}
	return out
}

// addCut inserts c in a list sorted by size unless a cut in it is
// within c, and removes the cuts that c is within.
func addCut(list []cut, c cut, most int) []cut {
	k := 0
	for i := range list {
		if list[i].within(&c) {
			return list
		}
		if !c.within(&list[i]) {
			list[k] = list[i]
			k++
		}
	}
	list = list[:k]
	for k > 0 && list[k-1].n > c.n {
		k--
	}
	if k >= most {
		return list
	}
	if len(list) < most {
		list = append(list, cut{})
	}
	copy(list[k+1:], list[k:])
	list[k] = c
	return list
}
