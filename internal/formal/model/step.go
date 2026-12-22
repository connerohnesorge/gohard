package model

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// bit is a bit of an input.
type bit struct{ input, bit int }

// reset is an input that resets registers.
type reset struct {
	bit
	low   bool
	depth int // registers between the input and the reset
}

// plan is what the design reads. Its indices are the same for every
// builder of the design.
type plan struct {
	cycle  bool // the Cycle encoding loses nothing
	clock  int  // the input that is the clock
	resets []reset
	reset  map[rtl.NetID]bool // what resets reaches: see never
	pulses []bit              // the asynchronous resets that are inputs
	edge   bool               // every property is a register: see Prop.Edge
	pad    bool               // see ErrPad
	early  bool               // see early
	capped bool               // registers may clock or reset each other in a loop
}

// plan looks at the design with every input and state symbolic.
func (b *builder) plan() plan {
	f := b.start(b.in)
	p := plan{
		clock: -1, cycle: len(b.doms) > 0, capped: !b.chained(f),
	}
	need := func(ok bool) { p.cycle = p.cycle && ok }
	several := false
	for i := range b.doms {
		for _, in := range slices.Sorted(maps.Keys(b.reads(f.level(i)))) {
			several = several || p.clock >= 0 && p.clock != in
			need(!several)
			p.clock = in
			v := &b.s.Inputs[in]
			need(v.Kind != ts.Unknown && b.s.Width(v.Node) == 1)
		}
	}
	need(p.clock >= 0)
	p.pad = b.padded(f)
	// only reports whether nodes read no input but the clock.
	only := func(clock bool, ns ...ts.Node) bool {
		for in := range b.reads(ns...) {
			if !clock || in != p.clock {
				return false
			}
		}
		return true
	}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 {
			continue
		}
		r := b.m.Cell(e.cell).Reg
		switch r.Reset {
		case rtl.ResetAsync:
			rst := f.active(e.cell)
			if in, _, ok := b.direct(rst); ok && in.input != p.clock {
				if !slices.Contains(p.pulses, in) {
					p.pulses = append(p.pulses, in)
				}
			} else {
				need(only(false, rst))
			}
		case rtl.ResetLoad:
			need(only(false, f.active(e.cell),
				f.sig(r.Load, e.cell, "load")))
		}
	}
	for i := range b.latches {
		need(only(true, f.latch(i)))
	}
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
		p.resets, p.reset = b.resets(f, p.clock)
	}
	clock := p.clock
	if several {
		clock = -1
	}
	p.early = b.early(f, clock)
	need(!p.early)
	if p.cycle && len(p.pulses) > 0 && b.o.Reset != ResetOnce {
		need(!b.races(f, p.clock, len(p.pulses) > 1))
	}
	return p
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
	is := func(dom int) bool { return dom >= 0 && late[dom] }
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
	return len(b.reads(ns...)) > 0
}

// races reports whether it matters when between two clock edges an
// asynchronous reset is active: the Cycle encoding has only one moment
// for it, with the clock idle and all of them at once. It matters if the
// reset makes the edge of a derived clock and, with several resets, if
// their order decides what a latch or another reset sees. For latches
// that are open after the edge see cycle.
func (b *builder) races(f *frame, clock int, several bool) bool {
	var ns []ts.Node
	for i := range b.doms {
		ns = append(ns, b.levels(clock, i)...)
	}
	if several {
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
// so is one that is active at both levels. nets are the registers and
// latches that they reset.
func (b *builder) resets(f *frame, clock int) (out []reset,
	nets map[rtl.NetID]bool,
) {
	bad := map[bit]bool{}
	by := map[rtl.NetID]bit{}
	add := func(net rtl.NetID, n ts.Node) {
		for depth := 0; depth <= maxDepth; depth++ {
			in, neg, ok := b.direct(n)
			if ok {
				if in.input == clock {
					return
				}
				by[net] = in
				i := slices.IndexFunc(out, func(r reset) bool {
					return r.bit == in
				})
				switch {
				case i < 0:
					out = append(out, reset{in, neg, depth})
				case out[i].low != neg:
					bad[in] = true
				default:
					out[i].depth = max(out[i].depth, depth)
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
			n = b.s.Slice(f.sig(c.Reg.D, b.elems[i].cell, "d"), at, 1)
			if neg {
				n = b.s.Not(n)
			}
		}
	}
	for i := 1; i < len(b.m.Cells); i++ {
		c, id := &b.m.Cells[i], rtl.CellID(i)
		if c.Reg != nil && c.Reg.Reset != rtl.ResetNone {
			add(c.Y, f.active(id))
		}
		if c.Mem != nil {
			for j, r := range c.Mem.Reads {
				if len(r.Rst) > 0 {
					add(r.Data, f.sig(r.Rst, id,
						fmt.Sprintf("read%d.rst", j)))
				}
			}
		}
	}
	assumed := b.support(f)
	nets = map[rtl.NetID]bool{}
	for net, in := range by {
		nets[net] = !bad[in] && !assumed[in.input]
	}
	return slices.DeleteFunc(out, func(r reset) bool {
		return bad[r.bit] || assumed[r.input]
	}), nets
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

// reset adds the reset sequence. started is 1 in the steps after it;
// step returns whether an edge of every clock happens in a step.
func (b *builder) reset(rs []reset, edges []ts.Node) (started ts.Node) {
	s := b.s
	steps := 0
	for _, r := range rs {
		steps = max(steps, r.depth+1)
		v := &s.Inputs[r.input]
		b.out.Resets = append(b.out.Resets,
			ResetInput{Net: v.Name, Bit: r.bit.bit, Low: r.low})
	}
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
			s.Constraints = append(s.Constraints, ts.Named{
				Name: name + " is released",
				Node: s.Not(s.And(started, on)),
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
	started := b.reset(p.resets, []ts.Node{s.Bool(true)})
	low := b.set(b.in, clock, s.Bool(false))
	b.legal()
	b.presample(low)
	f := b.start(low)
	if len(p.pulses) > 0 && b.o.Reset != ResetOnce {
		in := low
		for _, x := range p.pulses {
			v := &s.Inputs[x.input]
			in = b.set(in, x, b.input(ts.BitName(v.Name, x.bit,
				s.Width(v.Node))+".pulse", 1, ts.Pulse, v.Srcs, 0))
		}
		g, _ := b.settle(nil, 0, b.start(in))
		f = b.after(g, low)
	}
	always := s.Bool(true)
	idle, _ := b.settle(nil, 0, f)
	high, _ := b.settle(idle, always,
		b.after(idle, b.set(b.in, clock, always)))
	end, _ := b.settle(high, always, b.after(high, low))
	if !same(idle, high) && !same(high, end) {
		return nil, errCycle // the properties would miss a state
	}
	if len(p.pulses) > 0 && b.o.Reset != ResetOnce {
		// A latch that is open after the edge sees a reset then, which
		// it would not see while the clock is idle.
		g := b.start(b.set(b.in, clock,
			s.Bool(!same(idle, high))))
		for i := range b.latches {
			if b.soft(g.latch(i)) {
				return nil, errCycle
			}
		}
	}
	if p.edge {
		b.properties(end, started, true)
	} else {
		b.properties(idle, started, false)
	}
	b.finish(end, started)
	return b.out, nil
}

// presample gives the samples the values that they have in the first
// step: the inputs have their first values from the start, so those are
// the operands' before the first edge.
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
	b.out.Encoding, b.out.Early = Instant, p.early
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
			if edge {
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
