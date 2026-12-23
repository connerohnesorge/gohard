package infer

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// maxPaths bounds the ways out of one state that are told apart.
const maxPaths = 1024

// An FSM is a state machine: a register of an enumeration type whose
// next value is chosen among constants and itself.
type FSM struct {
	Name     string // the VHDL object: "state", "ctrl.state"
	Type     string // of the register, in the design's type table
	Net      rtl.NetID
	Sig      rtl.Sig // the state: Net or a part of it
	Encoding string  // of the codes: see Encoding
	Clock    rtl.Sig
	ClockNeg bool
	Reset    int // the state after a reset, or at power-up; -1 if none
	Srcs     []rtl.Span
	States   []State
	Edges    []Edge
	// Partial: there are more ways between the states than were looked
	// at. Edges is empty then.
	Partial bool

	at state
	// folded is the bit of a reset that the register does not show, 0 if
	// there is none, and active the level at which it resets.
	folded rtl.SigBit
	active tri
}

// A State is one literal of the type.
type State struct {
	Name string
	Code rtl.Const
	// Unreachable: no edges lead here from the first state.
	Unreachable bool
	// DeadEnd: it is reachable, and no edge leaves it.
	DeadEnd bool
}

// An Edge is a transition, by index of State. It is taken if one of
// When holds; a state that is kept has an edge to itself.
type Edge struct {
	From, To int
	When     [][]Cond // each is a conjunction; an empty one is always
}

// A Cond says that a bit of the module has a value.
type Cond struct {
	Bit   rtl.SigBit
	Value bool
}

// Extract returns the state machines of m, in the order of their nets.
func Extract(d *rtl.Design, m *rtl.Module, steps int) []FSM {
	if steps <= 0 {
		steps = DefaultSteps
	}
	x := newIndex(m)
	t := typesOf(d)
	// Bits of the enumerations that logic starts from: a register that
	// loads one is no state machine.
	enum := map[rtl.SigBit]rtl.SigBit{}
	for i := 1; i < len(m.Nets); i++ {
		if m.Nets[i].Name == "" || m.Nets[i].Type == "" {
			continue
		}
		for _, f := range t.fields(m, rtl.NetID(i)) {
			if f.typ == nil || f.typ.Kind != rtl.EnumType {
				continue
			}
			first := rtl.SigBit{Net: f.net, Bit: f.lo}
			for k := range f.w {
				b := rtl.SigBit{Net: f.net, Bit: f.lo + k}
				if x.r.Bit(b) == b {
					enum[b] = first
				}
			}
		}
	}
	var out []FSM
	for _, s := range x.states(t) {
		if s.typ == nil || s.typ.Kind != rtl.EnumType ||
			len(s.typ.Literals) < 2 {
			continue
		}
		if f, ok := x.extract(s, enum, &steps); ok {
			out = append(out, f)
		}
	}
	return out
}

// A Loads says how a state register changes at its clock edge.
type Loads struct {
	*rtl.Reg
	// Next adds the logic of the value that it has after an edge at
	// which NoReset, if that is a signal, holds.
	Next, NoReset func(b *rtl.Builder) rtl.Sig
}

// Register returns the register of f in m. Its resets that are
// transitions of the machine are part of Next.
func (f *FSM) Register(m *rtl.Module) *Loads {
	c := m.Cell(f.at.reg)
	if c.Kind != rtl.Dff {
		return nil
	}
	r := c.Reg
	cut := func(s rtl.Sig) rtl.Sig { return s.Slice(f.at.at, f.at.w) }
	plain := r.Reset == rtl.ResetSync && !NamedReset(m, r.Rst) ||
		OwnReset(m, f.at.reg)
	active := func(b *rtl.Builder) rtl.Sig {
		if r.RstLow {
			return b.Not(r.Rst)
		}
		return r.Rst
	}
	return &Loads{Reg: r, Next: func(b *rtl.Builder) rtl.Sig {
		v := cut(r.D)
		reset := func() {
			if plain {
				v = b.Mux(active(b), cut(rtl.C(r.Value)), v)
			}
		}
		if r.EnGatesReset {
			reset()
		}
		if len(r.En) > 0 {
			v = b.Mux(r.En, v, f.Sig)
		}
		if !r.EnGatesReset {
			reset()
		}
		return v
	}, NoReset: func(b *rtl.Builder) rtl.Sig {
		if f.folded.Net != 0 {
			s := rtl.FromBits([]rtl.SigBit{f.folded})
			if f.active == tri1 {
				s = b.Not(s)
			}
			return s
		}
		if plain || r.Reset == rtl.ResetNone {
			return nil
		}
		return b.Not(active(b))
	}}
}

func codeIndex(t *rtl.Type, c rtl.Const) int {
	return slices.IndexFunc(t.Literals,
		func(l rtl.Literal) bool { return l.Code == c })
}

func (x *index) extract(s state, enum map[rtl.SigBit]rtl.SigBit,
	steps *int,
) (FSM, bool) {
	r := x.m.Cell(s.reg).Reg
	f := FSM{Name: s.path, Type: s.typ.Name, Net: s.net,
		Sig:      s.sig(),
		Encoding: Encoding(s.typ), Clock: r.Clock, ClockNeg: r.ClockNeg,
		Reset: -1, Srcs: x.m.Cell(s.reg).Srcs, at: s}
	for _, l := range s.typ.Literals {
		f.States = append(f.States, State{Name: l.Name, Code: l.Code})
	}
	var first []int
	start := func(c rtl.Const) {
		if i := codeIndex(s.typ, c.Slice(s.at, s.w)); i >= 0 &&
			!slices.Contains(first, i) {
			first = append(first, i)
		}
	}
	// A constant next value under a condition is a reset for the
	// register, and a transition for the reader unless the signal says
	// reset: "if done = '1' then u <= idle" leaves a state.
	own := x.ownReset(s.reg)
	plain := !own && r.Reset == rtl.ResetSync && !NamedReset(x.m, r.Rst)
	own = own || plain
	switch r.Reset {
	case rtl.ResetAsync, rtl.ResetSync:
		if !own {
			start(r.Value)
		}
	case rtl.ResetLoad:
		return f, false
	}
	if own || r.Reset == rtl.ResetNone {
		if n := f.fold(x, steps); n != "" {
			start(n)
		}
	}
	if r.InitFrom != rtl.InitNone {
		start(r.Init)
	}
	if plain && len(first) == 0 {
		start(r.Value) // nothing else says where it starts
	}
	if len(first) > 0 {
		f.Reset = first[0]
	}
	c := &cofactor{x: x, fixed: map[rtl.SigBit]tri{},
		memo: map[rtl.SigBit]value{}, steps: steps}
	if r.Reset != rtl.ResetNone && !own {
		off := tri0
		if r.RstLow {
			off = tri1
		}
		c.fix(r.Rst.Bits()[0], off)
	}
	if f.folded.Net != 0 {
		c.fix(f.folded, tri1-f.active)
	}
	g := &walk{cofactor: c, s: s, next: r.D.Slice(s.at, s.w).Bits(),
		enum: enum}
	if len(r.En) > 0 {
		g.en = r.En.Bits()
	}
	if own {
		g.rst, g.gated = r, r.EnGatesReset
	}
	moves := 0
	for i := range f.States {
		q := x.q(s).Bits()
		for k, b := range q {
			c.fix(b, tri(s.typ.Literals[i].Code.Bit(k)))
		}
		g.from, g.left = i, maxPaths
		ps := g.paths()
		if g.loads {
			return f, false
		}
		if g.partial || *steps <= 0 {
			f.Partial, f.Edges = true, nil
			return f, true
		}
		for _, p := range ps {
			k := slices.IndexFunc(f.Edges, func(e Edge) bool {
				return e.From == i && e.To == p.to
			})
			if k < 0 {
				k = len(f.Edges)
				f.Edges = append(f.Edges, Edge{From: i, To: p.to})
			}
			f.Edges[k].When = append(f.Edges[k].When, p.when)
			if p.to != i {
				moves++
			}
		}
	}
	if moves == 0 {
		return f, false // a constant
	}
	slices.SortFunc(f.Edges, func(a, b Edge) int {
		if a.From != b.From {
			return a.From - b.From
		}
		return a.To - b.To
	})
	f.reach(first)
	return f, true
}

// fold looks for a reset that the register does not show and returns the
// value that it gives, "" if there is none.
func (f *FSM) fold(x *index, steps *int) rtl.Const {
	for _, b := range x.named() {
		on, value, ok := x.folded(f.at.reg, b, steps)
		if ok && codeIndex(f.at.typ, value.Slice(f.at.at, f.at.w)) >= 0 {
			f.folded, f.active = b, on
			return value
		}
	}
	return ""
}

// reach marks the states that no path from the first ones leads to, and
// those without a way out.
func (f *FSM) reach(first []int) {
	if len(first) == 0 {
		return
	}
	seen := make([]bool, len(f.States))
	for work := slices.Clone(first); len(work) > 0; {
		i := work[len(work)-1]
		work = work[:len(work)-1]
		if seen[i] {
			continue
		}
		seen[i] = true
		for _, e := range f.Edges {
			if e.From == i {
				work = append(work, e.To)
			}
		}
	}
	for i := range f.States {
		f.States[i].Unreachable = !seen[i]
		f.States[i].DeadEnd = seen[i] && !slices.ContainsFunc(f.Edges,
			func(e Edge) bool { return e.From == i && e.To != i })
	}
}

// walk finds the next states of one state.
type walk struct {
	*cofactor
	s     state
	next  []rtl.SigBit
	en    []rtl.SigBit
	rst   *rtl.Reg // its reset is a transition, gated by en or not
	gated bool
	enum  map[rtl.SigBit]rtl.SigBit
	from  int
	left  int
	loads bool // a next value is another enumeration's
	// partial: a value that is no literal, or too many paths.
	partial bool
}

type path struct {
	when []Cond
	to   int
}

// paths returns the next states under the assumptions made so far, with
// the further conditions of each.
func (g *walk) paths() []path {
	if g.left--; g.left < 0 {
		g.partial = true
	}
	if g.loads || g.partial {
		return nil
	}
	if !g.gated {
		if ps, done := g.reset(); done {
			return ps
		}
	}
	if len(g.en) > 0 {
		switch v := g.bit(g.en[0]); v.v {
		case tri0:
			return []path{{to: g.from}}
		case triOpen:
			return g.split(v.atom)
		case triX:
			g.partial = true
			return nil
		}
	}
	if g.gated {
		if ps, done := g.reset(); done {
			return ps
		}
	}
	code := make([]byte, len(g.next))
	open := -1
	same := true // all bits are those of one other enumeration
	var from rtl.SigBit
	for i, b := range g.next {
		v := g.bit(b)
		switch v.v {
		case tri0, tri1:
			code[len(code)-1-i] = '0' + byte(v.v)
			same = false
		case triX:
			g.partial = true
			return nil
		case triOpen:
			if open < 0 {
				open = i
			}
			e, ok := g.enum[v.atom]
			same = same && ok && (i == 0 || e == from) &&
				g.plain(v.atom)
			from = e
		}
	}
	if open >= 0 {
		if same {
			g.loads = true
			return nil
		}
		return g.split(g.bit(g.next[open]).atom)
	}
	to := codeIndex(g.s.typ, rtl.Const(code))
	if to < 0 {
		g.partial = true
		return nil
	}
	return []path{{to: to}}
}

// reset returns the next states if the reset decides them, or if more
// must be known to say so.
func (g *walk) reset() ([]path, bool) {
	if g.rst == nil {
		return nil, false
	}
	v := g.bit(g.rst.Rst.Bits()[0])
	switch v.v {
	case triOpen:
		return g.split(v.atom), true
	case triX:
		g.partial = true
		return nil, true
	}
	if (v.v == tri1) == g.rst.RstLow {
		return nil, false
	}
	to := codeIndex(g.s.typ, g.rst.Value.Slice(g.s.at, g.s.w))
	if to < 0 {
		g.partial = true
		return nil, true
	}
	return []path{{to: to}}, true
}

// plain reports whether b is no logic.
func (g *walk) plain(b rtl.SigBit) bool {
	id := g.x.driver[b.Net]
	return id == 0 || !g.x.m.Cell(id).Kind.Comb()
}

func (g *walk) split(b rtl.SigBit) []path {
	var sides [2][]path
	for v := range sides {
		g.fix(b, tri(v))
		sides[v] = g.paths()
	}
	g.unfix(b)
	if slices.EqualFunc(sides[0], sides[1], func(a, b path) bool {
		return a.to == b.to && slices.Equal(a.when, b.when)
	}) {
		return sides[0]
	}
	var out []path
	for v := 1; v >= 0; v-- {
		for _, p := range sides[v] {
			p.when = append([]Cond{{b, v == 1}}, p.when...)
			out = append(out, p)
		}
	}
	return out
}

// Encoding names the encoding of an enumeration: "binary" if the codes
// are the positions, "one-hot", or else "user".
func Encoding(t *rtl.Type) string {
	binary, hot := true, true
	pos := rtl.BinaryCodes(len(t.Literals))
	for i, l := range t.Literals {
		binary = binary && l.Code == pos[i]
		hot = hot && l.Code == hotCode(len(t.Literals), i)
	}
	switch {
	case binary:
		return "binary"
	case hot:
		return "one-hot"
	}
	return "user"
}

func hotCode(n, i int) rtl.Const {
	return rtl.Const(strings.Repeat("0", n-1-i) + "1" +
		strings.Repeat("0", i))
}

// noteFSM records f on its module.
func noteFSM(m *rtl.Module, f *FSM, was string) {
	name := func(i int) string { return f.States[i].Name }
	var edges, lost, dead []string
	for _, e := range f.Edges {
		edges = append(edges, name(e.From)+">"+name(e.To))
	}
	for _, s := range f.States {
		if s.Unreachable {
			lost = append(lost, s.Name)
		}
		if s.DeadEnd {
			dead = append(dead, s.Name)
		}
	}
	reset, partial := "", ""
	if f.Reset >= 0 {
		reset = name(f.Reset)
	}
	if f.Partial {
		partial = "yes"
	}
	note(m, NoteFSM, f.Name, f.Srcs,
		rtl.Attr{Key: "encoding", Value: f.Encoding},
		rtl.Attr{Key: "states", Value: strconv.Itoa(len(f.States))},
		rtl.Attr{Key: "reset", Value: reset},
		rtl.Attr{Key: "edges", Value: strings.Join(edges, " ")},
		rtl.Attr{Key: "unreachable", Value: strings.Join(lost, " ")},
		rtl.Attr{Key: "dead_ends", Value: strings.Join(dead, " ")},
		rtl.Attr{Key: "partial", Value: partial},
		rtl.Attr{Key: "was", Value: was})
}
