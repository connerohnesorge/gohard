package rtl

import "slices"

// A Resolver follows Assign drivers: it maps a bit to the bit that
// really drives it, which is a constant, or a bit of an input port, a
// cell output or a tri net. Every pass that walks the netlist needs it.
// It is valid until the module's nets change.
type Resolver struct {
	m    *Module
	bits [][]SigBit // expanded Assign, then the resolved bits
	done [][]uint8  // 0 not visited, 1 on the path, 2 resolved
	// Loops lists the assignments found so far that drive themselves,
	// each as the cycle of bits. Such bits resolve to x.
	Loops [][]SigBit
}

// NewResolver returns a resolver for m.
func NewResolver(m *Module) *Resolver {
	return &Resolver{
		m:    m,
		bits: make([][]SigBit, len(m.Nets)),
		done: make([][]uint8, len(m.Nets)),
	}
}

// Bit resolves one bit.
func (r *Resolver) Bit(b SigBit) SigBit {
	var path []SigBit
	for b.Net != 0 && len(r.m.Nets[b.Net].Assign) != 0 {
		if r.bits[b.Net] == nil {
			r.bits[b.Net] = r.m.Nets[b.Net].Assign.Bits()
			r.done[b.Net] = make([]uint8, len(r.bits[b.Net]))
		}
		state := &r.done[b.Net][b.Bit]
		if *state == 1 {
			i := slices.Index(path, b)
			r.Loops = append(r.Loops, slices.Clone(path[i:]))
			b = SigBit{Const: X}
			break
		}
		next := r.bits[b.Net][b.Bit]
		if *state == 2 {
			b = next
			break
		}
		*state = 1
		path = append(path, b)
		b = next
	}
	for _, p := range path {
		r.bits[p.Net][p.Bit] = b
		r.done[p.Net][p.Bit] = 2
	}
	return b
}

// Sig resolves every bit of s.
func (r *Resolver) Sig(s Sig) Sig {
	bits := s.Bits()
	for i := range bits {
		bits[i] = r.Bit(bits[i])
	}
	return FromBits(bits)
}

// Drivers returns, per net, the cells that drive it: one for most nets
// that a cell drives, any number for tri nets, none for inputs and
// assigned nets.
func (m *Module) Drivers() [][]CellID {
	out := make([][]CellID, len(m.Nets))
	for i := 1; i < len(m.Cells); i++ {
		c, id := &m.Cells[i], CellID(i)
		c.Outputs(func(_ string, n NetID) { out[n] = append(out[n], id) })
		c.Buses(func(_ string, s *Sig) {
			for _, x := range *s {
				// id is the largest so far, so a repetition is last.
				if o := out[x.Net]; len(o) == 0 || o[len(o)-1] != id {
					out[x.Net] = append(o, id)
				}
			}
		})
	}
	return out
}

// A Group is a cell, or a set of cells that depend on each other.
type Group struct {
	Cells []CellID // ascending
	// Cyclic: the cells depend on each other word for word. That is a
	// combinational loop only if Loops says so: often each bit depends
	// on lower ones only, as in a ripple carry written in VHDL.
	Cyclic bool
}

// Order returns the cells that are evaluated between clock edges in
// topological order: every cell after those it reads. It holds the
// combinational operators, tribufs, latches, properties, instances and
// memories (for their asynchronous reads); registers are sources. The
// order depends only on the CellIDs.
func (m *Module) Order(r *Resolver) []Group {
	drivers := m.Drivers()
	seen := make([]CellID, len(m.Cells)) // the last reader of each cell
	deps := func(id CellID) []CellID {
		var out []CellID
		c := &m.Cells[id]
		add := func(_ string, s *Sig) {
			for _, b := range r.Sig(*s) {
				if b.Net == 0 {
					continue
				}
				for _, d := range drivers[b.Net] {
					if m.Cells[d].Kind != Dff && seen[d] != id {
						seen[d] = id
						out = append(out, d)
					}
				}
			}
		}
		if c.Mem != nil {
			for i := range c.Mem.Reads {
				if p := &c.Mem.Reads[i]; len(p.Clock) == 0 {
					add("", &p.Addr)
				}
			}
			return out
		}
		c.Inputs(add)
		return out
	}
	var roots []CellID
	for i := 1; i < len(m.Cells); i++ {
		if k := m.Cells[i].Kind; k != NoKind && k != Dff {
			roots = append(roots, CellID(i))
		}
	}
	comps := Components(len(m.Cells), roots, deps)
	clear(seen) // each cell is asked at most once more below
	var out []Group
	for _, g := range comps {
		cyclic := len(g) > 1 || slices.Contains(deps(g[0]), g[0])
		out = append(out, Group{Cells: g, Cyclic: cyclic})
	}
	return out
}

// Components returns the strongly connected components reachable from
// roots, each sorted, dependencies first (Tarjan, without recursion).
func Components[T ~int32](n int, roots []T, deps func(T) []T) [][]T {
	type frame struct {
		v    T
		deps []T
	}
	index := make([]int32, n)
	low := make([]int32, n)
	on := make([]bool, n)
	var stack []T
	var calls []frame
	var out [][]T
	count := int32(0)
	enter := func(v T) {
		count++
		index[v], low[v] = count, count
		stack, on[v] = append(stack, v), true
		calls = append(calls, frame{v, deps(v)})
	}
	for _, root := range roots {
		if index[root] != 0 {
			continue
		}
		enter(root)
		for len(calls) > 0 {
			f := &calls[len(calls)-1]
			if len(f.deps) > 0 {
				w := f.deps[0]
				f.deps = f.deps[1:]
				if index[w] == 0 {
					enter(w)
				} else if on[w] {
					low[f.v] = min(low[f.v], index[w])
				}
				continue
			}
			v := f.v
			calls = calls[:len(calls)-1]
			if len(calls) > 0 {
				p := calls[len(calls)-1].v
				low[p] = min(low[p], low[v])
			}
			if low[v] != index[v] {
				continue
			}
			i := len(stack) - 1
			for stack[i] != v {
				i--
			}
			g := slices.Clone(stack[i:])
			for _, w := range g {
				on[w] = false
			}
			stack = stack[:i]
			slices.Sort(g)
			out = append(out, g)
		}
	}
	return out
}

// BitDeps calls f for every input bit that bit number bit of net, an
// output of cell c, depends on combinationally. For an adder that is
// the operands' bits up to the same position, for a bitwise operator
// just that position. Registers, latches, synchronous reads and
// instances have none.
func (m *Module) BitDeps(c *Cell, net NetID, bit int, f func(SigBit)) {
	all := func(s Sig) {
		for _, b := range s.Bits() {
			f(b)
		}
	}
	some := func(s Sig, lo, n int) {
		for _, b := range s.Slice(lo, n).Bits() {
			f(b)
		}
	}
	// upTo is a word-level operand extended to the output's width.
	upTo := func(s Sig) { some(s, 0, bit+1) }
	if c.Kind.Comb() || c.Kind == Latch {
		w := m.Nets[net].Width
		switch c.Kind {
		case Latch:
		case Not, And, Or, Xor, Xnor:
			some(c.A, bit, 1)
			some(c.B, bit, 1)
		case Neg, Add, Sub, Mul, Macc:
			upTo(c.A)
			upTo(c.B)
			upTo(c.C)
		case Shl:
			upTo(c.A)
			all(c.B)
		case Shr, Sshr:
			some(c.A, bit, w-bit)
			all(c.B)
		case Shiftx:
			some(c.A, bit, c.A.Width())
			all(c.B)
		case Mux:
			some(c.A, bit, 1)
			some(c.B, bit, 1)
			all(c.S)
		case Pmux, Bmux:
			for i := bit; i < c.A.Width(); i += w {
				some(c.A, i, 1)
			}
			for i := bit; i < c.B.Width(); i += w {
				some(c.B, i, 1)
			}
			all(c.S)
		case Demux:
			some(c.A, bit%c.A.Width(), 1)
			all(c.S)
		default:
			all(c.A)
			all(c.B)
		}
		return
	}
	if c.Kind == Tribuf {
		at := 0
		for _, x := range c.Bus {
			if x.Net == net && x.Lo <= bit && bit < x.Lo+x.Width {
				some(c.A, at+bit-x.Lo, 1)
				all(c.S)
			}
			at += x.Width
		}
	}
	if c.Mem != nil {
		for i := range c.Mem.Reads {
			if p := &c.Mem.Reads[i]; p.Data == net && len(p.Clock) == 0 {
				all(p.Addr)
			}
		}
	}
}

// A Loop is a combinational loop: each bit depends on the one before
// it, and the first on the last.
type Loop struct {
	Bits []SigBit
	// Cells holds the driver of each bit, 0 for an assignment that
	// drives itself.
	Cells []CellID
}

// Srcs returns the origins along the loop, in its order.
func (l Loop) Srcs(m *Module) []Span {
	var out []Span
	for i, b := range l.Bits {
		if c := l.Cells[i]; c != 0 {
			out = MergeSrcs(out, m.Cells[c].Srcs)
		} else {
			out = MergeSrcs(out, m.Nets[b.Net].Srcs)
		}
	}
	return out
}

// Loops returns the combinational loops of m, bit-accurately: one
// short loop for every set of bits that depend on each other. A loop
// through a register, a latch or an instance is not one; flatten first
// to see loops through the hierarchy. An asynchronous load of a
// register is not followed.
func (m *Module) Loops() []Loop {
	r := NewResolver(m)
	for i := range m.Nets {
		if m.Nets[i].Name != "" && len(m.Nets[i].Assign) > 0 {
			r.Sig(m.Sig(NetID(i)))
		}
	}
	var out []Loop
	for _, bits := range r.Loops {
		// The path runs from reader to driver: turn it around.
		b := slices.Clone(bits)
		slices.Reverse(b)
		out = append(out, Loop{Bits: b, Cells: make([]CellID, len(b))})
	}
	for _, g := range m.Order(r) {
		if g.Cyclic {
			out = append(out, m.bitLoops(r, g.Cells)...)
		}
	}
	return out
}

// bitLoops finds the loops among the bits of cells. Where every output
// bit reads a run of operand bits, inner nodes that each stand for one
// more operand bit keep the graph linear in the widths.
func (m *Module) bitLoops(r *Resolver, cells []CellID) []Loop {
	nodes := map[SigBit]int32{}
	var bits []SigBit // of the first nodes; the inner ones follow
	var by []CellID
	node := func(b SigBit, id CellID) {
		if _, ok := nodes[b]; !ok {
			nodes[b] = int32(len(bits))
			bits, by = append(bits, b), append(by, id)
		}
	}
	for _, id := range cells {
		m.Cells[id].Outputs(func(_ string, n NetID) {
			for i := range m.Nets[n].Width {
				node(SigBit{Net: n, Bit: i}, id)
			}
		})
		for _, b := range m.Cells[id].Bus.Bits() {
			node(b, id)
		}
	}
	edges := make([][]int32, len(bits))
	add := func(from int32, to SigBit) {
		if n, ok := nodes[r.Bit(to)]; ok {
			edges[from] = append(edges[from], n)
		}
	}
	inner := func() int32 {
		edges = append(edges, nil) //nolint:makezero // a node after the bits
		return int32(len(edges) - 1)
	}
	for _, id := range cells {
		c := &m.Cells[id]
		// every is one node that reads all bits of some operands.
		every := func(sigs ...Sig) int32 {
			n := inner()
			for _, s := range sigs {
				for _, b := range s.Bits() {
					add(n, b)
				}
			}
			return n
		}
		if c.Mem != nil {
			for i := range c.Mem.Reads {
				p := &c.Mem.Reads[i]
				if len(p.Clock) > 0 {
					continue
				}
				n := every(p.Addr)
				for j := range c.Mem.Width {
					o := nodes[SigBit{Net: p.Data, Bit: j}]
					edges[o] = append(edges[o], n)
				}
			}
			continue
		}
		if c.Kind == Tribuf {
			n := every(c.S)
			a := c.A.Bits()
			for i, b := range c.Bus.Bits() {
				o := nodes[b]
				edges[o] = append(edges[o], n)
				add(o, a[i])
			}
			continue
		}
		if !c.Kind.Comb() {
			continue
		}
		w := m.Nets[c.Y].Width
		a, b, z := c.A.Bits(), c.B.Bits(), c.C.Bits()
		sel := every(c.S)
		// link makes output bit i read node n.
		link := func(i int, n int32) {
			o := nodes[SigBit{Net: c.Y, Bit: i}]
			edges[o] = append(edges[o], n)
		}
		// run adds one node per bit of ops from i in the direction
		// step, each reading the one before it.
		run := func(from, n, step int, ops ...[]SigBit) {
			last := int32(-1)
			for i := from; n > 0; i, n = i+step, n-1 {
				x := inner()
				if last >= 0 {
					edges[x] = append(edges[x], last)
				}
				for _, o := range ops {
					if i < len(o) {
						add(x, o[i])
					}
				}
				if i < w {
					link(i, x)
				}
				last = x
			}
		}
		one := func(i int, s []SigBit, at int) {
			add(nodes[SigBit{Net: c.Y, Bit: i}], s[at])
		}
		switch c.Kind {
		case Not:
			for i := range w {
				one(i, a, i)
			}
		case And, Or, Xor, Xnor, Mux:
			for i := range w {
				one(i, a, i)
				one(i, b, i)
			}
		case Neg, Add, Sub, Mul, Macc:
			run(0, w, 1, a, b, z)
		case Shl:
			sel = every(c.B)
			run(0, w, 1, a)
		case Shr, Sshr, Shiftx:
			sel = every(c.B)
			run(len(a)-1, len(a), -1, a)
		case Pmux, Bmux:
			for i := range a {
				one(i%w, a, i)
			}
			for i := range b {
				one(i%w, b, i)
			}
		case Demux:
			for i := range w {
				one(i, a, i%len(a))
			}
		default:
			sel = every(c.A, c.B)
		}
		for i := range w {
			link(i, sel)
		}
	}
	deps := func(v int32) []int32 { return edges[v] }
	roots := make([]int32, len(bits))
	for i := range roots {
		roots[i] = int32(i)
	}
	var out []Loop
	for _, g := range Components(len(edges), roots, deps) {
		// The first node is a bit: inner nodes alone have no cycle.
		if len(g) == 1 && !slices.Contains(edges[g[0]], g[0]) {
			continue
		}
		var l Loop
		for _, v := range shortest(g, deps) {
			if int(v) < len(bits) {
				l.Bits = append(l.Bits, bits[v])
				l.Cells = append(l.Cells, by[v])
			}
		}
		out = append(out, l)
	}
	return out
}

// shortest returns a shortest cycle through the first node of the
// component g, in the direction of the signal.
func shortest(g []int32, deps func(int32) []int32) []int32 {
	start := g[0]
	in := make(map[int32]bool, len(g))
	for _, v := range g {
		in[v] = true
	}
	prev := map[int32]int32{}
	queue := []int32{start}
	for i := 0; ; i++ {
		v := queue[i]
		for _, d := range deps(v) {
			if d == start {
				// v reads start; walk back from v to start.
				out := []int32{start}
				for v != start {
					out = append(out, v)
					v = prev[v]
				}
				return out
			}
			if _, ok := prev[d]; ok || !in[d] {
				continue
			}
			prev[d] = v
			queue = append(queue, d)
		}
	}
}

// Knots returns the sets of bits that depend on each other, each sorted:
// all bits of what Loops shows one loop of. Bits that drive themselves
// through assignments only are not among them; see Resolver.Loops.
func (m *Module) Knots(r *Resolver) [][]SigBit {
	nodes := map[SigBit]int32{}
	var bits []SigBit
	var by []CellID
	for _, g := range m.Order(r) {
		if !g.Cyclic {
			continue
		}
		for _, id := range g.Cells {
			c := &m.Cells[id]
			add := func(b SigBit) {
				if _, ok := nodes[b]; !ok {
					nodes[b] = int32(len(bits))
					bits, by = append(bits, b), append(by, id)
				}
			}
			c.Outputs(func(_ string, n NetID) {
				for i := range m.Nets[n].Width {
					add(SigBit{Net: n, Bit: i})
				}
			})
			for _, b := range c.Bus.Bits() {
				add(b)
			}
		}
	}
	drivers := m.Drivers()
	deps := func(n int32) []int32 {
		var out []int32
		b := bits[n]
		cells := []CellID{by[n]}
		if m.Nets[b.Net].Tri {
			cells = drivers[b.Net]
		}
		for _, id := range cells {
			m.BitDeps(&m.Cells[id], b.Net, b.Bit, func(x SigBit) {
				if k, ok := nodes[r.Bit(x)]; ok {
					out = append(out, k)
				}
			})
		}
		return out
	}
	roots := make([]int32, len(bits))
	for i := range roots {
		roots[i] = int32(i)
	}
	var out [][]SigBit
	for _, g := range Components(len(bits), roots, deps) {
		if len(g) == 1 && !slices.Contains(deps(g[0]), g[0]) {
			continue
		}
		knot := make([]SigBit, len(g))
		for i, n := range g {
			knot[i] = bits[n]
		}
		out = append(out, knot)
	}
	return out
}
