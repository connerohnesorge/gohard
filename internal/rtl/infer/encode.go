package infer

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// autoHot is the number of states below which the encoding "auto" is
// one-hot, as in Yosys's fsm_recode.
const autoHot = 32

// machines notes the state machines of m and gives them the encoding
// that the VHDL asks for.
func machines(d *rtl.Design, m *rtl.Module, o Options) []Finding {
	var out []Finding
	done := map[string]bool{}
	find := func(f *FSM, x Finding) {
		x.Module, x.Subject = m, f.Name
		if x.Srcs = m.Net(f.Net).Srcs; len(x.Srcs) == 0 {
			x.Srcs = f.Srcs
		}
		out = append(out, x)
	}
	for again := true; again; {
		again = false
		for _, f := range Extract(d, m, o.Steps) {
			if done[f.Name] {
				continue
			}
			done[f.Name] = true
			typ := f.Type // before recode
			bad := func(attr, why string) {
				find(&f, Finding{Problem: BadEncoding, Attr: attr,
					Detail: why})
			}
			codes, name := encoding(d, m, &f, o, bad)
			was := ""
			if codes != nil && f.Partial {
				bad(EncodingAttr, "the state machine is too complex")
			} else if codes != nil && !o.Notes {
				was = f.Type
				recode(d, m, &f, codes)
				f.Encoding = name
				again = true
			}
			noteFSM(m, &f, was)
			for _, s := range f.States {
				switch {
				case s.Unreachable:
					find(&f, Finding{Problem: Unreachable, State: s.Name,
						Type: typ})
				case s.DeadEnd:
					find(&f, Finding{Problem: DeadEnd, State: s.Name,
						Type: typ})
				}
			}
			if again {
				break // the cells of f are new
			}
		}
	}
	return out
}

// encoding returns the codes that f should have, nil if it has them.
// The attribute fsm_encoding means what it means to Yosys: "none" and
// "user" keep the codes, "one-hot" and "binary" replace them, and
// anything else is "auto". The codes of the attribute enum_encoding are
// the user's. Without an attribute the codes stay the positions, so
// that a register is what the VHDL says.
func encoding(_ *rtl.Design, m *rtl.Module, f *FSM, o Options,
	bad func(attr, why string),
) ([]rtl.Const, string) {
	n := len(f.States)
	var user []rtl.Const
	if s, ok := o.Codes[f.Type]; ok {
		var err error
		if user, err = parseCodes(s, n); err != nil {
			bad(EnumAttr, err.Error())
		}
	}
	want, ok := m.Net(f.Net).Attr(EncodingAttr)
	switch {
	case !ok:
		want = "user"
	case !slices.Contains([]string{"none", "user", "one-hot", "binary",
		"auto"}, want):
		bad(EncodingAttr, strconv.Quote(want)+" is none of none, user, "+
			"one-hot, binary and auto: auto is used")
		want = "auto"
	}
	if want == "auto" {
		switch {
		case user != nil:
			want = "user"
		case n < autoHot:
			want = "one-hot"
		default:
			want = "binary"
		}
	}
	var codes []rtl.Const
	switch want {
	case "user":
		codes = user
	case "one-hot":
		for i := range n {
			codes = append(codes, hotCode(n, i))
		}
	case "binary":
		codes = rtl.BinaryCodes(n)
	}
	if slices.EqualFunc(f.States, codes, func(s State, c rtl.Const) bool {
		return s.Code == c
	}) {
		codes = nil
	}
	return codes, want
}

// parseCodes reads the value of enum_encoding: n different codes of one
// length.
func parseCodes(s string, n int) ([]rtl.Const, error) {
	var out []rtl.Const
	for w := range strings.FieldsSeq(s) {
		c := rtl.Const(w)
		switch {
		case !c.Defined():
			return nil, fmt.Errorf("%q is no code of 0 and 1", w)
		case len(out) > 0 && len(out[0]) != len(c):
			return nil, fmt.Errorf("the codes %s and %s differ in length",
				out[0], c)
		case slices.Contains(out, c):
			return nil, fmt.Errorf("two literals have the code %s", c)
		}
		out = append(out, c)
	}
	if len(out) != n {
		return nil, fmt.Errorf("it has %d codes for %d literals",
			len(out), n)
	}
	if len(out[0]) > 256 {
		return nil, errors.New("a code has more than 256 bits")
	}
	return out, nil
}

// A coder gives one state register new codes.
type coder struct {
	b     *rtl.Builder
	m     *rtl.Module
	x     *index
	old   *rtl.Type
	codes []rtl.Const
	hot   bool
	q     rtl.NetID // the register with the new codes
	code  rtl.NetID // the state in the old codes
	hits  map[int]rtl.Sig
	next  map[rtl.SigBit]rtl.Sig
}

// recode replaces the codes of f. The logic that compares the state
// with a literal, and the multiplexers of its next value, are written
// for the new codes. Everything else reads the old code, which is
// decoded from the new one.
func recode(d *rtl.Design, m *rtl.Module, f *FSM, codes []rtl.Const) {
	s := f.at
	cell := m.Cell(s.reg)
	c := &coder{b: rtl.NewBuilder(d, m), m: m, old: s.typ, codes: codes,
		hits: map[int]rtl.Sig{}, next: map[rtl.SigBit]rtl.Sig{}}
	nt := rtl.Type{Kind: rtl.EnumType, Width: len(codes[0])}
	for i, l := range s.typ.Literals {
		nt.Literals = append(nt.Literals,
			rtl.Literal{Name: l.Name, Code: codes[i]})
	}
	c.hot = Encoding(&nt) == "one-hot"
	for i := 2; nt.Name == ""; i++ {
		name := s.typ.Name + "$" + strconv.Itoa(i)
		have := d.Type(name)
		if have == nil {
			nt.Name = name
			d.Types = append(d.Types, nt)
		} else if slices.Equal(have.Literals, nt.Literals) {
			nt.Name = name
		}
	}
	c.b.Srcs, c.b.Scope, c.b.Hint = slices.Clone(cell.Srcs), cell.Scope,
		f.Name
	port := slices.ContainsFunc(m.Ports,
		func(p rtl.Port) bool { return p.Net == cell.Y })
	reg, y := *cell.Reg, cell.Y
	whole := s.net == y && s.w == m.Net(y).Width && !port
	if whole {
		c.q = y
		c.code = c.b.Net(f.Name+"$code", s.w)
		replace(m, y, m.Sig(c.code))
		reg = *cell.Reg
		m.Net(y).Width, m.Net(y).Type = nt.Width, nt.Name
	} else {
		c.q = c.b.Net(f.Name, nt.Width)
		m.Net(c.q).Type = nt.Name
		m.Net(c.q).Srcs = slices.Clone(m.Net(s.net).Srcs)
		m.Aliases = append(m.Aliases, rtl.Alias{Path: f.Name,
			Sig: m.Sig(c.q), Type: nt.Name,
			Meta: rtl.Meta{Srcs: slices.Clone(m.Net(s.net).Srcs)}})
		c.code = c.b.Net(f.Name+"$code", s.w)
	}
	m.Net(c.code).Type = s.typ.Name
	m.RemoveCell(s.reg)
	if !whole {
		w := m.Net(y).Width
		// The parts add nets, which moves m.Net(y).
		v := rtl.Cat(c.part(y, reg, s.at+s.w, w), m.Sig(c.code),
			c.part(y, reg, 0, s.at)).Norm()
		m.Net(y).Assign = v
	}
	c.x = newIndex(m)
	c.compare()
	enc := reg
	enc.D = c.encode(reg.D.Slice(s.at, s.w), 0)
	if reg.Value != "" {
		enc.Value = c.constant(reg.Value.Slice(s.at, s.w))
	}
	if reg.InitFrom != rtl.InitNone {
		enc.Init = c.constant(reg.Init.Slice(s.at, s.w))
		enc.InitFrom = rtl.InitDecl
		if enc.Init == enc.Value {
			enc.InitFrom = rtl.InitReset
		}
	}
	c.b.Dff(c.q, enc)
	var bits []rtl.Sig
	for i := s.w - 1; i >= 0; i-- {
		bits = append(bits, c.oneOf(func(k int) bool {
			return c.old.Literals[k].Code.Bit(i) == rtl.One
		}))
	}
	m.Net(c.code).Assign = rtl.Cat(bits...).Norm()
}

// part makes a register of bits lo to hi-1 of the register y.
func (c *coder) part(y rtl.NetID, r rtl.Reg, lo, hi int) rtl.Sig {
	if lo >= hi {
		return nil
	}
	n := c.b.Net(c.m.Net(y).Name+"$part", hi-lo)
	r.D = r.D.Slice(lo, hi-lo)
	if r.Value != "" {
		r.Value = r.Value.Slice(lo, hi-lo)
	}
	if r.InitFrom != rtl.InitNone {
		r.Init = r.Init.Slice(lo, hi-lo)
		r.InitFrom = rtl.InitDecl
		switch {
		case unknown(r.Init):
			r.Init, r.InitFrom = "", rtl.InitNone
		case r.Init == r.Value:
			r.InitFrom = rtl.InitReset
		}
	}
	c.b.Dff(n, r)
	return c.m.Sig(n)
}

// replace makes every reader of net n read s, which is as wide.
func replace(m *rtl.Module, n rtl.NetID, s rtl.Sig) {
	sub := func(p *rtl.Sig) {
		if !slices.ContainsFunc(*p,
			func(c rtl.Chunk) bool { return c.Net == n }) {
			return
		}
		var parts []rtl.Sig
		for _, c := range slices.Backward(*p) {
			if c.Net == n {
				parts = append(parts, s.Slice(c.Lo, c.Width))
			} else {
				parts = append(parts, rtl.Sig{c})
			}
		}
		*p = rtl.Cat(parts...)
	}
	for i := range m.Nets {
		sub(&m.Nets[i].Assign)
	}
	for i := range m.Aliases {
		sub(&m.Aliases[i].Sig)
	}
	for i := range m.Cells {
		m.Cells[i].Inputs(func(_ string, p *rtl.Sig) { sub(p) })
	}
}

// constant returns the new code of an old one: unknown if it is none.
func (c *coder) constant(k rtl.Const) rtl.Const {
	if i := codeIndex(c.old, k); i >= 0 {
		return c.codes[i]
	}
	return rtl.Fill(len(c.codes[0]), rtl.X)
}

// hit is the condition that the state is literal i.
func (c *coder) hit(i int) rtl.Sig {
	if c.hot {
		return c.m.Sig(c.q).Slice(i, 1)
	}
	if s, ok := c.hits[i]; ok {
		return s
	}
	s := c.b.Eq(c.m.Sig(c.q), rtl.C(c.codes[i]))
	c.hits[i] = s
	return s
}

// oneOf is the condition that the state is one of the literals of want.
func (c *coder) oneOf(want func(i int) bool) rtl.Sig {
	var hits []rtl.Sig
	for i := range c.codes {
		if want(i) {
			hits = append(hits, c.hit(i))
		}
	}
	return c.any(hits)
}

func (c *coder) any(hits []rtl.Sig) rtl.Sig {
	switch len(hits) {
	case 0:
		return rtl.C("0")
	case 1:
		return hits[0]
	}
	return c.b.Unary(rtl.ReduceOr, rtl.Cat(hits...))
}

// compare rewrites the comparisons of the state with a literal.
func (c *coder) compare() {
	old := c.m.Sig(c.code)
	for i := 1; i < len(c.m.Cells); i++ {
		x := *c.m.Cell(rtl.CellID(i))
		if x.Kind != rtl.Eq && x.Kind != rtl.Ne {
			continue
		}
		l, r := c.x.r.Sig(x.A), c.x.r.Sig(x.B)
		if r.Same(old) {
			l, r = r, l
		}
		k, ok := r.Const()
		if !ok || !l.Same(old) || !k.Defined() {
			continue
		}
		at := codeIndex(c.old, k)
		if at >= 0 && !c.hot {
			y := c.m.Cell(rtl.CellID(i))
			y.A, y.B = c.m.Sig(c.q), rtl.C(c.codes[at])
			continue
		}
		s := rtl.C("0")
		if at >= 0 {
			s = c.hit(at)
		}
		c.m.RemoveCell(rtl.CellID(i))
		if x.Kind == rtl.Ne {
			save := *c.b
			c.b.Srcs, c.b.Scope = x.Srcs, x.Scope
			s = c.b.Not(s)
			c.b.Srcs, c.b.Scope = save.Srcs, save.Scope
		}
		c.m.Net(x.Y).Assign = s
	}
}

// encode returns the new code of the state whose old code is s.
func (c *coder) encode(s rtl.Sig, depth int) rtl.Sig {
	s = c.x.r.Sig(s)
	if k, ok := s.Const(); ok {
		return rtl.C(c.constant(k))
	}
	if s.Same(c.m.Sig(c.code)) {
		return c.m.Sig(c.q)
	}
	if len(s) == 1 && int(s[0].Net) < len(c.x.driver) &&
		depth < maxDepth {
		id := c.x.driver[s[0].Net]
		x := *c.m.Cell(id)
		if x.Kind == rtl.Mux || x.Kind == rtl.Pmux {
			return c.encodeMux(&x, s[0], depth)
		}
	}
	// Logic: compare what it computes with every old code.
	bits := s.Bits()
	is := func(k rtl.Const) rtl.Sig {
		var l, r []rtl.SigBit
		for i, b := range bits {
			switch {
			case b.Net != 0:
				l, r = append(l, b), append(r, rtl.SigBit{Const: k.Bit(i)})
			case b.Const.Defined() && b.Const != k.Bit(i):
				return rtl.C("0")
			}
		}
		switch {
		case len(l) > 1:
			return c.b.Eq(rtl.FromBits(l), rtl.FromBits(r))
		case r[0].Const == rtl.One:
			return rtl.FromBits(l)
		}
		return c.b.Not(rtl.FromBits(l))
	}
	var hits []rtl.Sig
	for _, l := range c.old.Literals {
		hits = append(hits, is(l.Code))
	}
	var out []rtl.Sig
	for j := len(c.codes[0]) - 1; j >= 0; j-- {
		var set []rtl.Sig
		for i, k := range c.codes {
			if v, ok := hits[i].Const(); k.Bit(j) == rtl.One &&
				(!ok || v != "0") {
				set = append(set, hits[i])
			}
		}
		out = append(out, c.any(set))
	}
	return rtl.Cat(out...)
}

// encodeMux is the multiplexer x for the new codes; at is the part of
// its output that has the state.
func (c *coder) encodeMux(x *rtl.Cell, at rtl.Chunk, depth int) rtl.Sig {
	key := rtl.SigBit{Net: at.Net, Bit: at.Lo}
	if s, ok := c.next[key]; ok {
		return s
	}
	w := c.m.Net(x.Y).Width
	arm := func(s rtl.Sig, i int) rtl.Sig {
		return c.encode(s.Slice(i*w+at.Lo, at.Width), depth+1)
	}
	y := rtl.Cell{Kind: x.Kind, S: x.S, Scope: x.Scope}
	y.Srcs = slices.Clone(x.Srcs)
	y.A = arm(x.A, 0)
	var arms []rtl.Sig
	for i := x.B.Width()/w - 1; i >= 0; i-- {
		arms = append(arms, arm(x.B, i))
	}
	y.B = rtl.Cat(arms...)
	_, n := c.b.Cell(y, 0, len(c.codes[0]))
	c.next[key] = c.m.Sig(n)
	return c.next[key]
}
