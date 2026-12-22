package model

import (
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// firstStep returns a bit that is 1 in the first step.
func (b *builder) firstStep() ts.Node {
	if b.first == 0 {
		b.first = b.state("$first", "1", nil, 0)
		b.s.SetNext(b.first, b.s.Bool(false))
	}
	return b.first
}

// legal says that inputs, and the free first values of registers and
// latches, are values of their VHDL types: an enumeration with three
// literals has a code without a meaning, and no simulation or caller can
// give it. What the design itself computes is not restricted.
func (b *builder) legal() {
	s := b.s
	add := func(n *rtl.Net, what string, ok ts.Node) {
		if !s.True(ok) {
			s.Constraints = append(s.Constraints, ts.Named{
				Name: n.Name + what, Node: ok, Srcs: n.Srcs,
			})
		}
	}
	for i := range b.m.Nets {
		if n := &b.m.Nets[i]; b.in[i] != 0 {
			add(n, " has its type", b.inType(b.in[i], n.Type))
		}
	}
	first := func(net rtl.NetID, v ts.Node, init rtl.Const) {
		if init.Defined() {
			return
		}
		n := b.m.Net(net)
		if ok := b.inType(v, n.Type); !s.True(ok) {
			add(n, " starts in its type", s.Or(s.Not(b.firstStep()), ok))
		}
	}
	for i, e := range b.elems {
		first(e.net, b.regs[i], e.init)
	}
	for i, id := range b.latches {
		c := b.m.Cell(id)
		first(c.Y, b.hold[i], b.power(c.Reg.Init, c.Reg.InitFrom,
			s.Width(b.hold[i])))
	}
}

// inType returns whether n is the code of a value of the type.
func (b *builder) inType(n ts.Node, name string) ts.Node {
	s, t := b.s, b.d.Type(name)
	yes, w := s.Bool(true), s.Width(n)
	if t == nil || t.Width != w {
		return yes
	}
	switch t.Kind {
	case rtl.EnumType:
		if w < 63 && int64(len(t.Literals)) == int64(1)<<w {
			return yes
		}
		var ok []ts.Node
		for _, l := range t.Literals {
			if l.Code.Defined() {
				ok = append(ok, s.Eq(n, s.Const(l.Code)))
			}
		}
		return s.OrAll(ok...)
	case rtl.IntType:
		low, high := rtl.Uint(w, 0), rtl.Fill(w, rtl.One)
		less := s.Ult
		if t.Low < 0 {
			less = s.Slt
			low, high = "1"+low[1:], "0"+high[1:]
		}
		ok := yes
		if c := rtl.Int(w, t.Low); c != low {
			ok = s.Not(less(n, s.Const(c)))
		}
		if c := rtl.Int(w, t.High); c != high {
			ok = s.And(ok, s.Not(less(s.Const(c), n)))
		}
		return ok
	case rtl.ArrayType:
		k, e := int(t.Elems()), b.d.Type(t.Elem)
		if e == nil || e.Width == 0 || e.Kind == rtl.LogicType ||
			e.Kind == rtl.BitType {
			return yes
		}
		var ok []ts.Node
		for i := range k {
			ok = append(ok, b.inType(s.Slice(n, i*e.Width, e.Width),
				t.Elem))
		}
		return s.AndAll(ok...)
	case rtl.RecordType:
		var ok []ts.Node
		at := w
		for _, f := range t.Fields {
			if e := b.d.Type(f.Type); e != nil && e.Width > 0 {
				at -= e.Width
				ok = append(ok, b.inType(s.Slice(n, at, e.Width),
					f.Type))
			}
		}
		return s.AndAll(ok...)
	}
	return yes
}
