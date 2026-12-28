package model

import (
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// maxMixed bounds the signals that are worked out again for one register;
// beyond it a signal has any value.
const maxMixed = 32

// arrival says when a bit follows the inputs that release a reset. Every
// signal takes one delta cycle, so what a process reads both from the
// input and from a signal, or from signals on ways of different length,
// may be new and old at once.
type arrival struct {
	min, max int
	some     bool // it depends on them at all
	// loose says that min and max may not be exact: a port takes no
	// delta cycle, and a loop has no end.
	loose bool
}

func (a arrival) exact() bool { return !a.loose && a.min == a.max }

func (a arrival) join(x arrival) arrival {
	if !a.some {
		return x
	}
	if !x.some {
		return a
	}
	return arrival{min(a.min, x.min), max(a.max, x.max), true,
		a.loose || x.loose}
}

// mixer finds what a register may load at the edge at which its own
// asynchronous reset is released, if it sees that at different times.
type mixer struct {
	b    *builder
	to   map[bit]bool
	memo map[rtl.SigBit]arrival
	open map[rtl.SigBit]bool
	// all: every input counts, and every register too.
	all bool
}

func (b *builder) mixer(to []bit) *mixer {
	key := fmt.Sprint(to)
	if x := b.mixers[key]; x != nil {
		return x
	}
	x := &mixer{b: b, to: map[bit]bool{},
		memo: map[rtl.SigBit]arrival{}, open: map[rtl.SigBit]bool{}}
	for _, y := range to {
		x.to[y] = true
	}
	b.mixers[key] = x
	return x
}

// signal reports whether the net is assigned like a signal, and not in
// the middle of an expression.
func (b *builder) signal(n rtl.NetID) bool {
	switch b.drv[n].kind {
	case byAssign, byLatch, byTri:
		return true
	}
	return b.drv[n].loop >= 0
}

// at returns when a bit follows the inputs.
func (x *mixer) at(n rtl.SigBit) arrival {
	if n.Net == 0 {
		return arrival{}
	}
	if a, ok := x.memo[n]; ok {
		return a
	}
	if x.open[n] {
		return arrival{some: true, loose: true}
	}
	b := x.b
	d := &b.drv[n.Net]
	if d.kind == byInput {
		in := bit{input: b.s.Expr(b.in[n.Net]).Lo, bit: n.Bit}
		return arrival{some: x.all || x.to[in]}
	}
	if d.kind == byElem {
		return arrival{some: x.all}
	}
	x.open[n] = true
	var a arrival
	x.b.from(n, func(r rtl.SigBit) { a = a.join(x.at(r)) })
	delete(x.open, n)
	if a.some && b.signal(n.Net) {
		a.min, a.max = a.min+1, a.max+1
		a.loose = a.loose || d.kind != byAssign || d.loop >= 0 ||
			b.ported(n.Net)
	}
	x.memo[n] = a
	return a
}

// flickers returns the names of registers whose asynchronous reset or load
// may be active for a moment while signals follow a change of others: with
// b <= a, a reset by "b = '1' and a = '0'" is when a falls. The model has
// no such moment.
func (b *builder) flickers() (names []string) {
	x := &mixer{b: b, all: true, memo: map[rtl.SigBit]arrival{},
		open: map[rtl.SigBit]bool{}}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 || e.restart {
			continue
		}
		r := b.m.Cell(e.cell).Reg
		if (r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad) &&
			!x.whole(x.signals(r.Rst.Bits())) {
			names = append(names, b.m.Net(e.net).Name)
		}
	}
	return names
}

// ported reports whether the net may be a port of an instance: a signal
// of one counts too, as nothing depends on telling them apart.
func (b *builder) ported(n rtl.NetID) bool {
	name := b.m.Net(n).Name
	for i := range len(name) {
		if name[i] == '.' {
			return true
		}
	}
	return false
}

// from calls f for the bits that the driver of a bit reads.
func (b *builder) from(n rtl.SigBit, f func(rtl.SigBit)) {
	all := func(ss ...rtl.Sig) {
		for _, s := range ss {
			for _, r := range s.Bits() {
				f(r)
			}
		}
	}
	d := &b.drv[n.Net]
	switch d.kind {
	case byAssign:
		f(b.target(n.Net, n.Bit))
	case byTri:
		for _, t := range b.tris[n.Net] {
			if !t.box {
				c := b.m.Cell(t.cell)
				all(c.A, c.S)
			}
		}
	case byLatch:
		r := b.m.Cell(d.cell).Reg
		all(r.D, r.En, r.Rst)
	case byRead:
		all(b.m.Cell(d.cell).Mem.Reads[d.idx].Addr)
	case byCell:
		c := b.m.Cell(d.cell)
		switch c.Kind {
		case rtl.Not, rtl.And, rtl.Or, rtl.Xor, rtl.Mux:
			c.Inputs(func(_ string, s *rtl.Sig) {
				if bits := s.Bits(); len(bits) == b.m.Net(c.Y).Width {
					f(bits[n.Bit])
				} else {
					all(*s)
				}
			})
		default:
			c.Inputs(func(_ string, s *rtl.Sig) { all(*s) })
		}
	}
}

// signals returns the signals and inputs that the logic of a process
// reads for the bits: all that follow the inputs.
func (x *mixer) signals(from []rtl.SigBit) (out []rtl.SigBit) {
	done := map[rtl.SigBit]bool{}
	for len(from) > 0 {
		n := from[len(from)-1]
		from = from[:len(from)-1]
		if done[n] || !x.at(n).some {
			continue
		}
		done[n] = true
		if k := x.b.drv[n.Net].kind; k == byInput || k == byElem ||
			x.b.signal(n.Net) {
			out = append(out, n)
			continue
		}
		x.b.from(n, func(r rtl.SigBit) { from = append(from, r) })
	}
	return out
}

// whole reports whether the bits, read in one process, are all old or all
// new.
func (x *mixer) whole(bits []rtl.SigBit) bool {
	first := arrival{}
	for i, n := range bits {
		a := x.at(n)
		if i == 0 {
			first = a
		}
		if len(bits) > 1 && (!a.exact() || a != first) {
			return false
		}
	}
	return len(bits) != 1 || x.two(bits[0])
}

// two reports whether a bit only has its old value and its new one, and
// none in between. It gives up on a long way.
func (x *mixer) two(n rtl.SigBit) bool {
	for range maxMixed {
		if x.at(n).exact() || x.b.drv[n.Net].kind == byInput {
			return true
		}
		if x.b.drv[n.Net].loop >= 0 {
			return false
		}
		var from []rtl.SigBit
		x.b.from(n, func(r rtl.SigBit) { from = append(from, r) })
		from = x.signals(from)
		if len(from) != 1 {
			return x.whole(from)
		}
		n = from[0]
	}
	return false
}

// loadsFrom returns the bits that a register loads, or loads by.
func (b *builder) loadsFrom(elem int) (out []rtl.SigBit) {
	r := b.m.Cell(b.elems[elem].cell).Reg
	return append(r.D.Bits(), r.En.Bits()...)
}

// mixes reports whether the register may see a part of the change only.
func (x *mixer) mixes(elem int) bool {
	return !x.whole(x.signals(x.b.loadsFrom(elem)))
}

// mix is what the choices of one register need. The choices are inputs,
// the same ones in all frames.
type mix struct {
	*mixer
	name  string
	srcs  []rtl.Span
	pick  map[string]ts.Node
	count int // of regions in one frame
}

// choice returns the input called key.
func (m *mix) choice(key string) ts.Node {
	n, ok := m.pick[key]
	if !ok {
		n = m.b.input(m.name+"."+key+".own", 1, ts.Pulse, m.srcs, 0)
		m.pick[key] = n
	}
	return n
}

// region is a process at the moment at which it reads signals: old and
// now are the design before and after the change. Within a process a
// signal has one value.
type region struct {
	*mix
	path     string
	old, now *frame
	vals     map[rtl.SigBit]ts.Node
	fresh    ts.Node // the inputs are new
	level    []ts.Node
}

// mixed returns the frame in which logic sees some signals as in old and
// others as in now. The inputs are new if fresh is.
func (m *mix) mixed(old, now *frame, path string, fresh ts.Node) *frame {
	in := old.in
	for i := range now.in {
		if now.in[i] != old.in[i] {
			if &in[0] == &old.in[0] {
				in = append([]ts.Node(nil), old.in...)
			}
			in[i] = m.b.s.Ite(fresh, now.in[i], old.in[i])
		}
	}
	g := m.b.frame(in, old.elem, old.hold, old.mem)
	g.view = &region{mix: m, path: path, old: old, now: now,
		vals: map[rtl.SigBit]ts.Node{}, fresh: fresh,
		level: []ts.Node{fresh}}
	return g
}

// see returns the value of a bit of a signal in the region, 0 if it does
// not follow the inputs.
func (r *region) see(n rtl.SigBit) ts.Node {
	if n.Net == 0 || !r.b.signal(n.Net) {
		return 0
	}
	a := r.at(n)
	if !a.some {
		return 0
	}
	v, ok := r.vals[n]
	if !ok {
		v = r.value(n, a)
		r.vals[n] = v
	}
	return v
}

func (r *region) value(n rtl.SigBit, a arrival) ts.Node {
	s := r.b.s
	one := single(n)
	old, now := r.old.sig(one, 0, ""), r.now.sig(one, 0, "")
	key := fmt.Sprintf("%s%s", r.path, ts.BitName(r.b.m.Net(n.Net).Name,
		n.Bit, r.b.m.Net(n.Net).Width))
	switch {
	case a.exact():
		// Signals that take the same time change together, and not
		// before those that take less.
		for i := len(r.level); i <= a.min; i++ {
			r.level = append(r.level, s.And(r.level[i-1],
				r.choice(fmt.Sprintf("%s%d", r.path, i))))
		}
		return s.Ite(r.level[a.min], now, old)
	case r.two(n):
		return s.Ite(r.choice(key), now, old)
	case r.count >= maxMixed || r.b.drv[n.Net].loop >= 0:
		return r.choice(key + ".any")
	}
	// It may have a value that is neither while it settles.
	r.count++
	g := r.mixed(r.old, r.now, key+"/", r.choice(key))
	switch d := &r.b.drv[n.Net]; d.kind {
	case byAssign:
		return g.sig(single(r.b.target(n.Net, n.Bit)), 0, "")
	default:
		return s.Slice(g.drive(n.Net), n.Bit, 1)
	}
}

// mixed returns what the register may load while it sees its reset as
// released, the last inputs of r, but not all that follows it yet.
func (f *frame) mixed(o ownReset, elem int) ts.Node {
	o.mix.count = 0
	return o.mix.mixed(f, f.release(o.release), "",
		f.b.s.Bool(true)).loaded(elem)
}
