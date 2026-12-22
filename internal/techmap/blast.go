package techmap

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/gates"
)

// A reg is one bit of state: a register, or a latch if it has no clock.
type reg struct {
	cell rtl.CellID
	bit  int
	q    lit // an input of the graph, never inverted
	d    lit
	clk  lit
	en   lit // lit1 if it always loads
	rst  lit // active high, lit0 if there is none
	load lit // what an asynchronous load gives
	kind rtl.ResetKind
	// gated: a synchronous reset acts only while en is 1.
	gated bool
	latch bool
	value bool
	init  rtl.Bit
	// inv: the cell holds the inverse of the bit it stands for.
	inv  bool
	dead bool
}

// A pin is one connected port of a block.
type pin struct {
	name string
	dir  rtl.Dir
	bits word    // the drivers of an input, or the nets of an output
	bus  rtl.Sig // of an inout port
}

// A block is a cell the mapper does not look into: a primitive or a
// black box.
type block struct {
	cell rtl.CellID
	of   string
	pins []pin
}

// A netlist is a flat design as a graph, registers and blocks.
type netlist struct {
	m      *rtl.Module
	d      *rtl.Design
	g      *graph
	val    []word // per net, nil if nothing gives it a value
	regs   []reg
	blocks []block
	outs   []word // per port of m, nil for the inputs
	props  int
	res    *rtl.Resolver
	err    error // the first one of a pass that cannot return it
	// defs are the inputs that stand for logic read before it is built.
	defs map[uint32]lit
}

// roots calls f for every literal that something outside the logic
// reads.
func (n *netlist) roots(f func(l *lit)) {
	for i := range n.outs {
		for k := range n.outs[i] {
			f(&n.outs[i][k])
		}
	}
	for i := range n.regs {
		r := &n.regs[i]
		if r.dead {
			continue
		}
		f(&r.d)
		if !r.latch {
			f(&r.clk)
		}
		f(&r.en)
		f(&r.rst)
		if r.kind == rtl.ResetLoad {
			f(&r.load)
		}
	}
	for i := range n.blocks {
		b := &n.blocks[i]
		for k := range b.pins {
			if b.pins[k].dir == rtl.In {
				for j := range b.pins[k].bits {
					f(&b.pins[k].bits[j])
				}
			}
		}
	}
}

func (n *netlist) rootList() []lit {
	var out []lit
	n.roots(func(l *lit) { out = append(out, *l) })
	return out
}

// move replaces the graph; m has the new literal of every old node.
func (n *netlist) move(g *graph, m []lit) {
	n.g = g
	n.roots(func(l *lit) { *l = l.onto(m) })
	at := func(l lit) lit {
		if !l.known() || m[l>>1] == none {
			return none
		}
		return l.onto(m)
	}
	for i := range n.val {
		for k := range n.val[i] {
			n.val[i][k] = at(n.val[i][k])
		}
	}
	for i := range n.regs {
		n.regs[i].q = at(n.regs[i].q)
	}
	for i := range n.blocks {
		for _, p := range n.blocks[i].pins {
			if p.dir == rtl.Out {
				for k := range p.bits {
					p.bits[k] = at(p.bits[k])
				}
			}
		}
	}
}

type blaster struct {
	*netlist
	o     ops
	by    []rtl.CellID // the cell that drives each net
	state []uint8      // per cell: 1 in progress, 2 done
	held  map[rtl.CellID]word
	seen  map[keepKey]bool
}

// blast turns a flat module whose memories and wide multipliers are
// blocks already into a netlist.
func blast(d *rtl.Design, limit, chain int) (*netlist, error) {
	m := d.Module(d.Top)
	b := blaster{
		netlist: &netlist{
			d: d, m: m, g: newGraph(limit), val: make([]word, len(m.Nets)),
			res: rtl.NewResolver(m), defs: map[uint32]lit{},
		},
		by:    make([]rtl.CellID, len(m.Nets)),
		state: make([]uint8, len(m.Cells)),
		held:  map[rtl.CellID]word{},
		seen:  map[keepKey]bool{},
	}
	b.o = ops{g: b.g, chain: chain}
	inputs := func(id rtl.NetID) {
		w := make(word, m.Nets[id].Width)
		for i := range w {
			w[i] = b.g.input()
		}
		b.val[id] = w
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.In {
			inputs(p.Net)
		}
	}
	var state []rtl.CellID
	var comb []rtl.CellID
	cells := gates.ByName(m)
	for _, id := range cells {
		c := &m.Cells[id]
		b.g.org = int32(id)
		switch {
		case c.Kind.Comb():
			b.by[c.Y] = id
			comb = append(comb, id)
		case c.Kind == rtl.Dff || c.Kind == rtl.Latch:
			inputs(c.Y)
			state = append(state, id)
		case c.Kind == rtl.Inst:
			c.Outputs(func(_ string, n rtl.NetID) { inputs(n) })
		case c.Kind == rtl.Mem:
			return nil, fmt.Errorf("%s: a memory was not mapped", c.Name)
		case c.Kind.Property():
			b.props++
		}
	}
	for _, id := range comb {
		b.eval(id)
	}
	for _, id := range state {
		b.state1(id)
	}
	for _, id := range cells {
		if m.Cells[id].Kind == rtl.Inst {
			b.block(id)
		}
	}
	b.outs = make([]word, len(m.Ports))
	for i, p := range m.Ports {
		if p.Dir == rtl.Out {
			b.outs[i] = b.pinned(m.Sig(p.Net))
		}
	}
	for i := range b.val {
		if n := &m.Nets[i]; b.val[i] == nil && n.Name != "" && !n.Tri {
			b.val[i] = b.sig(m.Sig(rtl.NetID(i)))
		}
	}
	if b.g.full() {
		return nil, errLimit
	}
	return b.netlist, b.close()
}

// sig returns the literals of a signal whose drivers are done.
func (b *blaster) sig(s rtl.Sig) word {
	out := make(word, 0, s.Width())
	for _, x := range s.Bits() {
		x = b.res.Bit(x)
		switch {
		case x.Net == 0 && x.Const == rtl.One:
			out = append(out, lit1)
		case x.Net == 0 && x.Const == rtl.Zero:
			out = append(out, lit0)
		case x.Net == 0 || b.val[x.Net] == nil:
			out = append(out, litX)
		default:
			out = append(out, b.val[x.Net][x.Bit])
		}
	}
	return out
}

// pinned is sig for something that needs a value.
func (b *blaster) pinned(s rtl.Sig) word { return b.o.known(b.sig(s)) }

// eval computes the output of a combinational cell after those it
// reads. A cell that is read while it is being computed gets inputs in
// the place of its output, which close resolves bit by bit.
func (b *blaster) eval(root rtl.CellID) {
	type frame struct {
		id   rtl.CellID
		deps []rtl.CellID
	}
	var stack []frame
	enter := func(id rtl.CellID) {
		b.state[id] = 1
		f := frame{id: id}
		last := rtl.NetID(0)
		b.m.Cells[id].Inputs(func(_ string, s *rtl.Sig) {
			for _, c := range *s {
				for k := range c.Width {
					if c.Net == 0 {
						break
					}
					x := b.res.Bit(rtl.SigBit{Net: c.Net, Bit: c.Lo + k})
					if x.Net != 0 && x.Net != last && b.by[x.Net] != 0 {
						last = x.Net
						f.deps = append(f.deps, b.by[x.Net])
					}
				}
			}
		})
		stack = append(stack, f)
	}
	if b.state[root] != 0 {
		return
	}
	enter(root)
	for len(stack) > 0 {
		f := &stack[len(stack)-1]
		c := &b.m.Cells[f.id]
		if len(f.deps) > 0 {
			d := f.deps[0]
			f.deps = f.deps[1:]
			switch b.state[d] {
			case 0:
				enter(d)
			case 1:
				if b.held[d] == nil {
					b.g.org = int32(d)
					y := b.m.Cells[d].Y
					w := make(word, b.m.Nets[y].Width)
					for i := range w {
						w[i] = b.g.input()
					}
					b.held[d], b.val[y] = w, w
				}
			}
			continue
		}
		b.g.org = int32(f.id)
		y := b.o.apply(c, b.sig(c.A), b.sig(c.B), b.sig(c.C), b.sig(c.S),
			b.m.Nets[c.Y].Width)
		if h := b.held[f.id]; h != nil {
			for i := range h {
				b.defs[h[i].node()] = known(y[i])
			}
		} else {
			b.val[c.Y] = y
		}
		b.state[f.id] = 2
		stack = stack[:len(stack)-1]
	}
}

// state1 makes the registers of a dff or latch cell.
func (b *blaster) state1(id rtl.CellID) {
	c := &b.m.Cells[id]
	x := c.Reg
	b.g.org = int32(id)
	d := b.sig(x.D)
	base := reg{
		cell: id, en: lit1, rst: lit0, kind: x.Reset,
		gated: x.EnGatesReset, latch: c.Kind == rtl.Latch,
	}
	if !base.latch {
		base.clk = b.pinned(x.Clock)[0].notIf(x.ClockNeg)
	}
	if len(x.En) > 0 {
		base.en = b.pinned(x.En)[0]
	}
	var load word
	if x.Reset != rtl.ResetNone {
		base.rst = b.pinned(x.Rst)[0].notIf(x.RstLow)
		load = b.pinned(x.Load)
	}
	for i := range d {
		r := base
		r.bit, r.q, r.d = i, b.val[c.Y][i], d[i]
		if isX(r.d) {
			// Any value will do: the present one costs nothing.
			r.d = r.q
		}
		if x.Reset == rtl.ResetAsync || x.Reset == rtl.ResetSync {
			switch x.Value.Bit(i) {
			case rtl.One:
				r.value = true
			case rtl.Zero:
			default:
				r.rst, r.kind = lit0, rtl.ResetNone
			}
		}
		if !base.latch && b.keeps(r.q, x.D.Bits()[i], 0) {
			k := keeper{b: b, q: r.q, done: map[rtl.SigBit]kept{}}
			v := k.value(x.D.Bits()[i])
			d := v.data
			if r.gated {
				r.rst, r.gated = b.g.and(r.rst, r.en), false
			}
			if r.en = b.g.and(r.en, v.hold.not()); isX(d) {
				d = r.q
			}
			r.d = d
		}
		if load != nil && x.Reset == rtl.ResetLoad {
			r.load = load[i]
		}
		r.init = rtl.X
		if x.InitFrom != rtl.InitNone {
			r.init = x.Init.Bit(i)
		}
		b.regs = append(b.regs, r)
	}
}

// muxDepth bounds how many multiplexers a register's data passes that
// the search for its enable looks through.
const muxDepth = 24

// keeps reports whether multiplexers can lead the output q of a register
// back to its data x.
func (b *blaster) keeps(q lit, x rtl.SigBit, depth int) bool {
	x = b.res.Bit(x)
	if x.Net == 0 || depth == muxDepth {
		return false
	}
	c := &b.m.Cells[b.by[x.Net]]
	switch {
	case b.by[x.Net] == 0:
		return b.val[x.Net] != nil && b.val[x.Net][x.Bit] == q
	case b.held[b.by[x.Net]] != nil:
		return false
	case c.Kind != rtl.Mux && c.Kind != rtl.Pmux:
		return false
	}
	k := keepKey{x, q}
	if v, ok := b.seen[k]; ok {
		return v
	}
	v := b.keeps(q, c.A.Bits()[x.Bit], depth+1)
	w := c.A.Width()
	for i := 0; !v && i < c.S.Width(); i++ {
		v = b.keeps(q, c.B.Slice(i*w+x.Bit, 1).Bits()[0], depth+1)
	}
	b.seen[k] = v
	return v
}

type keepKey struct {
	x rtl.SigBit
	q lit
}

// A keeper takes the ways on which a register loads itself out of its
// data: they become unknown. Each bit is worked out once, as many ways
// may lead through it.
type keeper struct {
	b    *blaster
	q    lit
	done map[rtl.SigBit]kept
}

// kept is a bit of the data: its value without the ways back to the
// register, and when one of these is open.
type kept struct{ data, hold lit }

func (k *keeper) value(x rtl.SigBit) kept {
	b := k.b
	x = b.res.Bit(x)
	if v, ok := k.done[x]; ok {
		return v
	}
	if !b.keeps(k.q, x, 0) {
		return kept{b.sig(rtl.FromBits([]rtl.SigBit{x}))[0], lit0}
	}
	if b.by[x.Net] == 0 {
		return kept{litX, lit1}
	}
	c := &b.m.Cells[b.by[x.Net]]
	b.g.org = int32(b.by[x.Net])
	sel := b.o.known(b.sig(c.S))
	w := c.A.Width()
	// With two selects at 1 a pmux is x, so that each case may assume
	// that it is the only one.
	def := k.value(c.A.Bits()[x.Bit])
	hold := b.g.and(b.o.any(sel).not(), def.hold)
	cases := make(word, len(sel))
	for i, s := range sel {
		v := k.value(c.B.Slice(i*w+x.Bit, 1).Bits()[0])
		cases[i] = v.data
		hold = b.g.or(hold, b.g.and(s, v.hold))
	}
	v := kept{b.o.pmux(word{def.data}, sel, cases)[0], hold}
	k.done[x] = v
	return v
}

func (b *blaster) block(id rtl.CellID) {
	c := &b.m.Cells[id]
	x := block{cell: id, of: c.Inst.Of}
	for _, n := range c.Inst.Conns {
		p := pin{name: n.Port, dir: n.Dir}
		switch n.Dir {
		case rtl.In:
			p.bits = b.pinned(n.Sig)
		case rtl.Out:
			p.bits = slices.Clone(b.val[n.Sig[0].Net])
		default:
			p.bus = n.Sig
		}
		x.pins = append(x.pins, p)
	}
	b.blocks = append(b.blocks, x)
}

// close puts the logic in the place of the inputs that stood for it. It
// is an error if some bit then depends on itself.
func (n *netlist) close() error {
	if len(n.defs) == 0 {
		return nil
	}
	g := n.g
	h := newGraph(g.limit)
	m := make([]lit, len(g.n))
	busy := make([]bool, len(g.n))
	for i := range m {
		m[i] = none
		if _, held := n.defs[uint32(i)]; g.n[i].kind == kIn && !held {
			h.org = g.n[i].org
			m[i] = h.input()
		}
	}
	m[0] = lit0
	var stack []uint32
	visit := func(root uint32) error {
		stack = append(stack[:0], root)
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			if m[i] != none {
				stack = stack[:len(stack)-1]
				continue
			}
			x := &g.n[i]
			need := [3]lit{x.a, x.b, x.c}
			if x.kind == kIn {
				need = [3]lit{n.defs[i]}
			}
			ready := true
			for _, l := range need {
				if m[l>>1] == none {
					if busy[l>>1] {
						return n.loop(int(l >> 1))
					}
					ready = false
					stack = append(stack, l.node())
				}
			}
			busy[i] = true
			if !ready {
				continue
			}
			if x.kind == kIn {
				m[i] = need[0].onto(m)
			} else {
				m[i] = g.copyNode(h, m, int(i))
			}
			stack = stack[:len(stack)-1]
		}
		return nil
	}
	var err error
	n.roots(func(l *lit) {
		if err == nil {
			err = visit(l.node())
		}
	})
	if err != nil {
		return err
	}
	if h.full() {
		return errLimit
	}
	n.move(h, m)
	n.defs = nil
	return nil
}

func (n *netlist) loop(node int) error {
	c := &n.m.Cells[n.g.n[node].org]
	return fmt.Errorf("a combinational loop through %s", c.Name)
}

// pure reports whether a block may go away if nothing reads it: the
// mapper made it, or knows that it does nothing else.
func (n *netlist) pure(of string) bool {
	return strings.HasPrefix(of, "SB_RAM40_4K") || of == "SB_MAC16"
}

// initLost lists the latches with an initial value, each cell once.
func (n *netlist) initLost() []InitLost {
	var out []InitLost
	last := rtl.CellID(0)
	for i := range n.regs {
		r := &n.regs[i]
		if !r.latch || !r.init.Defined() || r.cell == last {
			continue
		}
		last = r.cell
		c := &n.m.Cells[r.cell]
		out = append(out, InitLost{n.m.Nets[c.Y].Name, c.Srcs})
	}
	return out
}
