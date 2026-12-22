// Package rtltest generates random valid RTL designs (P5) for the
// property tests of every tool that reads the IR: text round trips,
// passes that must preserve behaviour, exporters, mappers and the model
// checker.
package rtltest

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// Config selects what a random design contains.
type Config struct {
	Cells    int  // operators per module, 20 if 0
	MaxWidth int  // of a net, 9 if 0
	Hier     bool // instances, some through inout ports
	// Loops adds combinational cycles, real or word-level only. Without
	// it Tri with Hier can still close one through a shared pad.
	Loops   bool
	Mems    bool
	Tri     bool // tribufs
	Latches bool
	Clocks  bool // a second clock and derived clocks
	Defined bool // no x, z or - constants and every init set
}

// All is the configuration with everything on.
var All = Config{
	Hier: true, Loops: true, Mems: true, Tri: true, Latches: true,
	Clocks: true,
}

// Rand is a small deterministic generator.
type Rand struct{ s env.SplitMix64 }

// NewRand returns a generator started from seed.
func NewRand(seed uint64) *Rand {
	return &Rand{env.SplitMix64{State: seed}}
}

// Uint64 returns the next number.
func (r *Rand) Uint64() uint64 { return r.s.Uint64() }

// Intn returns a number from 0 to n-1.
func (r *Rand) Intn(n int) int { return int(r.Uint64() % uint64(n)) }

// Bool returns true one time in n.
func (r *Rand) Bool(n int) bool { return r.Intn(n) == 0 }

// Const returns a random constant of the characters in from.
func (r *Rand) Const(width int, from string) rtl.Const {
	b := make([]byte, width)
	for i := range b {
		b[i] = from[r.Intn(len(from))]
	}
	return rtl.Const(b)
}

type gen struct {
	*Rand
	c    Config
	d    *rtl.Design
	m    *rtl.Module
	b    *rtl.Builder
	pool []rtl.NetID // nets that may be read
	bits string
}

// Random returns a valid design with the ports clk (and clk2), rst and
// some data ports, as a pure function of seed and c. Every module's
// logic can be reached from its outputs.
func Random(seed uint64, c Config) *rtl.Design {
	if c.Cells == 0 {
		c.Cells = 20
	}
	if c.MaxWidth == 0 {
		c.MaxWidth = 9
	}
	g := &gen{Rand: NewRand(seed), c: c, d: &rtl.Design{}}
	g.bits = "0011xz-"
	if c.Defined {
		g.bits = "01"
	}
	f := g.d.AddFile("rtl/b.vhd", "")
	g.d.AddFile("rtl/a.vhd", "00ff")
	g.d.Types = []rtl.Type{
		{Name: "logic", Width: 1},
		{
			Name: "state", Kind: rtl.EnumType, Width: 2,
			Literals: []rtl.Literal{
				{Name: "idle", Code: "00"}, {Name: "'1'", Code: "11"},
			},
		},
	}
	var subs []*rtl.Module
	if c.Hier {
		for i := range 2 {
			subs = append(subs, g.module(fmt.Sprintf("sub%d", i), subs, f))
		}
	}
	g.d.Top = g.module("top", subs, f).Name
	return g.d
}

func (g *gen) width() int {
	if g.Bool(3) {
		return 1
	}
	return 1 + g.Intn(g.c.MaxWidth)
}

// sig returns a random signal of the width made of slices.
func (g *gen) sig(width int) rtl.Sig {
	var out rtl.Sig
	for left := width; left > 0; {
		n := left
		if g.Bool(3) {
			n = 1 + g.Intn(left)
		}
		if g.Bool(8) {
			out = rtl.Cat(rtl.C(g.Const(n, g.bits)), out)
			left -= n
			continue
		}
		id := g.pool[g.Intn(len(g.pool))]
		w := g.m.Net(id).Width
		n = min(n, w)
		out = rtl.Cat(g.m.Sig(id).Slice(g.Intn(w-n+1), n), out)
		left -= n
	}
	return out
}

func (g *gen) add(s rtl.Sig) { g.pool = append(g.pool, s[0].Net) }

func (g *gen) module(
	name string, subs []*rtl.Module, f span.FileID,
) *rtl.Module {
	g.m = rtl.NewModule(name)
	m := g.m
	m.Library, m.Entity, m.Arch = "work", name, "rtl"
	m.Generics = []rtl.Param{{Name: "n", Int: -int64(g.Intn(9))}}
	b := rtl.NewBuilder(g.d, m)
	g.b, g.pool = b, nil
	b.Srcs = []rtl.Span{{File: f, Start: 1, End: 4}}
	clocks := []rtl.Sig{m.Sig(b.Port("clk", rtl.In, 1))}
	if g.c.Clocks {
		clocks = append(clocks, m.Sig(b.Port("clk2", rtl.In, 1)))
	}
	rst := b.Port("rst", rtl.In, 1)
	g.pool = append(g.pool, rst)
	for i := range 3 {
		g.pool = append(g.pool,
			b.Port(fmt.Sprintf("in%d", i), rtl.In, g.width()))
	}
	// State first: anything may read it, and it is driven at the end.
	type state struct {
		q     rtl.NetID
		latch bool
	}
	var states []state
	for i := range 2 + g.c.Cells/6 {
		q := b.Net(fmt.Sprintf("r%d", i), g.width())
		states = append(states,
			state{q, g.c.Latches && g.c.Loops && g.Bool(4)})
		g.pool = append(g.pool, q)
	}
	// Forward nets close combinational cycles.
	var forward []rtl.NetID
	if g.c.Loops {
		for i := range 2 {
			n := b.Net(fmt.Sprintf("f%d", i), g.width())
			forward = append(forward, n)
			g.pool = append(g.pool, n)
		}
	}
	var pads []rtl.NetID
	if g.c.Tri {
		pads = append(pads, b.Port("pad", rtl.InOut, 1+g.Intn(4)))
		bus := b.Net("bus", 1+g.Intn(4))
		m.Net(bus).Tri = true
		pads = append(pads, bus)
	}
	for i := range g.c.Cells {
		b.Hint = fmt.Sprintf("n%d", i/3)
		b.Scope = ""
		if g.Bool(2) {
			b.Scope = fmt.Sprintf("gen(%d).p", i%3)
		}
		g.add(g.comb())
	}
	for i, p := range pads {
		w := m.Net(p).Width
		if i == 0 || !g.c.Loops {
			// Reading a bus before all its drivers exist could loop.
			for range 1 + g.Intn(2) {
				lo := g.Intn(w)
				b.Tribuf(m.Sig(p).Slice(lo, 1), g.sig(1), g.sig(1))
			}
			g.pool = append(g.pool, p)
			continue
		}
		g.pool = append(g.pool, p)
		b.Tribuf(m.Sig(p), g.sig(w), g.sig(1))
	}
	if g.c.Clocks {
		clocks = append(clocks, b.And(clocks[0], g.sig(1)),
			m.Sig(states[0].q).Slice(0, 1))
	}
	clock := func() rtl.Sig { return clocks[g.Intn(len(clocks))] }
	if g.c.Mems {
		g.memory(clock)
	}
	for i, s := range subs {
		g.instance(fmt.Sprintf("u%d", i), s, clocks, pads)
	}
	for _, n := range forward {
		b.Assign(n, g.sig(m.Net(n).Width))
	}
	for i, s := range states {
		r := g.reg(m.Net(s.q).Width, s.latch, rtl.C("0"))
		switch {
		case s.latch:
			b.Latch(s.q, r)
			continue
		case i == 0:
			r.Clock = clocks[0]
		default:
			r.Clock, r.ClockNeg = clock(), g.Bool(4)
		}
		b.Dff(s.q, r)
	}
	for i := range 3 {
		id := g.pool[len(g.pool)-1-g.Intn(min(len(g.pool), 8))]
		o := b.Port(fmt.Sprintf("out%d", i), rtl.Out, m.Net(id).Width)
		b.Assign(o, m.Sig(id))
	}
	b.Property(rtl.Assert, "p_ok", g.sig(1), rtl.C("1"))
	m.Aliases = append(m.Aliases, rtl.Alias{
		Path: "old name", Sig: g.sig(2), Type: "state",
	})
	m.Notes = append(m.Notes, rtl.Note{Kind: "counter", Subject: "r0"})
	m.Notes[0].SetAttr("why", "a \"quoted\"\nline")
	g.d.Modules = append(g.d.Modules, m)
	return m
}

func (g *gen) reg(w int, latch bool, clock rtl.Sig) rtl.Reg {
	r := rtl.Reg{Clock: clock, D: g.sig(w)}
	if latch {
		r.Clock, r.En = nil, g.sig(1)
	} else if g.Bool(2) {
		r.En = g.sig(1)
	}
	if g.c.Defined || g.Bool(2) {
		r.Init, r.InitFrom = g.Const(w, "01"), rtl.InitDecl
	}
	k := rtl.ResetKind(g.Intn(4))
	if latch {
		k = rtl.ResetKind(g.Intn(2))
	}
	r.Reset = k
	if k == rtl.ResetNone {
		return r
	}
	r.Rst, r.RstLow = g.m.Sig(g.b.M.FindNet("rst")), g.Bool(2)
	if g.Bool(4) {
		r.Rst = g.sig(1)
	}
	if k == rtl.ResetLoad {
		r.Load = g.sig(w)
		return r
	}
	r.Value = g.Const(w, "01")
	r.EnGatesReset = k == rtl.ResetSync && len(r.En) > 0 && g.Bool(2)
	return r
}

func (g *gen) comb() rtl.Sig {
	b := g.b
	w := g.width()
	if g.c.Latches && g.Bool(8) {
		q := b.Net("latch", w)
		b.Latch(q, g.reg(w, true, nil))
		return g.m.Sig(q)
	}
	kinds := rtl.Kinds()
	n := slices.Index(kinds, rtl.Demux) + 1
	k := kinds[g.Intn(n)]
	signed := k.TakesSigned() && g.Bool(2)
	switch k {
	case rtl.Not, rtl.Neg, rtl.ReduceAnd, rtl.ReduceOr, rtl.ReduceXor:
		return b.Unary(k, g.sig(w))
	case rtl.Mul:
		return b.MulTo(w, g.sig(g.width()), g.sig(g.width()), signed)
	case rtl.Macc:
		return b.Macc(w, g.sig(g.width()), g.sig(g.width()),
			g.sig(g.width()), signed, g.Bool(2))
	case rtl.Shl, rtl.Shr, rtl.Sshr:
		return b.Binary(k, g.sig(w), g.sig(1+g.Intn(4)), false)
	case rtl.Shiftx:
		return b.Shiftx(w, g.sig(g.width()), g.sig(1+g.Intn(4)))
	case rtl.Mux:
		return b.Mux(g.sig(1), g.sig(w), g.sig(w))
	case rtl.Pmux:
		var sel, cases []rtl.Sig
		for range 1 + g.Intn(4) {
			sel, cases = append(sel, g.sig(1)), append(cases, g.sig(w))
		}
		return b.Pmux(g.sig(w), sel, cases)
	case rtl.Bmux:
		n := 1 + g.Intn(3)
		return b.Bmux(w, g.sig(w<<n), g.sig(n))
	case rtl.Demux:
		return b.Demux(g.sig(w), g.sig(1+g.Intn(2)))
	}
	return b.Binary(k, g.sig(w), g.sig(w), signed)
}

func (g *gen) memory(clock func() rtl.Sig) {
	b := g.b
	x := rtl.Memory{Depth: 1 + g.Intn(9), Width: g.width()}
	for i := range 1 + g.Intn(2) {
		x.Writes = append(x.Writes, rtl.WritePort{
			Addr: g.sig(1 + g.Intn(4)), Data: g.sig(x.Width),
			En: g.sig(x.Width), Clock: clock(), ClockNeg: i == 1 && g.Bool(2),
		})
	}
	var added []rtl.NetID
	for i := range 1 + g.Intn(3) {
		r := rtl.ReadPort{
			Addr: g.sig(1 + g.Intn(4)),
			Data: b.Net(fmt.Sprintf("mem_q%d", i), x.Width),
		}
		added = append(added, r.Data)
		if g.Bool(2) {
			r.Clock = clock()
			for range x.Writes {
				k := rtl.Collision(g.Intn(3))
				if g.c.Defined {
					k = rtl.Collision(g.Intn(2))
				}
				r.Collide = append(r.Collide, k)
			}
			if g.Bool(2) {
				r.En = g.sig(1)
			}
			if g.Bool(2) {
				r.Rst, r.Value = g.sig(1), g.Const(x.Width, "01")
			}
			if g.c.Defined {
				r.Init = g.Const(x.Width, "01")
			}
		}
		x.Reads = append(x.Reads, r)
	}
	for a := range x.Depth {
		if g.c.Defined || g.Bool(2) {
			x.Init = append(x.Init, rtl.Word{
				Addr: a, Data: g.Const(x.Width, "01"),
			})
			x.InitFrom = rtl.InitDecl
		}
	}
	if g.c.Defined {
		x.InitFrom = rtl.InitDecl
	}
	b.Memory("mem", x)
	g.pool = append(g.pool, added...)
}

func (g *gen) instance(
	label string, of *rtl.Module, clocks []rtl.Sig, pads []rtl.NetID,
) {
	x := rtl.Instance{Of: of.Name}
	var added []rtl.NetID
	for _, p := range of.Ports {
		n := of.Net(p.Net)
		c := rtl.Conn{Port: n.Name, Dir: p.Dir}
		switch {
		case n.Name == "clk" || n.Name == "clk2":
			c.Sig = clocks[g.Intn(len(clocks))]
		case p.Dir == rtl.In:
			c.Sig = g.sig(n.Width)
		case p.Dir == rtl.Out:
			if g.Bool(4) {
				continue
			}
			id := g.b.Net(label+"_"+n.Name, n.Width)
			added = append(added, id)
			c.Sig = g.m.Sig(id)
		default:
			for range n.Width {
				pad := pads[g.Intn(len(pads))]
				w := g.m.Net(pad).Width
				c.Sig = rtl.Cat(g.m.Sig(pad).Slice(g.Intn(w), 1), c.Sig)
			}
		}
		x.Conns = append(x.Conns, c)
	}
	slices.SortFunc(x.Conns, func(a, b rtl.Conn) int {
		if a.Port < b.Port {
			return -1
		}
		return 1
	})
	g.b.Instance(label, x)
	g.pool = append(g.pool, added...)
}
