package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
)

// bit is a bit of an input.
type bit struct{ input, bit int }

// reset is an input that resets registers.
type reset struct {
	bit
	low   bool
	depth int // registers between the input and the reset
	// weak says that it only acts at a clock edge: see confirmed.
	weak bool
}

// plan is what the design reads. Its indices are the same for every
// builder of the design.
type plan struct {
	cycle  bool // the Cycle encoding loses nothing
	clock  int  // the input that is the clock
	resets []reset
	clears []reset // what may be meant as one, see resets
	pulses []bit   // the asynchronous resets that are inputs
	still  []bit   // those of all asynchronous resets: see still
	seen   []bit   // those of still for which the moment matters
	edge   bool    // every property is a register: see Prop.Edge
	pad    bool    // see ErrPad
	early  bool    // see early
	start  bool    // samples need the inputs of time 0: see origin
	capped bool    // registers may clock or reset each other in a loop
}

// plan looks at the design with every input and state symbolic, and
// decides on the encoding. Cycle is for designs of which this shows that
// it loses nothing; all others get Instant. What has to hold:
//
//  1. One input bit is in every clock, and no unknown value.
//  2. There is no latch. So the state is that of registers and memories,
//     and an instant changes it only by an edge or an asynchronous
//     reset.
//  3. One direction of the clock makes no edge at all, whatever the
//     state: that instant changes nothing, also if it is the first.
//  4. The edges that registers make in the other direction sample no
//     input (early). So the next state is a function of the state and of
//     the inputs before the edge, which are those of a step.
//  5. An asynchronous reset is an input or depends on registers only,
//     and a loaded value depends on registers only. No clock depends on
//     a register with such a reset, and, if there are several inputs,
//     no such reset or value does (races). So between two edges
//     the state depends on the inputs only by which resets were active
//     and which are now: a pulse and the value of the step. If one
//     changes at the very moment of an edge, that is the same as before
//     it (released) or after it (activated), unless seen says that
//     it matters: then the edge has its own value of it.
//  6. No property reads the clock. So every value it has between two
//     edges it has in a step with the inputs of that moment.
//
// A run is then one of the Cycle encoding, with a step for each edge
// that changes the state and the last inputs before it, or, for the
// step of the violation, the inputs of that. Where fewer moments are
// looked at, fewer have to meet the assumptions.
func (b *builder) plan() plan {
	f := b.start(b.in)
	p := plan{
		clock: -1, cycle: len(b.doms) > 0, capped: !b.chained(f),
	}
	need := func(ok bool) { p.cycle = p.cycle && ok }
	// 1.
	several := false
	clocks := map[int]bool{}
	for i := range b.doms {
		in := b.reads(f.level(i))
		maps.Copy(clocks, in)
		for _, in := range slices.Sorted(maps.Keys(in)) {
			several = several || p.clock >= 0 && p.clock != in
			need(!several)
			p.clock = in
			v := &b.s.Inputs[in]
			need(v.Kind != ts.Unknown && b.s.Width(v.Node) == 1)
		}
	}
	need(p.clock >= 0)
	// 2.
	need(len(b.latches) == 0)
	// 3.
	if p.cycle {
		up, down := false, false
		for i := range b.doms {
			at := b.levels(p.clock, i)
			fires := func(from, to ts.Node) bool {
				return !b.s.False(b.s.And(b.s.Not(from), to))
			}
			up = up || fires(at[0], at[1])
			down = down || fires(at[1], at[0])
		}
		need(!up || !down)
	}
	// 4.
	clock := p.clock
	if several {
		clock = -1
	}
	p.early = b.early(f, clock)
	need(!p.early)
	// 5.
	p.pad = b.padded(f)
	none := func(ns ...ts.Node) bool { return len(b.reads(ns...)) == 0 }
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 {
			continue
		}
		r := b.m.Cell(e.cell).Reg
		if r.Reset != rtl.ResetAsync && r.Reset != rtl.ResetLoad {
			continue
		}
		rst := f.active(e.cell)
		in, _, direct := b.direct(rst)
		if direct && !clocks[in.input] {
			p.hold(in)
		} else if !direct {
			b.holds(&p, clocks, rst)
		}
		if r.Reset == rtl.ResetLoad {
			b.holds(&p, clocks, f.sig(r.Load, e.cell, "load"))
		}
		switch {
		case r.Reset == rtl.ResetLoad:
			need(none(rst, f.sig(r.Load, e.cell, "load")))
		case !direct || clocks[in.input]:
			need(none(rst))
		case !slices.Contains(p.pulses, in):
			p.pulses = append(p.pulses, in)
		}
	}
	need(!p.cycle || !b.races(f, p.clock, len(p.pulses) > 1))
	p.seen = b.seen(f, p.still)
	// 6.
	p.edge = len(b.props) > 0
	for _, id := range b.props {
		c := b.m.Cell(id)
		en, a := f.sig(c.S, id, "s"), f.sig(c.A, id, "a")
		need(!b.reads(en, a)[p.clock])
		p.edge = p.edge && b.monitor(c, en, a)
	}
	for _, id := range b.buses() {
		_, conflict := f.tri(id)
		need(!b.reads(conflict)[p.clock])
		p.edge = false
	}
	if b.o.Reset != ResetFree {
		p.resets, p.clears = b.resets(f, p.clock)
	}
	if p.cycle && b.samples {
		p.start = b.late(p)
		reads := b.reads(b.samplesOf(f)...)
		for _, in := range slices.Sorted(maps.Keys(reads)) {
			// The start has another unknown value and level of the clock
			// than the first edge.
			need(!p.start || in != p.clock &&
				b.s.Inputs[in].Kind == ts.Port)
		}
	}
	return p
}

// hold adds an input to p.still.
func (p *plan) hold(in bit) {
	if !slices.Contains(p.still, in) {
		p.still = append(p.still, in)
	}
}

// holds adds the inputs that n depends on, except clocks. They take part
// in an asynchronous reset, which a simulation of a run, where an input
// changes after the edge, does not see change at the edge either.
func (b *builder) holds(p *plan, clocks map[int]bool, n ts.Node) {
	for _, i := range slices.Sorted(maps.Keys(b.reads(n))) {
		v := &b.s.Inputs[i]
		if clocks[i] || v.Kind != ts.Port {
			continue
		}
		for k := range b.s.Width(v.Node) {
			p.hold(bit{input: i, bit: k})
		}
	}
}

// seen returns those of the inputs, which asynchronous resets read, for
// which a change at the very moment of a clock edge may do what no
// change before or after it does. For all others
//
//   - a release at the edge is one before it: it changes no state, as
//     the registers that the input resets have nothing else that sets
//     them without a clock, and the edge does not sample the input;
//   - an activation at the edge is one after it: all else samples what
//     was before the edge in both, and the values that the registers
//     have in between are seen by no clock, reset, latch or assumption.
func (b *builder) seen(f *frame, still []bit) (out []bit) {
	at := b.operands(f, func(int) bool { return true })
	var quick []ts.Node // what notices a value in between
	mixed := map[bit]bool{}
	for i := range b.doms {
		quick = append(quick, f.level(i))
	}
	for i := range b.latches {
		quick = append(quick, f.latch(i))
	}
	for _, id := range b.props {
		c := b.m.Cell(id)
		if c.Kind == rtl.Assume && !b.watches(id) {
			quick = append(quick, f.sig(c.S, id, "s"),
				f.sig(c.A, id, "a"))
		}
	}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 {
			continue
		}
		r := b.m.Cell(e.cell).Reg
		if r.Reset != rtl.ResetAsync && r.Reset != rtl.ResetLoad {
			continue
		}
		rst := f.active(e.cell)
		if _, _, direct := b.direct(rst); !direct {
			quick = append(quick, rst)
		}
		if x := b.mixer(b.within(still, rst)); x.mixes(i) {
			for y := range x.to {
				mixed[y] = true
			}
		}
		if r.Reset == rtl.ResetLoad {
			quick = append(quick, f.sig(r.Load, e.cell, "load"))
		}
	}
	all, reads := b.soft(quick...), b.reads(append(at, quick...)...)
	for _, x := range still {
		if all || reads[x.input] || mixed[x] {
			out = append(out, x)
		}
	}
	return out
}

// within returns those of the inputs that the reset rst depends on.
func (b *builder) within(of []bit, rst ts.Node) (out []bit) {
	x, _, direct := b.direct(rst)
	reads := b.reads(rst)
	for _, y := range of {
		if direct && y == x || !direct && reads[y.input] {
			out = append(out, y)
		}
	}
	return out
}

// samplesOf returns the operands of the samples.
func (b *builder) samplesOf(f *frame) (out []ts.Node) {
	for i, e := range b.elems {
		if e.sample {
			out = append(out, b.sampled(f, i))
		}
	}
	return out
}

// late reports whether a sample may be read before an edge has set it:
// it then has the value of time 0, when the inputs need not be what they
// are at the first edge. After a reset sequence every register that the
// clock itself clocks had an edge.
func (b *builder) late(p plan) bool {
	for _, e := range b.elems {
		if !e.sample {
			continue
		}
		if len(p.resets) == 0 || e.dom < 0 {
			return true
		}
		at := b.levels(p.clock, e.dom)
		if !b.s.False(b.s.And(at[0], at[1])) ||
			!b.s.True(b.s.Or(at[0], at[1])) {
			return true
		}
	}
	return false
}

// soft reports whether nodes depend on a register that can change
// between two clock edges, by an asynchronous reset.
func (b *builder) soft(ns ...ts.Node) bool {
	return b.registers(func(i int) bool {
		if b.elems[i].read >= 0 {
			return false
		}
		r := b.m.Cell(b.elems[i].cell).Reg.Reset
		return r == rtl.ResetAsync || r == rtl.ResetLoad
	}, ns...)
}

// registers reports whether nodes depend on a memory or an element that
// has the property.
func (b *builder) registers(has func(i int) bool, ns ...ts.Node) bool {
	at := map[ts.Node]int{}
	for i, n := range b.regs {
		at[n] = i
	}
	latch := map[ts.Node]bool{}
	for _, n := range b.hold {
		latch[n] = true
	}
	found := false
	b.s.Leaves(func(v *ts.Var, state bool) {
		if i, ok := at[v.Node]; ok {
			found = found || has(i)
		} else if state && !latch[v.Node] {
			found = true
		}
	}, ns...)
	return found
}

// levels returns what a clock edge domain sees while the clock is low
// and while it is high. A negative clock says that there are several.
func (b *builder) levels(clock, dom int) []ts.Node {
	if clock < 0 {
		return []ts.Node{b.start(b.in).level(dom)}
	}
	var out []ts.Node
	for _, v := range []bool{false, true} {
		f := b.start(b.set(b.in, bit{input: clock}, b.s.Bool(v)))
		out = append(out, f.level(dom))
	}
	return out
}

// early reports whether an edge that a register makes, and which comes
// after the one of the clock, samples an input. The input may have
// changed with the clock by then, and the Cycle encoding only changes it
// while the clock is idle.
func (b *builder) early(f *frame, clock int) bool {
	late := make([]bool, len(b.doms))
	for i := range b.doms {
		late[i] = b.registers(func(int) bool { return true },
			b.levels(clock, i)...)
	}
	return len(b.reads(b.operands(f, func(dom int) bool {
		return late[dom]
	})...)) > 0
}

// operands returns what the edges of the clock domains sample.
func (b *builder) operands(f *frame, of func(dom int) bool) []ts.Node {
	is := func(dom int) bool { return dom >= 0 && of(dom) }
	var ns []ts.Node
	mems := map[int]bool{}
	for i := range b.elems {
		if e := &b.elems[i]; !is(e.dom) {
			continue
		} else if e.read < 0 {
			ns = append(ns, f.next(i))
		} else {
			mems[b.memOf[e.cell]] = true
		}
	}
	for i, id := range b.mems {
		for j := range b.m.Cell(id).Mem.Writes {
			mems[i] = mems[i] || is(b.writeDom(i, j))
		}
		if mems[i] {
			b.ports(i, func(name string, x rtl.Sig) {
				ns = append(ns, f.port(i, name, x))
			})
		}
	}
	return ns
}

// races reports whether it matters when between two clock edges an
// asynchronous reset is active: the Cycle encoding has only one moment
// for it, with the clock idle and all of them at once. It matters if the
// reset makes the edge of a derived clock and, with several resets, if
// their order decides what another reset sees.
func (b *builder) races(f *frame, clock int, several bool) bool {
	var ns []ts.Node
	for i := range b.doms {
		ns = append(ns, b.levels(clock, i)...)
	}
	if several {
		for i := range b.elems {
			e := &b.elems[i]
			if e.read >= 0 {
				continue
			}
			r := b.m.Cell(e.cell).Reg
			if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad {
				ns = append(ns, f.active(e.cell))
			}
			if r.Reset == rtl.ResetLoad {
				ns = append(ns, f.sig(r.Load, e.cell, "load"))
			}
		}
	}
	return b.soft(ns...)
}

// padded reports whether a pad that the design drives can change a
// register or latch while the design settles.
func (b *builder) padded(f *frame) bool {
	var ns []ts.Node
	for i := range b.doms {
		ns = append(ns, f.level(i))
	}
	for i := range b.latches {
		ns = append(ns, f.latch(i))
	}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 {
			continue
		}
		r := b.m.Cell(e.cell).Reg
		if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad {
			ns = append(ns, f.active(e.cell))
		}
		if r.Reset == rtl.ResetLoad {
			ns = append(ns, f.sig(r.Load, e.cell, "load"))
		}
	}
	reads := b.reads(ns...)
	for _, id := range slices.Sorted(maps.Keys(b.tris)) {
		if n := b.in[id]; n != 0 && reads[b.s.Expr(n).Lo] {
			return true
		}
	}
	return false
}

// reads returns the inputs that nodes depend on within the instant.
func (b *builder) reads(ns ...ts.Node) map[int]bool {
	out := map[int]bool{}
	b.s.Leaves(func(v *ts.Var, state bool) {
		if !state {
			out[b.s.Expr(v.Node).Lo] = true
		}
	}, ns...)
	return out
}

// direct returns the input bit that a one-bit node is, or is the
// negation of.
func (b *builder) direct(n ts.Node) (in bit, neg, ok bool) {
	e := b.s.Expr(n)
	if e.Op == ts.Not {
		neg, e = true, b.s.Expr(e.A)
	}
	if e.Op == ts.Slice {
		in.bit = e.Lo
		e = b.s.Expr(e.A)
	}
	if e.Op != ts.Input || b.s.Inputs[e.Lo].Kind != ts.Port {
		return in, neg, false
	}
	in.input = e.Lo
	return in, neg, true
}

// monitor reports whether a property only looks at a register that a
// clock edge sets when it sees a violation: it starts at "nothing
// happened". Such a property can be read right after the edge.
func (b *builder) monitor(c *rtl.Cell, en, a ts.Node) bool {
	e := b.s.Expr(a)
	if !b.s.True(en) || e.Op != ts.State {
		return false
	}
	want := rtl.Const("1")
	if c.Kind == rtl.Cover {
		want = "0"
	}
	i := slices.Index(b.regs, a)
	return i >= 0 && b.elems[i].restart && b.elems[i].init == want
}

// watches is monitor for the cell itself, whatever the frame.
func (b *builder) watches(id rtl.CellID) bool {
	f, c := b.start(b.in), b.m.Cell(id)
	return b.monitor(c, f.sig(c.S, id, "s"), f.sig(c.A, id, "a"))
}

// buses returns the tri nets that several cells inside the design
// drive.
func (b *builder) buses() []rtl.NetID {
	var out []rtl.NetID
	for id, ds := range b.tris {
		n := 0
		for _, d := range ds {
			if !d.box {
				n++
			}
		}
		if n > 1 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

// maxDepth bounds the registers of a reset synchronizer.
const maxDepth = 8

// resets finds the inputs that reset registers, directly or through a
// chain of registers. One that an assumption reads is left to it, and
// one that is active at both levels is none (see confirmed too). Any
// input that gives a register a constant at a clock edge is a synchronous
// reset in the IR, a clear in normal operation too, and one that loads a
// register with a signal at any time need not be a reset either. If its
// name does not say reset it is none here, as a proof would leave out all
// runs without it.
func (b *builder) resets(f *frame, clock int) (out, clears []reset) {
	bad, sure := map[bit]bool{}, map[bit]bool{}
	add := func(n ts.Node, async, weak bool) {
		for depth := 0; depth <= maxDepth; depth++ {
			in, neg, ok := b.direct(n)
			if ok {
				if in.input == clock {
					return
				}
				// What goes through a register may be any data, so
				// that way it neither is a reset nor makes one longer.
				_, named := b.called(in)
				sure[in] = sure[in] || async && depth == 0 || named
				depth := depth
				if !named {
					depth = 0
				}
				i := slices.IndexFunc(out, func(r reset) bool {
					return r.bit == in
				})
				switch {
				case i < 0:
					out = append(out, reset{in, neg, depth, weak})
				case out[i].low != neg:
					bad[in] = true
				default:
					out[i].depth = max(out[i].depth, depth)
					out[i].weak = out[i].weak && weak
				}
				return
			}
			// Through a register.
			e := b.s.Expr(n)
			if e.Op == ts.Not {
				neg, e = true, b.s.Expr(e.A)
			}
			at := 0
			q := n
			if neg {
				q = b.s.Not(n)
			}
			if e.Op == ts.Slice {
				at, q = e.Lo, e.A
			}
			i := slices.Index(b.regs, q)
			if i < 0 || b.elems[i].read >= 0 {
				return
			}
			c := b.m.Cell(b.elems[i].cell)
			if len(c.Reg.En) > 0 || c.Reg.Reset != rtl.ResetNone {
				return // it need not follow the input
			}
			n = b.s.Slice(f.sig(c.Reg.D, b.elems[i].cell, "d"), at, 1)
			if neg {
				n = b.s.Not(n)
			}
		}
	}
	for i := 1; i < len(b.m.Cells); i++ {
		c, id := &b.m.Cells[i], rtl.CellID(i)
		if c.Reg != nil && c.Reg.Reset != rtl.ResetNone {
			add(f.active(id), c.Reg.Reset == rtl.ResetAsync ||
				c.Reg.Reset == rtl.ResetLoad &&
					b.setsBit(f.sig(c.Reg.Load, id, "load")),
				c.Reg.Reset == rtl.ResetSync)
		}
		if c.Mem != nil {
			for j, r := range c.Mem.Reads {
				if len(r.Rst) > 0 {
					add(f.sig(r.Rst, id, fmt.Sprintf("read%d.rst", j)),
						false, false)
				}
			}
		}
	}
	folded, both := b.folded(clock)
	for _, r := range folded {
		i := slices.IndexFunc(out, func(o reset) bool {
			return o.bit == r.bit
		})
		if i < 0 {
			out, sure[r.bit] = append(out, r), true
		} else if out[i].low != r.low {
			bad[r.bit] = true
		}
	}
	for _, x := range both {
		bad[x] = true
	}
	assumed := b.support(f)
	all := out
	out = nil
	for _, r := range all {
		switch {
		case bad[r.bit] || assumed[r.input]:
		case sure[r.bit]:
			out = append(out, r)
		default:
			clears = append(clears, r)
		}
	}
	return b.confirmed(f, out), clears
}

// setsBit reports whether a bit of an asynchronous load is a constant. That
// bit is a register with an asynchronous reset.
func (b *builder) setsBit(load ts.Node) bool {
	for k := range b.s.Width(load) {
		x := b.s.Slice(load, k, 1)
		if b.s.True(x) || b.s.False(x) {
			return true
		}
	}
	return false
}

// called returns the name of an input bit in the source and whether it
// says that the bit is a reset. In a record the field says it, and not the
// port, all of which would be resets else.
func (b *builder) called(x bit) (name string, reset bool) {
	v := &b.s.Inputs[x.input]
	n := b.m.Net(b.out.InputNet[x.input])
	path, field, ok := b.d.BitName(n, x.bit)
	if path == n.Name {
		path = ts.BitName(v.Name, x.bit, b.s.Width(v.Node))
	}
	return path, ok && rtl.NamesReset(field)
}

// folded returns the inputs called a reset, other than the clock, that
// reset registers although no register may say so, and those that do it
// at both levels: see infer.Resets.
func (b *builder) folded(clock int) (out []reset, both []bit) {
	var bits []rtl.SigBit
	at := map[rtl.SigBit]bit{}
	for id, n := range b.in {
		if n == 0 {
			continue
		}
		i := b.s.Expr(n).Lo
		if i == clock || b.s.Inputs[i].Kind != ts.Port {
			continue
		}
		for k := range b.s.Width(n) {
			if _, ok := b.called(bit{i, k}); !ok {
				continue
			}
			x := rtl.SigBit{Net: rtl.NetID(id), Bit: k}
			bits, at[x] = append(bits, x), bit{input: i, bit: k}
		}
	}
	level, twice := infer.Resets(b.m, bits)
	for _, x := range bits {
		if high, ok := level[x]; ok {
			out = append(out, reset{at[x], !high, 0, true})
		}
		if twice[x] {
			both = append(both, at[x])
		}
	}
	return out, both
}

// support returns the inputs that the assumptions depend on, now or in
// an earlier step.
func (b *builder) support(f *frame) map[int]bool {
	var todo []ts.Node
	for _, id := range b.props {
		if c := b.m.Cell(id); c.Kind == rtl.Assume {
			todo = append(todo, f.sig(c.A, id, "a"), f.sig(c.S, id, "s"))
		}
	}
	out, seen := map[int]bool{}, map[ts.Node]bool{}
	for len(todo) > 0 {
		var next []ts.Node
		b.s.Leaves(func(v *ts.Var, state bool) {
			if !state {
				out[b.s.Expr(v.Node).Lo] = true
			} else if !seen[v.Node] {
				seen[v.Node] = true
				next = append(next, v.Node)
			}
		}, todo...)
		todo = nil
		for _, n := range next {
			i := slices.Index(b.regs, n)
			if i < 0 || b.elems[i].read >= 0 {
				continue
			}
			todo = append(todo, f.next(i))
			r := b.m.Cell(b.elems[i].cell).Reg
			if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad {
				todo = append(todo, f.active(b.elems[i].cell))
			}
		}
	}
	return out
}

// withBit returns the input word n with one bit replaced.
func (b *builder) withBit(n ts.Node, at int, v ts.Node) ts.Node {
	s, w := b.s, b.s.Width(n)
	var ps []ts.Node
	if at < w-1 {
		ps = append(ps, s.Slice(n, at+1, w-1-at))
	}
	ps = append(ps, v)
	if at > 0 {
		ps = append(ps, s.Slice(n, 0, at))
	}
	return s.Cat(ps...)
}

// set returns the inputs with one of them, or a bit of it, changed.
func (b *builder) set(in []ts.Node, x bit, v ts.Node) []ts.Node {
	in = slices.Clone(in)
	for id, n := range b.in {
		if n == b.s.Inputs[x.input].Node {
			in[id] = b.withBit(in[id], x.bit, v)
		}
	}
	return in
}

// active returns whether a reset input is active.
func (b *builder) activeInput(r reset) ts.Node {
	n := b.s.Slice(b.s.Inputs[r.input].Node, r.bit.bit, 1)
	if r.low {
		n = b.s.Not(n)
	}
	return n
}

func (b *builder) resetInputs(rs []reset) (out []ResetInput) {
	for _, r := range rs {
		name, named := b.called(r.bit)
		out = append(out, ResetInput{Net: b.s.Inputs[r.input].Name,
			Bit: r.bit.bit, Low: r.low, Name: name, Named: named})
	}
	return out
}

// reset adds the reset sequence. started is 1 in the steps after it;
// step returns whether an edge of every clock happens in a step.
func (b *builder) reset(rs []reset, edges []ts.Node) (started ts.Node) {
	s := b.s
	steps := 0
	for _, r := range rs {
		steps = max(steps, r.depth+1)
	}
	b.out.Resets = b.resetInputs(rs)
	b.out.ResetSteps = steps
	started = s.Bool(true)
	if steps == 0 {
		return started
	}
	// Per clock, one bit for each edge that has to come.
	done := s.Bool(true)
	started = b.state("$started", "0", nil, 0)
	for i, e := range edges {
		on := s.Bool(true)
		for k := range steps {
			q := b.state(fmt.Sprintf("$reset%d_%d", i, k), "0", nil, 0)
			next := s.Or(q, s.And(e, on))
			s.SetNext(q, next)
			if on = q; k == steps-1 {
				done = s.And(done, next)
			}
		}
	}
	s.SetNext(started, s.Or(started, done))
	for i, r := range rs {
		on := b.activeInput(r)
		name := b.out.Resets[i].Net
		s.Constraints = append(s.Constraints, ts.Named{
			Name: name + " resets first", Node: s.Or(started, on),
			Srcs: s.Inputs[r.input].Srcs,
		})
		if b.o.Reset == ResetOnce {
			// It may be active for longer than it has to be.
			off := b.state("$released."+
				ts.BitName(name, r.bit.bit,
					s.Width(s.Inputs[r.input].Node)), "0", nil, 0)
			s.SetNext(off, s.Or(off, s.And(started, s.Not(on))))
			b.released[r.bit] = off
			s.Constraints = append(s.Constraints, ts.Named{
				Name: name + " is released",
				Node: s.Not(s.And(off, on)),
				Srcs: s.Inputs[r.input].Srcs,
			})
		}
	}
	return started
}

// cycle builds the Cycle encoding.
func (b *builder) cycle(p plan) (*Model, error) {
	s := b.s
	clock := bit{input: p.clock}
	b.out.Encoding, b.out.Clock = Cycle, s.Inputs[p.clock].Name
	b.out.ClockInputs = []int{p.clock}
	b.out.Clears = b.resetInputs(p.clears)
	b.out.Still, b.out.Begin = b.bitNames(p.seen), b.starts()
	b.out.Flickers = b.flickers()
	started := b.reset(p.resets, []ts.Node{s.Bool(true)})
	low := b.set(b.in, clock, s.Bool(false))
	b.legal()
	in := low
	pulse := map[bit]ts.Node{}
	for _, x := range p.pulses {
		v := &s.Inputs[x.input]
		pulse[x] = b.input(ts.BitName(v.Name, x.bit,
			s.Width(v.Node))+".pulse", 1, ts.Pulse, v.Srcs, 0)
		in = b.set(in, x, pulse[x])
		if off, ok := b.released[x]; ok {
			// Until its release it is active all the time.
			r := p.resets[slices.IndexFunc(p.resets,
				func(r reset) bool { return r.bit == x })]
			on := pulse[x]
			if r.low {
				on = s.Not(on)
			}
			s.Constraints = append(s.Constraints, ts.Named{
				Name: ts.BitName(v.Name, x.bit, s.Width(v.Node)) +
					" has no pulse", Srcs: v.Srcs,
				Node: s.And(s.Not(s.And(off, on)),
					s.Or(on, s.Not(b.activeInput(r)))),
			})
		}
	}
	if p.start {
		b.presample(b.origin(low, p, pulse))
	} else {
		b.presample(low)
	}
	f := b.start(low)
	if len(p.pulses) > 0 {
		g, _ := b.settle(nil, 0, b.start(in))
		f = b.after(g, low)
	}
	always := s.Bool(true)
	idle, _ := b.settle(nil, 0, f)
	// The resets at the moment of the edge and after it.
	at := b.in
	if !b.o.Still {
		b.choose(p)
		at = b.change(p, started)
	}
	high, _ := b.settle(idle, always,
		b.after(idle, b.set(at, clock, always)))
	end, _ := b.settle(high, always,
		b.after(high, b.set(at, clock, s.Bool(false))))
	if !same(idle, high) && !same(high, end) {
		return nil, errCycle // the properties would miss a state
	}
	if p.edge {
		b.properties(end, started, true)
	} else {
		b.properties(idle, started, false)
	}
	b.finish(end, started)
	return b.out, nil
}

// choose lets registers that an asynchronous reset releases at a clock
// edge see it as active or not in what they load. The source says that
// they load with the reset released, but logic that reads the reset too,
// which synthesis may keep, has its old value. Each register has a choice
// of its own, as one may read the input and another what follows it.
//
// If there is logic in front of the reset, what releases it is a change
// of its inputs. Their values after the edge are those of the next
// instant. So they are guessed, and the next instant has to agree; the
// Cycle encoding has no such reset.
func (b *builder) choose(p plan) {
	s, f := b.s, b.start(b.in)
	guess := map[bit]ts.Node{}
	used := map[bit][]ts.Node{}
	var order []bit
	seen := map[string]*release{}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 {
			continue
		}
		if r := b.m.Cell(e.cell).Reg.Reset; r != rtl.ResetAsync &&
			r != rtl.ResetLoad {
			continue
		}
		rst := f.active(e.cell)
		_, low, direct := b.direct(rst)
		at := b.within(p.seen, rst)
		if len(at) == 0 {
			continue
		}
		key := fmt.Sprint(at, direct, low)
		rel := seen[key]
		if rel == nil {
			rel = &release{direct: direct}
			for _, y := range at {
				v := s.Bool(low)
				if !direct && guess[y] == 0 {
					in := &s.Inputs[y.input]
					guess[y] = b.input(ts.BitName(in.Name, y.bit,
						s.Width(in.Node))+".guess", 1, ts.Pulse, in.Srcs, 0)
					order = append(order, y)
				}
				if !direct {
					v = guess[y]
				}
				rel.to = append(rel.to, inputBit{y, v})
			}
			seen[key] = rel
		}
		mixer := b.mixer(at)
		mixes := mixer.mixes(i)
		if !mixes && f.release(rel).loaded(i) == f.loaded(i) {
			continue // it does not read them
		}
		on := b.input(b.m.Net(e.net).Name+".own", 1, ts.Pulse,
			b.m.Cell(e.cell).Srcs, 0)
		own := ownReset{release: rel, on: on}
		if mixes {
			own.mix = &mix{mixer: mixer, name: b.m.Net(e.net).Name,
				srcs: b.m.Cell(e.cell).Srcs, pick: map[string]ts.Node{}}
		}
		b.own[i] = own
		if !direct {
			for _, y := range at {
				used[y] = append(used[y], on)
			}
		}
	}
	for _, x := range order {
		if len(used[x]) == 0 {
			continue
		}
		in := s.Inputs[x.input]
		name := ts.BitName(in.Name, x.bit, s.Width(in.Node))
		on := b.state("$guessed."+name, "0", nil, 0)
		was := b.state("$guess."+name, "0", nil, 0)
		s.SetNext(on, s.OrAll(used[x]...))
		s.SetNext(was, guess[x])
		s.Constraints = append(s.Constraints, ts.Named{
			Name: name + " is as guessed", Srcs: in.Srcs,
			Node: s.Or(s.Not(on),
				s.Eq(was, s.Slice(in.Node, x.bit, 1))),
		})
	}
}

// inputBit is an input bit and a value.
type inputBit struct {
	bit
	v ts.Node
}

// release is what releases a reset without a clock: the input that it is
// or the inputs of the logic in front of it, with their new values.
type release struct {
	to     []inputBit
	direct bool
}

// ownReset is the reset of a register without a clock. While on is 1 the
// register loads what it does with the reset released.
type ownReset struct {
	*release
	on  ts.Node
	mix *mix // nil if it sees all of it at once
}

// release returns the frame with the inputs that r says.
func (f *frame) release(r *release) *frame {
	g := f.released[r]
	if g == nil {
		in := f.in
		for _, x := range r.to {
			in = f.b.set(in, x.bit, x.v)
		}
		g = f.b.frame(in, f.elem, f.hold, f.mem)
		if f.released == nil {
			f.released = map[*release]*frame{}
		}
		f.released[r] = g
	}
	return g
}

// change returns the inputs with other values for the resets that change
// at the clock edge itself.
func (b *builder) change(p plan, started ts.Node) []ts.Node {
	s, in := b.s, b.in
	for _, x := range p.seen {
		v := &s.Inputs[x.input]
		name := ts.BitName(v.Name, x.bit, s.Width(v.Node)) + ".edge"
		y := b.input(name, 1, ts.Pulse, v.Srcs, 0)
		was := s.Slice(v.Node, x.bit, 1)
		in = b.set(in, x, y)
		i := slices.IndexFunc(p.resets, func(r reset) bool {
			return r.bit == x
		})
		if i < 0 {
			continue
		}
		// The reset sequence says what it is: see reset.
		free := started
		if off, ok := b.released[x]; ok {
			on := y
			if p.resets[i].low {
				on = s.Not(y)
			}
			free = s.And(started, s.Not(on))
			s.SetNext(off, s.Or(s.States[s.Expr(off).Lo].Next, free))
		}
		s.Constraints = append(s.Constraints, ts.Named{
			Name: name, Srcs: v.Srcs, Node: s.Or(free, s.Eq(y, was)),
		})
	}
	return in
}

// origin returns the inputs at time 0, which samples see: those that
// they read may be other ones than in the first step, whose values are
// those at the edge. The level of an asynchronous reset is one of the
// two that the first step has for it.
func (b *builder) origin(low []ts.Node, p plan,
	pulse map[bit]ts.Node,
) []ts.Node {
	s, first := b.s, b.firstStep()
	in := slices.Clone(low)
	reads := b.reads(b.samplesOf(b.start(low))...)
	for id, n := range b.in {
		if n == 0 {
			continue
		}
		i := s.Expr(n).Lo
		if !reads[i] {
			continue
		}
		v, net := s.Inputs[i], b.m.Net(rtl.NetID(id))
		w := s.Width(n)
		x := b.input(v.Name+".start", w, ts.Start, v.Srcs, 0)
		in[id] = x
		need := []ts.Node{b.inType(x, net.Type)}
		for j := range w {
			at := bit{input: i, bit: j}
			now, was := s.Slice(n, j, 1), s.Slice(x, j, 1)
			first := slices.ContainsFunc(p.resets, func(r reset) bool {
				return r.bit == at
			})
			if m, ok := pulse[at]; ok && !first {
				need = append(need, s.Or(s.Eq(was, now), s.Eq(was, m)))
			} else if slices.Contains(p.pulses, at) || first {
				need = append(need, s.Eq(was, now))
			}
		}
		s.Constraints = append(s.Constraints, ts.Named{
			Name: v.Name + " starts", Srcs: v.Srcs,
			Node: s.Or(s.Not(first), s.AndAll(need...)),
		})
	}
	return in
}

// presample gives the samples the values that they have in the first
// step: the operands' at time 0, when the inputs are in.
func (b *builder) presample(in []ts.Node) {
	if !b.samples {
		return
	}
	s := b.s
	first := b.firstStep()
	f := b.start(in)
	begin := slices.Clone(b.regs)
	for i, e := range b.elems {
		if e.sample {
			begin[i] = s.Ite(first, b.sampled(f, i), b.regs[i])
		}
	}
	b.begin = begin
}

// sampled returns the D operand of a register.
func (b *builder) sampled(f *frame, i int) ts.Node {
	id := b.elems[i].cell
	return f.sig(b.m.Cell(id).Reg.D, id, "d")
}

// after returns the state of a settled frame with other inputs.
func (b *builder) after(f *frame, in []ts.Node) *frame {
	hold := make([]ts.Node, len(b.latches))
	for i, id := range b.latches {
		hold[i] = f.net(b.m.Cell(id).Y)
	}
	return b.frame(in, f.elem, hold, f.mem)
}

// instant builds the Instant encoding.
func (b *builder) instant(p plan) *Model {
	s := b.s
	b.out.Encoding = Instant
	b.out.Early = p.early || len(b.latches) > 0
	b.out.Clears = b.resetInputs(p.clears)
	b.out.Still, b.out.Begin = b.bitNames(p.seen), b.starts()
	b.out.Flickers = b.flickers()
	if !b.o.Still {
		b.choose(p)
	}
	b.presample(b.in)
	f := b.start(b.in)
	prev := &remembered{frame: f, ports: map[portKey]ts.Node{}}
	// What is remembered does not matter in the first step.
	keep := func(name string, w int) ts.Node {
		return b.state("$before."+name, rtl.Fill(w, rtl.Zero), nil, 0)
	}
	for i := range b.doms {
		prev.levels = append(prev.levels, keep(fmt.Sprintf("clk%d", i), 1))
	}
	for _, e := range b.elems {
		n := ts.Node(0)
		if net := b.m.Net(e.net); e.read < 0 {
			n = keep(net.Name, net.Width)
		}
		prev.nexts = append(prev.nexts, n)
	}
	type operand struct {
		key portKey
		sig rtl.Sig
	}
	var ops []operand
	for i, id := range b.mems {
		b.ports(i, func(name string, x rtl.Sig) {
			k := portKey{i, name}
			prev.ports[k] = keep(b.m.Cell(id).Name+"."+name, x.Width())
			ops = append(ops, operand{k, x})
		})
	}
	// No edge comes in the first instant: a change from an unknown
	// level is none.
	first := b.firstStep()
	b.legal()
	end, edges := b.settle(prev, s.Not(first), f)
	if b.o.Still {
		b.still(p.still, edges)
	}
	for i, n := range prev.levels {
		s.SetNext(n, end.level(i))
	}
	for i, n := range prev.nexts {
		if n != 0 {
			s.SetNext(n, end.next(i))
		}
	}
	for _, x := range ops {
		s.SetNext(prev.ports[x.key], end.port(x.key.mem, x.key.name, x.sig))
	}
	// The clocks that only inputs make have an edge whatever the state.
	var free []ts.Node
	clocks := map[int]bool{}
	for i := range b.doms {
		maps.Copy(clocks, b.reads(f.level(i)))
		if b.fromInputs(f.level(i)) {
			free = append(free, edges[i])
			s.Fairness = append(s.Fairness, ts.Named{
				Name: fmt.Sprintf("clock %d ticks", i), Node: edges[i],
			})
		}
	}
	b.out.ClockInputs = slices.Sorted(maps.Keys(clocks))
	if len(free) == 0 {
		free = []ts.Node{s.Bool(true)}
	}
	started := b.reset(p.resets, free)
	b.properties(end, started, false)
	b.out.Ticks = s.Fairness
	if len(s.Justice) == 0 {
		s.Fairness = nil
	}
	b.finish(end, started)
	return b.out
}

func (b *builder) bitNames(in []bit) (out []string) {
	for _, x := range in {
		v := b.s.Inputs[x.input]
		out = append(out, ts.BitName(v.Name, x.bit, b.s.Width(v.Node)))
	}
	return out
}

// still says that the input bits, which are asynchronous resets, change
// just before or after a clock edge and not at the same moment.
func (b *builder) still(in []bit, edges []ts.Node) {
	s := b.s
	for _, x := range in {
		v := s.Inputs[x.input]
		now := s.Slice(v.Node, x.bit, 1)
		name := ts.BitName(v.Name, x.bit, s.Width(v.Node))
		was := b.state("$before."+name, "0", nil, 0)
		s.SetNext(was, now)
		s.Constraints = append(s.Constraints, ts.Named{
			Name: name + " keeps its value at an edge", Srcs: v.Srcs,
			Node: s.Not(s.And(s.OrAll(edges...), s.Xor(was, now))),
		})
	}
}

// fromInputs reports whether n depends on inputs only.
func (b *builder) fromInputs(n ts.Node) bool {
	ok := true
	b.s.Leaves(func(v *ts.Var, state bool) {
		ok = ok && !state && v.Kind != ts.Unknown
	}, n)
	return ok
}

// ports calls f for the operands of a memory that an edge samples.
func (b *builder) ports(i int, f func(name string, x rtl.Sig)) {
	m := b.m.Cell(b.mems[i]).Mem
	for j := range m.Reads {
		r, n := &m.Reads[j], fmt.Sprintf("read%d.", j)
		if len(r.Clock) == 0 {
			continue
		}
		f(n+"addr", r.Addr)
		if len(r.En) > 0 {
			f(n+"en", r.En)
		}
		if len(r.Rst) > 0 {
			f(n+"rst", r.Rst)
		}
	}
	if b.words[i] == nil {
		return
	}
	for j := range m.Writes {
		w, n := &m.Writes[j], fmt.Sprintf("write%d.", j)
		f(n+"addr", w.Addr)
		f(n+"data", w.Data)
		f(n+"en", w.En)
	}
}

// properties reads the property cells in the settled frame f. With edge
// f is the design after the clock edge of the step.
func (b *builder) properties(f *frame, started ts.Node, edge bool) {
	s := b.s
	live := b.justice(f)
	add := func(p Prop, bad ts.Node) {
		p.Edge, p.Live = edge, -1
		if i, ok := live[p.Name]; ok && p.Kind == rtl.Assert {
			p.Live = i
		}
		b.out.PropInfo = append(b.out.PropInfo, p)
		s.Props = append(s.Props, ts.Prop{
			Name: p.Name, Cover: p.Kind == rtl.Cover,
			Bad: s.And(started, bad), Srcs: p.Srcs,
		})
	}
	for _, id := range b.props {
		c := b.m.Cell(id)
		en, a := f.sig(c.S, id, "s"), f.sig(c.A, id, "a")
		p := Prop{Name: c.Name, Kind: rtl.Assert, Srcs: c.Srcs,
			Meta: c.Meta}
		_, restrict := c.Attr(rtl.AttrRestrict)
		switch top := b.outer[c.Name]; {
		case c.Kind == rtl.Cover:
			p.Kind = rtl.Cover
			add(p, s.And(en, a))
		case c.Kind == rtl.Assume && top:
			ok := s.Or(s.Not(en), a)
			if edge || b.watches(id) {
				// A monitor has not begun before the reset is over.
				ok = s.Or(s.Not(started), ok)
			}
			b.out.Assumes++
			s.Constraints = append(s.Constraints,
				ts.Named{Name: c.Name, Node: ok, Srcs: c.Srcs})
		case c.Kind == rtl.Assume && restrict:
		default:
			_, inner := c.Attr(rtl.AttrInner)
			p.Assumed = c.Kind == rtl.Assume || inner
			add(p, s.And(en, s.Not(a)))
		}
	}
	for _, id := range b.buses() {
		_, conflict := f.tri(id)
		n := b.m.Net(id)
		add(Prop{
			Name: n.Name + ".drivers", Kind: rtl.Assert, Srcs: n.Srcs,
			Bus: n.Name,
		}, conflict)
	}
	for _, name := range b.o.Watch {
		if net := b.m.FindNet(name); net != 0 {
			s.Outputs = append(s.Outputs, ts.Named{
				Name: name, Node: f.sig(b.m.Sig(net), 0, ""),
			})
		}
	}
	if len(b.unsettled) > 0 {
		b.out.PropInfo = append(b.out.PropInfo, Prop{
			Name: "$settles", Kind: rtl.Assert, Settles: true, Live: -1,
		})
		s.Props = append(s.Props, ts.Prop{
			Name: "$settles", Bad: s.OrAll(b.unsettled...),
		})
	}
	b.out.Alive = len(s.Props)
	s.Props = append(s.Props, ts.Prop{
		Name: "$alive", Cover: true, Bad: started,
	})
}

// justice adds the conditions of infinite counterexamples and returns
// their indices by the name of the property.
func (b *builder) justice(f *frame) map[string]int {
	out := map[string]int{}
	for i := 1; i < len(b.m.Nets); i++ {
		n := &b.m.Nets[i]
		if _, ok := n.Attr(rtl.AttrAlive); !ok {
			continue
		}
		name := strings.TrimSuffix(n.Name, rtl.AliveSuffix)
		out[name] = len(b.s.Justice)
		b.s.Justice = append(b.s.Justice, ts.Named{
			Name: name, Srcs: n.Srcs,
			Node: f.sig(b.m.Sig(rtl.NetID(i)), 0, ""),
		})
	}
	return out
}

// finish makes the state of f the next state.
func (b *builder) finish(f *frame, started ts.Node) {
	s := b.s
	for i, e := range b.elems {
		n := f.elem[i]
		if e.restart && e.init.Defined() {
			n = s.Ite(started, n, s.Const(e.init))
		}
		s.SetNext(b.regs[i], n)
	}
	for i, id := range b.latches {
		s.SetNext(b.hold[i], f.net(b.m.Cell(id).Y))
	}
	for i, ws := range b.words {
		if len(b.m.Cell(b.mems[i]).Mem.Writes) == 0 {
			continue
		}
		for a, w := range ws {
			s.SetNext(w, f.mem[i][a])
		}
	}
}
