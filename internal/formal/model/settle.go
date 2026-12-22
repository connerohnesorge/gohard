package model

import (
	"fmt"
	"maps"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// loopRounds is how often registers that clock or reset each other in a
// loop may do so in one instant.
const loopRounds = 4

// chained reports whether registers and memories clock or reset each
// other without a loop: then every instant comes to rest.
func (b *builder) chained(f *frame) bool {
	node := map[ts.Node]int{} // by state: the element or memory
	for i, n := range b.regs {
		node[n] = i
	}
	for i, ws := range b.words {
		for _, w := range ws {
			if b.s.Expr(w).Op == ts.State {
				node[w] = len(b.regs) + i
			}
		}
	}
	from := make([][]ts.Node, len(b.regs)+len(b.mems))
	clock := func(to, dom int) {
		if dom >= 0 {
			from[to] = append(from[to], f.level(dom))
		}
	}
	for i := range b.elems {
		e := &b.elems[i]
		clock(i, e.dom)
		if e.read >= 0 {
			continue
		}
		switch r := b.m.Cell(e.cell).Reg; r.Reset {
		case rtl.ResetAsync:
			from[i] = append(from[i], f.active(e.cell))
		case rtl.ResetLoad:
			from[i] = append(from[i], f.active(e.cell),
				f.sig(r.Load, e.cell, "load"))
		}
	}
	for i, id := range b.mems {
		for j := range b.m.Cell(id).Mem.Writes {
			clock(len(b.regs)+i, b.writeDom(i, j))
		}
	}
	// A loop of logic has a new unknown value in every round, so what it
	// clocks or resets need not come to rest either.
	for in := range b.reads(slices.Concat(from...)...) {
		if b.looped[in] {
			return false
		}
	}
	// Remove what depends on nothing that is left, until all is gone.
	deps := make([]map[int]bool, len(from))
	for i, ns := range from {
		deps[i] = map[int]bool{}
		b.s.Leaves(func(v *ts.Var, state bool) {
			if n, ok := node[v.Node]; ok && state {
				deps[i][n] = true
			}
		}, ns...)
	}
	gone := make([]bool, len(from))
	for changed := true; changed; {
		changed = false
		for i := range deps {
			if gone[i] {
				continue
			}
			free := true
			for _, n := range slices.Sorted(maps.Keys(deps[i])) {
				free = free && gone[n]
			}
			if free {
				gone[i], changed = true, true
			}
		}
	}
	for _, g := range gone {
		if !g {
			return false
		}
	}
	return true
}

// before is the settled design before an instant: what a clock edge
// samples.
type before interface {
	// level is 1 while the clock of a domain is at the level its edge
	// goes to.
	level(dom int) ts.Node
	// next is what register e loads at an edge.
	next(e int) ts.Node
	// port is an operand of a port of memory i.
	port(i int, name string, s rtl.Sig) ts.Node
	// load is the word at addr for read port j of memory i.
	load(i, j int, addr ts.Node) ts.Node
}

func (f *frame) level(dom int) ts.Node {
	d := &f.b.doms[dom]
	v := f.sig(d.sig, d.cell, "clk")
	if d.neg {
		v = f.b.s.Not(v)
	}
	return v
}

func (f *frame) next(i int) ts.Node {
	b, v := f.b, f.loaded(i)
	own, ok := b.own[i]
	if !ok {
		return v
	}
	at := level{own.bit, own.low}
	g := f.released[at]
	if g == nil {
		in := b.set(f.in, own.bit, b.s.Bool(own.low))
		g = b.frame(in, f.elem, f.hold, f.mem)
		if f.released == nil {
			f.released = map[level]*frame{}
		}
		f.released[at] = g
	}
	return b.s.Ite(own.on, g.loaded(i), v)
}

// loaded is next with the inputs as they are.
func (f *frame) loaded(i int) ts.Node {
	s, e := f.b.s, &f.b.elems[i]
	r := f.b.m.Cell(e.cell).Reg
	v, en := f.sig(r.D, e.cell, "d"), s.Bool(true)
	if len(r.En) > 0 {
		en = f.sig(r.En, e.cell, "en")
		v = s.Ite(en, v, f.elem[i])
	}
	if r.Reset == rtl.ResetSync {
		rst := f.active(e.cell)
		if r.EnGatesReset {
			rst = s.And(rst, en)
		}
		v = s.Ite(rst, f.sig(rtl.C(r.Value), e.cell, "value"), v)
	}
	return v
}

func (f *frame) port(i int, name string, x rtl.Sig) ts.Node {
	return f.sig(x, f.b.mems[i], name)
}

// remembered is the design before a step of the Instant encoding, kept
// in states of its own. The memories are those of the frame: nothing
// changes them between two instants.
type remembered struct {
	*frame
	levels []ts.Node // by domain
	nexts  []ts.Node // by element, 0 for a read port
	ports  map[portKey]ts.Node
}

type portKey struct {
	mem  int
	name string
}

func (r *remembered) level(dom int) ts.Node { return r.levels[dom] }
func (r *remembered) next(e int) ts.Node    { return r.nexts[e] }

func (r *remembered) port(i int, name string, _ rtl.Sig) ts.Node {
	return r.ports[portKey{i, name}]
}

// settle brings the design to rest after an instant (docs/semantics.md,
// Q4): f has the new inputs and the state before it, and prev is the
// design as it was. first allows the edges of the first round; those
// that registers cause come after it. A nil prev means that no clock
// changes with the inputs. It also returns the edges of the first
// round, by domain.
func (b *builder) settle(prev before, first ts.Node, f *frame) (
	*frame, []ts.Node,
) {
	s := b.s
	var edges []ts.Node
	for round := 0; ; round++ {
		fire := make([]ts.Node, len(b.doms))
		for i := range fire {
			fire[i] = s.Bool(false)
			if prev != nil {
				fire[i] = s.And(first,
					s.And(s.Not(prev.level(i)), f.level(i)))
			}
		}
		if round == 0 {
			edges = fire
		}
		next := b.frame(f.in, b.clocked(prev, f, fire), nil,
			b.written(prev, f, fire))
		if same(next, f) {
			return f, edges
		}
		if b.capped && round == loopRounds {
			b.unsettled = append(b.unsettled, b.differ(next, f))
			return f, edges
		}
		next.hold = make([]ts.Node, len(b.latches))
		for i, id := range b.latches {
			next.hold[i] = f.net(b.m.Cell(id).Y)
		}
		prev, first, f = f, s.Bool(true), next
	}
}

// differ returns whether the states of two frames differ.
func (b *builder) differ(x, y *frame) ts.Node {
	s := b.s
	var ns []ts.Node
	for i := range x.elem {
		ns = append(ns, s.Not(s.Eq(x.elem[i], y.elem[i])))
	}
	for i := range x.mem {
		for j := range x.mem[i] {
			ns = append(ns, s.Not(s.Eq(x.mem[i][j], y.mem[i][j])))
		}
	}
	return s.OrAll(ns...)
}

func same(a, b *frame) bool {
	for i := range a.elem {
		if a.elem[i] != b.elem[i] {
			return false
		}
	}
	for i := range a.mem {
		for j := range a.mem[i] {
			if a.mem[i][j] != b.mem[i][j] {
				return false
			}
		}
	}
	return true
}

// fires returns whether a domain has an edge.
func (b *builder) fires(fire []ts.Node, dom int) ts.Node {
	if dom < 0 {
		return b.s.Bool(false)
	}
	return fire[dom]
}

// clocked returns the registers after the edges fire. An asynchronous
// reset is taken from after the change, everything else from before.
func (b *builder) clocked(prev before, f *frame,
	fire []ts.Node,
) []ts.Node {
	s := b.s
	out := make([]ts.Node, len(b.elems))
	for i := range b.elems {
		e, v := &b.elems[i], f.elem[i]
		if on := b.fires(fire, e.dom); !s.False(on) {
			if e.read >= 0 {
				v = s.Ite(on, b.readNext(prev, f, i, fire), v)
			} else {
				v = s.Ite(on, prev.next(i), v)
			}
		}
		if e.read < 0 {
			switch r := b.m.Cell(e.cell).Reg; r.Reset {
			case rtl.ResetAsync:
				v = s.Ite(f.active(e.cell),
					f.sig(rtl.C(r.Value), e.cell, "value"), v)
			case rtl.ResetLoad:
				v = s.Ite(f.active(e.cell),
					f.sig(r.Load, e.cell, "load"), v)
			}
		}
		out[i] = v
	}
	return out
}

// write is a write port at an edge.
type write struct {
	on       ts.Node // the edge
	addr     ts.Node
	data, en ts.Node
	dom      int
}

func (b *builder) writes(prev before, i int, fire []ts.Node) []write {
	m := b.m.Cell(b.mems[i]).Mem
	out := make([]write, len(m.Writes))
	for j := range m.Writes {
		w, dom := &m.Writes[j], b.writeDom(i, j)
		out[j] = write{on: b.fires(fire, dom), dom: dom}
		if !b.s.False(out[j].on) {
			n := fmt.Sprintf("write%d.", j)
			out[j].addr = prev.port(i, n+"addr", w.Addr)
			out[j].data = prev.port(i, n+"data", w.Data)
			out[j].en = prev.port(i, n+"en", w.En)
		}
	}
	return out
}

func (b *builder) writeDom(i, j int) int {
	w := &b.m.Cell(b.mems[i]).Mem.Writes[j]
	return b.domain(w.Clock, w.ClockNeg, b.mems[i])
}

// at returns whether the address a names word n.
func (b *builder) at(a ts.Node, n int) ts.Node {
	w := b.s.Width(a)
	if w < 63 && n>>w != 0 {
		return b.s.Bool(false)
	}
	return b.s.Eq(a, b.s.Uint(w, uint64(n)))
}

// meet returns whether two addresses are equal.
func (b *builder) meet(x, y ts.Node) ts.Node {
	n := max(b.s.Width(x), b.s.Width(y))
	return b.s.Eq(b.s.Extend(x, n, false), b.s.Extend(y, n, false))
}

// bits returns b where the bits of en are 1 and a elsewhere.
func (b *builder) masked(en, v, old ts.Node) ts.Node {
	s := b.s
	if s.True(s.RedAnd(en)) {
		return v
	}
	return s.Or(s.And(en, v), s.And(s.Not(en), old))
}

// readNext returns what the output register of a read port loads.
func (b *builder) readNext(prev before, f *frame, elem int,
	fire []ts.Node,
) ts.Node {
	s, e := b.s, &b.elems[elem]
	i := b.memOf[e.cell]
	m := b.m.Cell(e.cell).Mem
	r := &m.Reads[e.read]
	n := fmt.Sprintf("read%d.", e.read)
	addr := prev.port(i, n+"addr", r.Addr)
	v := prev.load(i, e.read, addr)
	unknown := func() ts.Node {
		return b.free(freeKey{
			cell: e.cell, part: fmt.Sprintf("read%d", e.read),
		}, m.Width)
	}
	changed := false
	for k, w := range b.writes(prev, i, fire) {
		if r.Collide[k] == rtl.ReadOld || s.False(w.on) ||
			f.mem[i] == nil {
			continue
		}
		changed = true
		hit := s.And(w.on, b.meet(addr, w.addr))
		en := s.And(s.Repeat(hit, m.Width), w.en)
		if r.Collide[k] == rtl.ReadX {
			v = b.masked(en, unknown(), v)
		} else {
			v = b.masked(en, w.data, v)
		}
	}
	if aw := s.Width(addr); changed && (aw >= 63 || 1<<aw > m.Depth) {
		// Beyond the depth there is nothing to collide with.
		v = s.Ite(s.Ult(addr, s.Uint(aw, uint64(m.Depth))), v, unknown())
	}
	if len(r.En) > 0 {
		v = s.Ite(prev.port(i, n+"en", r.En), v, f.elem[elem])
	}
	if len(r.Rst) > 0 {
		v = s.Ite(prev.port(i, n+"rst", r.Rst),
			f.sig(rtl.C(r.Value), e.cell, n+"value"), v)
	}
	return v
}

// written returns the memories after the edges fire.
func (b *builder) written(prev before, f *frame,
	fire []ts.Node,
) [][]ts.Node {
	s := b.s
	out := make([][]ts.Node, len(b.mems))
	for i, id := range b.mems {
		out[i] = f.mem[i]
		m := b.m.Cell(id).Mem
		if f.mem[i] == nil || len(m.Writes) == 0 {
			continue
		}
		ws := b.writes(prev, i, fire)
		words := append([]ts.Node(nil), f.mem[i]...)
		for j, w := range ws {
			if s.False(w.on) {
				continue
			}
			for a := range words {
				hit := s.And(w.on, b.at(w.addr, a))
				if s.False(hit) {
					continue
				}
				en := s.And(s.Repeat(hit, m.Width), w.en)
				words[a] = b.masked(en, w.data, words[a])
				// Ports of different clocks have no order.
				for k, v := range ws[:j] {
					if s.False(v.on) || v.dom == w.dom {
						continue
					}
					both := s.And(v.on, b.at(v.addr, a))
					clash := s.And(en, s.And(
						s.Repeat(both, m.Width), v.en))
					words[a] = b.masked(clash, b.free(freeKey{
						cell: id, part: fmt.Sprintf("clash%d_%d", k, j),
					}, m.Width), words[a])
				}
			}
		}
		out[i] = words
	}
	return out
}
