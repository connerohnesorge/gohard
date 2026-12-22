package model

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// starts lets registers start at what an asynchronous reset gives them if
// that may only be active in a simulation, before all signals have their
// values at time 0: a signal that logic drives has the value that its
// declaration writes until then (rtl.AttrStarts). The hardware does not
// have that value. The same goes for a latch that may be open then. It
// returns their names; with Options.Still they start at their declared
// values all the same.
func (b *builder) starts() (names []string) {
	x := &beginner{b: b, memo: map[rtl.SigBit]bool{}}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read >= 0 || e.restart {
			continue
		}
		c := b.m.Cell(e.cell)
		if c.Reg.Reset != rtl.ResetAsync && c.Reg.Reset != rtl.ResetLoad ||
			c.Reg.Reset == rtl.ResetAsync && c.Reg.Value == e.init {
			continue
		}
		what := x.start(e.cell, b.regs[i], c.Reg.Rst,
			func(f *frame) (on, v ts.Node) {
				if c.Reg.Reset == rtl.ResetLoad {
					return f.active(e.cell), f.sig(c.Reg.Load, e.cell,
						"load")
				}
				return f.active(e.cell), f.sig(rtl.C(c.Reg.Value),
					e.cell, "value")
			})
		if what != "" {
			names = append(names, what)
			if !b.o.Still {
				e.init = rtl.Fill(len(e.init), rtl.X)
			}
		}
	}
	for i, id := range b.latches {
		r := b.m.Cell(id).Reg
		by := slices.Concat(r.En, r.Rst)
		what := x.start(id, b.hold[i], by, func(f *frame) (on, v ts.Node) {
			on = f.sig(r.En, id, "en")
			if r.Reset == rtl.ResetAsync {
				on = b.s.Or(on, f.active(id))
			}
			return on, f.latch(i)
		})
		if what != "" {
			names = append(names, what)
		}
	}
	return names
}

// start lets the register or latch of a cell, whose state is given, start
// at v too if on may be 1 at time 0, as get says. on depends on by. It
// returns its name, "" if there is no such value.
func (x *beginner) start(id rtl.CellID, state ts.Node, by rtl.Sig,
	get func(f *frame) (on, v ts.Node),
) string {
	b, s := x.b, x.b.s
	init := s.States[s.Expr(state).Lo].Init
	if strings.Trim(string(init), "x") == "" || !x.anyOf(by.Bits()) {
		return ""
	}
	c := b.m.Cell(id)
	name := b.m.Net(c.Y).Name
	if b.o.Still {
		return name
	}
	at := &moment{beginner: x, name: name, srcs: c.Srcs}
	on, v := get(at.frame(""))
	same := []ts.Node{s.Bool(true)}
	for k := range len(init) {
		if v := init.Bit(k); v.Defined() {
			same = append(same, s.Eq(s.Slice(state, k, 1),
				s.Bool(v == rtl.One)))
		}
	}
	s.SetInit(state, rtl.Fill(len(init), rtl.X))
	s.Constraints = append(s.Constraints, ts.Named{
		Name: name + " starts", Srcs: c.Srcs,
		Node: s.Or(s.Not(b.firstStep()), s.Or(s.AndAll(same...),
			s.And(on, s.Eq(state, v)))),
	})
	return name
}

// beginner finds what depends on a declared value that is gone at once.
type beginner struct {
	b    *builder
	memo map[rtl.SigBit]bool
}

// of reports whether a bit does, without a register in between.
func (x *beginner) of(n rtl.SigBit) bool {
	if n.Net == 0 {
		return false
	}
	if v, ok := x.memo[n]; ok {
		return v
	}
	// Every bit that is reached from it before the answer is known.
	var work, all []rtl.SigBit
	seen := map[rtl.SigBit]bool{n: true}
	work = append(work, n)
	found := false
	for len(work) > 0 && !found {
		n := work[len(work)-1]
		work, all = work[:len(work)-1], append(all, n)
		if v, ok := x.memo[n]; ok {
			found = v
			continue
		}
		if x.declared(n).Defined() {
			found = true
			break
		}
		x.b.from(n, func(r rtl.SigBit) {
			if r.Net != 0 && !seen[r] {
				seen[r] = true
				work = append(work, r)
			}
		})
	}
	if x.memo[n] = found; !found {
		for _, r := range all {
			x.memo[r] = false
		}
	}
	return found
}

func (x *beginner) anyOf(ns []rtl.SigBit) bool {
	for _, n := range ns {
		if x.of(n) {
			return true
		}
	}
	return false
}

// declared returns the value that a bit has before its driver ran, x if
// none is written.
func (x *beginner) declared(n rtl.SigBit) rtl.Bit {
	c, ok := x.b.m.Net(n.Net).Attr(rtl.AttrStarts)
	if !ok || n.Bit >= len(c) {
		return rtl.X
	}
	return rtl.Const(c).Bit(n.Bit)
}

// moment is a time at which one register reads its reset. The signals
// change one after the other, so each has its declared value or what its
// driver gives, as that sees the others at a time of its own.
type moment struct {
	*beginner
	name  string
	srcs  []rtl.Span
	count int
}

func (m *moment) input(key string, w int) ts.Node {
	return m.b.input(m.name+"."+key+".own", w, ts.Pulse, m.srcs, 0)
}

// frame returns the design at such a time. The inputs and the registers
// that a reset may change have any value, and so do latches.
func (m *moment) frame(path string) *frame {
	b := m.b
	in, elem := append([]ts.Node(nil), b.in...), append([]ts.Node(nil),
		b.regs...)
	for i, n := range in {
		if n != 0 {
			in[i] = m.input(path+b.m.Nets[i].Name, b.s.Width(n))
		}
	}
	for i := range b.elems {
		e := &b.elems[i]
		if e.read < 0 && b.m.Cell(e.cell).Reg.Reset != rtl.ResetNone &&
			b.m.Cell(e.cell).Reg.Reset != rtl.ResetSync {
			elem[i] = m.input(path+b.m.Net(e.net).Name,
				b.s.Width(elem[i]))
		}
	}
	hold := make([]ts.Node, len(b.hold))
	for i, n := range b.hold {
		hold[i] = m.input(path+b.m.Net(b.m.Cell(b.latches[i]).Y).Name,
			b.s.Width(n))
	}
	f := b.frame(in, elem, hold, b.words)
	f.view = &early{m, path, f, map[rtl.SigBit]ts.Node{}}
	return f
}

// early is what a process sees at a moment.
type early struct {
	*moment
	path string
	f    *frame
	vals map[rtl.SigBit]ts.Node
}

func (x *early) see(n rtl.SigBit) ts.Node {
	b := x.b
	if n.Net == 0 || !b.signal(n.Net) || !x.of(n) {
		return 0
	}
	v, ok := x.vals[n]
	if ok {
		return v
	}
	key := fmt.Sprintf("%s%s", x.path, ts.BitName(b.m.Net(n.Net).Name,
		n.Bit, b.m.Net(n.Net).Width))
	if x.count++; x.count > maxMixed || b.drv[n.Net].loop >= 0 {
		v = x.input(key+".any", 1)
	} else {
		g := x.frame(key + "/")
		if b.drv[n.Net].kind == byAssign {
			v = g.sig(single(b.target(n.Net, n.Bit)), 0, "")
		} else {
			v = b.s.Slice(g.drive(n.Net), n.Bit, 1)
		}
		if c := x.declared(n); c.Defined() {
			v = b.s.Ite(x.input(key, 1), b.s.Bool(c == rtl.One), v)
		}
	}
	x.vals[n] = v
	return v
}
