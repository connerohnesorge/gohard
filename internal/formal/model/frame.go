package model

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// driver says what gives a net its value.
type driver struct {
	kind driverKind
	cell rtl.CellID // cell, latch, asynchronous read
	idx  int        // element, latch or read port
	loop int        // index in groups, -1 if it is in none
}

type driverKind uint8

const (
	byNothing driverKind = iota // x
	byInput                     // a port or an output of a box
	byElem                      // a register or a clocked read port
	byLatch
	byCell
	byRead // an asynchronous read port
	byTri
	byAssign
)

// triDriver is what one cell drives on a tri net.
type triDriver struct {
	cell  rtl.CellID
	at    int // the lowest bit of the net it drives
	from  int // the bit of its data there
	width int
	box   bool // an instance without a body: it may drive anything
}

// ref is a resolved bit: a constant 0 or 1 (net 0), a bit of a net, or,
// if undef is set, one that has no driver or is assigned an x.
type ref struct {
	net   rtl.NetID
	bit   int
	c     rtl.Bit
	undef bool
}

// target returns the bit that an assigned bit is connected to.
func (b *builder) target(n rtl.NetID, bit int) rtl.SigBit {
	if b.assign[n] == nil {
		b.assign[n] = b.m.Nets[n].Assign.Bits()
	}
	return b.assign[n][bit]
}

// resolve follows assignments from a bit of a net. Unlike rtl.Resolver
// it keeps the net that is assigned an x, so that all who read that net
// see the same unknown bit (docs/semantics.md, Q1).
func (b *builder) resolve(n rtl.NetID, bit int) ref {
	start := ref{net: n, bit: bit}
	for steps := 0; b.drv[n].kind == byAssign; steps++ {
		x := b.target(n, bit)
		switch {
		case x.Net == 0 && x.Const.Defined():
			return ref{c: x.Const}
		case x.Net == 0:
			return ref{net: n, bit: bit, undef: true}
		case steps > b.assigned:
			return b.loop(start)
		}
		n, bit = x.Net, x.Bit
	}
	return ref{net: n, bit: bit, undef: b.drv[n].kind == byNothing}
}

// loop returns the least bit of the loop of assignments that start
// leads to, the same one for every reader.
func (b *builder) loop(start ref) ref {
	next := func(r ref) ref {
		x := b.target(r.net, r.bit)
		return ref{net: x.Net, bit: x.Bit}
	}
	slow, fast := next(start), next(next(start))
	for slow != fast {
		slow, fast = next(slow), next(next(fast))
	}
	least := slow
	for r := next(slow); r != slow; r = next(r) {
		if r.net < least.net || r.net == least.net && r.bit < least.bit {
			least = r
		}
	}
	least.undef = true
	return least
}

// freeKey names an unknown value: the net or cell it belongs to, and
// which part of that.
type freeKey struct {
	net  rtl.NetID
	cell rtl.CellID
	part string
}

// free returns the unknown value of a key: the same in every frame of a
// step, and another one in the next step.
func (b *builder) free(k freeKey, width int) ts.Node {
	if n, ok := b.frees[k]; ok {
		return n
	}
	var name string
	var srcs []rtl.Span
	if k.net != 0 {
		x := b.m.Net(k.net)
		name, srcs = x.Name, x.Srcs
	} else {
		x := b.m.Cell(k.cell)
		name, srcs = x.Name, x.Srcs
	}
	if k.part != "" {
		name += "." + k.part
	}
	n := b.input(name+"?", width, ts.Unknown, srcs, rtl.NetID(0))
	b.frees[k] = n
	return n
}

// freeNet is free for the whole value of a net: a run can be shown by
// driving the net with it.
func (b *builder) freeNet(id rtl.NetID, part string) ts.Node {
	n := b.free(freeKey{net: id, part: part}, b.m.Nets[id].Width)
	b.out.InputNet[b.s.Expr(n).Lo] = id
	return n
}

// view gives the bits of signals that are not what the settled design has
// at the moment of a frame, and 0 for all others.
type view interface {
	see(n rtl.SigBit) ts.Node
}

// single returns a bit as a Sig.
func single(n rtl.SigBit) rtl.Sig {
	if n.Net == 0 {
		return rtl.C(rtl.Fill(1, n.Const))
	}
	return rtl.Sig{{Net: n.Net, Lo: n.Bit, Width: 1}}
}

// frame is the design at one moment: values of the inputs and the
// state, and every net worked out from them when it is asked for.
type frame struct {
	b *builder
	// in is indexed by net; elem, hold and mem by element, latch and
	// memory. hold is what a latch keeps while it is closed; the words
	// of a memory that is not modelled are nil.
	in, elem, hold []ts.Node
	mem            [][]ts.Node

	val  []ts.Node // by net
	done []bool    // by group

	released map[*release]*frame // see choose
	view     view                // nil for the settled design
}

func (b *builder) frame(in, elem, hold []ts.Node,
	mem [][]ts.Node,
) *frame {
	return &frame{
		b: b, in: in, elem: elem, hold: hold, mem: mem,
		val:  make([]ts.Node, len(b.m.Nets)),
		done: make([]bool, len(b.groups)),
	}
}

// sig returns the value of an operand; cell and port name the unknown
// bits that are written in it.
func (f *frame) sig(s rtl.Sig, cell rtl.CellID, port string) ts.Node {
	b := f.b
	var parts []ts.Node // least significant first
	// The bits not added yet are n bits from run, or consts.
	var run ref
	n := 0
	var consts []byte
	flush := func() {
		if n > 0 {
			parts = append(parts, b.s.Slice(f.word(run), run.bit, n))
			n = 0
		}
		if len(consts) > 0 {
			slices.Reverse(consts)
			parts = append(parts, b.s.Const(rtl.Const(consts)))
			consts = consts[:0]
		}
	}
	width, at := s.Width(), 0
	for _, c := range s {
		for i := range c.Width {
			if f.view != nil && c.Net != 0 {
				v := f.view.see(rtl.SigBit{Net: c.Net, Bit: c.Lo + i})
				if v != 0 {
					flush()
					parts = append(parts, v)
					at++
					continue
				}
			}
			var r ref
			if c.Net != 0 {
				r = b.resolve(c.Net, c.Lo+i)
			} else {
				r.c = c.Const.Bit(i)
			}
			switch {
			case r.net == 0 && !r.c.Defined():
				flush()
				x := b.free(freeKey{cell: cell, part: port}, width)
				parts = append(parts, b.s.Slice(x, at, 1))
			case r.net == 0:
				if n > 0 {
					flush()
				}
				consts = append(consts, '0'+byte(r.c))
			case n > 0 && run.net == r.net && run.undef == r.undef &&
				run.bit+n == r.bit:
				n++
			default:
				flush()
				run, n = r, 1
			}
			at++
		}
	}
	flush()
	slices.Reverse(parts)
	return b.s.Cat(parts...)
}

// word returns the net that r is a bit of.
func (f *frame) word(r ref) ts.Node {
	if r.undef && f.b.undriven(r.net) {
		return f.b.freeNet(r.net, "")
	}
	if r.undef {
		return f.b.free(freeKey{net: r.net}, f.b.m.Nets[r.net].Width)
	}
	return f.net(r.net)
}

// undriven reports whether nothing gives any bit of a net a value.
func (b *builder) undriven(id rtl.NetID) bool {
	for i := range b.m.Nets[id].Width {
		if r := b.resolve(id, i); !r.undef || r.net != id {
			return false
		}
	}
	return true
}

// net returns the value of a net that has a driver of its own.
func (f *frame) net(id rtl.NetID) ts.Node {
	if f.val[id] == 0 {
		if g := f.b.drv[id].loop; g >= 0 {
			f.group(g)
		} else {
			f.val[id] = f.drive(id)
		}
	}
	return f.val[id]
}

// drive works a net out from its driver.
func (f *frame) drive(id rtl.NetID) ts.Node {
	b := f.b
	switch d := &b.drv[id]; d.kind {
	case byInput:
		return f.in[id]
	case byElem:
		return f.elem[d.idx]
	case byTri:
		v, _ := f.tri(id)
		return v
	case byLatch:
		return f.latch(d.idx)
	case byRead:
		p := b.m.Cell(d.cell).Mem.Reads[d.idx]
		return f.load(b.memOf[d.cell], d.idx,
			f.sig(p.Addr, d.cell, fmt.Sprintf("read%d.addr", d.idx)))
	case byCell:
		return f.cell(d.cell)
	}
	panic("model: a net without a value")
}

// group works out nets that depend on each other. Every bit starts as
// an unknown value of its own. A bit that does not really depend on
// itself has lost them after at most as many passes as there are bits,
// and a pass that changes nothing ends it. A bit in a real loop keeps
// them: whatever value the loop settles to, the unknown value may be
// it, so this never leaves out a behaviour, however few passes run.
//
// Within a step the loop may settle anew each time that what it reads
// changes, so each of these forms has unknown values of its own.
func (f *frame) group(g int) {
	if f.done[g] {
		return
	}
	f.done[g] = true
	b := f.b
	f.passes(g, "loop")
	form := make([]ts.Node, len(b.groups[g]))
	for i, id := range b.groups[g] {
		form[i] = f.val[id]
	}
	n := slices.IndexFunc(b.forms[g], func(x []ts.Node) bool {
		return slices.Equal(x, form)
	})
	if n < 0 {
		n = len(b.forms[g])
		b.forms[g] = append(b.forms[g], form)
	}
	if n > 0 {
		f.passes(g, fmt.Sprintf("loop%d", n+1))
	}
}

// passes works out a group from unknown values named part.
func (f *frame) passes(g int, part string) {
	b := f.b
	bits := 1
	for _, id := range b.groups[g] {
		w := b.m.Nets[id].Width
		bits += w
		f.val[id] = b.free(freeKey{net: id, part: part}, w)
		b.looped[b.s.Expr(f.val[id]).Lo] = true
	}
	for range bits {
		changed := false
		for _, id := range b.groups[g] {
			v := slices.Clone(b.s.Bits(f.drive(id)))
			slices.Reverse(v)
			if n := b.s.Cat(v...); n != f.val[id] {
				f.val[id], changed = n, true
			}
		}
		if !changed {
			return
		}
	}
}

// tri resolves a tri net; conflict is 1 if two of its enabled drivers
// inside the design differ.
func (f *frame) tri(id rtl.NetID) (value, conflict ts.Node) {
	b, s := f.b, f.b.s
	w := b.m.Nets[id].Width
	zero := s.Const(rtl.Fill(w, rtl.Zero))
	ones, zeros, box := zero, zero, zero
	for _, d := range b.tris[id] {
		if d.box {
			box = s.Or(box, f.place(s.Const(rtl.Fill(d.width, rtl.One)),
				d.at, w))
			continue
		}
		c := b.m.Cell(d.cell)
		data := s.Slice(f.sig(c.A, d.cell, "a"), d.from, d.width)
		en := s.Repeat(f.sig(c.S, d.cell, "s"), d.width)
		ones = s.Or(ones, f.place(s.And(en, data), d.at, w))
		zeros = s.Or(zeros, f.place(s.And(en, s.Not(data)), d.at, w))
	}
	both := s.And(ones, zeros)
	conflict = s.RedOr(both)
	if f.in[id] != 0 {
		// A pad: the outside world is one more driver, which is free
		// (docs/semantics.md, Q2), so any value is possible.
		return f.in[id], conflict
	}
	loose := s.Or(box, s.Or(both, s.Not(s.Or(ones, zeros))))
	if s.False(s.RedOr(loose)) {
		return ones, conflict
	}
	if s.True(s.RedAnd(box)) {
		// A black box may drive every bit.
		return b.freeNet(id, "bus"), conflict
	}
	x := b.free(freeKey{net: id, part: "bus"}, w)
	return s.Or(s.And(ones, s.Not(loose)), s.And(x, loose)), conflict
}

// place returns n at bit lo of a word of w bits, with zeros around it.
func (f *frame) place(n ts.Node, lo, w int) ts.Node {
	s := f.b.s
	if lo > 0 {
		n = s.Concat(n, s.Const(rtl.Fill(lo, rtl.Zero)))
	}
	return s.Extend(n, w, false)
}

func (f *frame) latch(i int) ts.Node {
	b, s := f.b, f.b.s
	id := b.latches[i]
	r := b.m.Cell(id).Reg
	v := s.Ite(f.sig(r.En, id, "en"), f.sig(r.D, id, "d"), f.hold[i])
	if r.Reset == rtl.ResetAsync {
		v = s.Ite(f.active(id), f.sig(rtl.C(r.Value), id, "value"), v)
	}
	return v
}

// active returns the reset of a register, 1 while it is active.
func (f *frame) active(id rtl.CellID) ts.Node {
	r := f.b.m.Cell(id).Reg
	v := f.sig(r.Rst, id, "rst")
	if r.RstLow {
		v = f.b.s.Not(v)
	}
	return v
}

// load reads the word that addr names for read port j of memory i.
func (f *frame) load(i, j int, addr ts.Node) ts.Node {
	b, s := f.b, f.b.s
	id := b.mems[i]
	x := b.free(freeKey{cell: id, part: fmt.Sprintf("read%d", j)},
		b.m.Cell(id).Mem.Width)
	words := f.mem[i]
	if words == nil {
		return x
	}
	for bit := range s.Width(addr) {
		sel := s.Slice(addr, bit, 1)
		next := make([]ts.Node, (len(words)+1)/2)
		for k := range next {
			// Beyond the depth everything is unknown.
			hi := x
			if 2*k+1 < len(words) {
				hi = words[2*k+1]
			}
			next[k] = s.Ite(sel, hi, words[2*k])
		}
		words = next
	}
	return words[0]
}
