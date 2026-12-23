package main

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

// This file makes single changes to the real sides of the proofs, of every
// kind that a file can have. Each must be refused by the list of
// rtl_allow.go or by a check behind it, or be refuted by the solver, or do
// nothing, for a reason that is written down (rtl_mutants.go).

// A mutation is one kind of change. do makes the change at a place it
// chooses with r, and says what it did; "" is a design without a place
// for it.
type mutation struct {
	kind string
	// refused: the list must refuse every one.
	refused bool
	do      func(m *mutator) string
}

// A mutator has the design that is changed.
type mutator struct {
	n      *export.Netlist
	mapped bool
	seed   uint64
	// why says why the last change does nothing, if that is plain to see.
	why string
}

func newMutator(n *export.Netlist, mapped bool, seed string) *mutator {
	h := fnv.New64a()
	h.Write([]byte(seed))
	return &mutator{n: n, mapped: mapped, seed: h.Sum64()}
}

// pick returns a number below n (splitmix64).
func (m *mutator) pick(n int) int {
	m.seed += 0x9e3779b97f4a7c15
	z := m.seed
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return int((z ^ z>>31) % uint64(n))
}

// A place is a cell of a module, and one of its pins or parameters.
type place struct {
	m *export.Module
	c *export.Cell
	i int
}

func (p place) String() string {
	return strings.TrimPrefix(p.m.ID, `\`) + " " + p.c.ID
}

// one chooses one of the places, "" if there is none.
func one[T any](m *mutator, all []T, f func(T) string) string {
	if len(all) == 0 {
		return ""
	}
	return f(all[m.pick(len(all))])
}

// tops are the modules with contents, models the others.
//
//nolint:unparam // recorded proofs
func (m *mutator) modules(models bool) []*export.Module {
	var out []*export.Module
	for _, x := range m.n.Modules {
		if (len(x.Cells) == 0) == models {
			out = append(out, x)
		}
	}
	return out
}

func (m *mutator) cells(ok func(c *export.Cell) bool) []place {
	var out []place
	for _, x := range m.modules(false) {
		for i := range x.Cells {
			if ok == nil || ok(&x.Cells[i]) {
				out = append(out, place{x, &x.Cells[i], i})
			}
		}
	}
	return out
}

func (m *mutator) pins(ok func(c *export.Cell, p export.PortConn) bool,
) []place {
	var out []place
	for _, p := range m.cells(nil) {
		for i, q := range p.c.Ports {
			if len(q.Sig) > 0 && ok(p.c, q) {
				out = append(out, place{p.m, p.c, i})
			}
		}
	}
	return out
}

func (m *mutator) params(ok func(p export.Prop) bool) []place {
	var out []place
	for _, p := range m.cells(nil) {
		for i, q := range p.c.Params {
			if ok == nil || ok(q) {
				out = append(out, place{p.m, p.c, i})
			}
		}
	}
	return out
}

// output reports whether a pin drives what it is connected to. The
// reader of RTLIL does not know that of an instance.
func (m *mutator) output(c *export.Cell, p export.PortConn) bool {
	if sub := m.n.Module(c.Type); sub != nil {
		for _, w := range sub.Wires[1:] {
			if w.ID == p.ID && w.Port > 0 {
				return w.Dir == rtl.Out
			}
		}
	}
	return p.HasDir && p.Dir == rtl.Out
}

func (m *mutator) input(c *export.Cell, p export.PortConn) bool {
	return !m.output(c, p)
}

func (m *mutator) bit(s rtl.Sig, at int, to rtl.SigBit) rtl.Sig {
	b := slices.Clone(s.Bits())
	b[at] = to
	return rtl.FromBits(b)
}

// setBit changes one bit of an input to something else.
func (m *mutator) setBit(what string, to func(x *export.Module,
	old rtl.SigBit) (rtl.SigBit, bool),
) func(m *mutator) string {
	return func(m *mutator) string {
		all := m.pins(m.input)
		for range 100 {
			if len(all) == 0 {
				return ""
			}
			p := all[m.pick(len(all))]
			q := &p.c.Ports[p.i]
			at := m.pick(q.Sig.Width())
			b, ok := to(p.m, q.Sig.Bits()[at])
			if !ok {
				continue
			}
			q.Sig = m.bit(q.Sig, at, b)
			m.why = unusedPin(p.c, q.ID, at)
			return fmt.Sprintf("%v %s[%d] %s", p, q.ID, at, what)
		}
		return ""
	}
}

// unusedPin says why a block RAM does not use a bit of a pin, as in
// cells_sim.v: MASK counts only in the mode of 16 bits, which has 8 bits
// of address; that of 8 bits uses every other bit of WDATA and one more
// of the address, that of 2 bits two of WDATA and all of the address.
func unusedPin(c *export.Cell, pin string, at int) string {
	if c.Type != `\SB_RAM40_4K` {
		return ""
	}
	mode := func(p string) int {
		v, _ := c.Param(p)
		n, _ := v.Bits.Uint64()
		return int(n)
	}
	w := mode("WRITE_MODE")
	switch pin {
	case `\MASK`:
		if w == 0 {
			return ""
		}
	case `\WDATA`:
		if w == 0 || w == 1 && at%2 == 0 || w == 3 && at%8 == 3 ||
			w == 2 {
			return ""
		}
	case `\WADDR`:
		if at < 8+w {
			return ""
		}
	case `\RADDR`:
		if at < 8+mode("READ_MODE") {
			return ""
		}
	default:
		return ""
	}
	return "the mode of the block RAM does not use this bit"
}

// unusedRow says why no input of a LUT selects a bit of its table.
func unusedRow(c *export.Cell, param string, at int) string {
	if param != `\LUT_INIT` {
		return ""
	}
	for i := range 4 {
		b, ok := c.Port(fmt.Sprint("I", i)).Const()
		if ok && len(b) == 1 && b[0] != "01"[at>>i&1] {
			return fmt.Sprintf("I%d is %s, so nothing selects this row", i,
				b)
		}
	}
	return ""
}

// unread says that no cell, port or name that is read reads what s names:
// it is only another name of a net.
func unread(x *export.Module, s rtl.Sig) string {
	read := map[rtl.SigBit]bool{}
	for _, c := range x.Cells {
		for _, p := range c.Ports {
			for _, b := range p.Sig.Bits() {
				read[b] = true
			}
		}
	}
	for more := true; more; {
		more = false
		for _, k := range x.Conns {
			r := k.R.Bits()
			for i, b := range k.L.Bits() {
				if (read[b] || x.Wires[b.Net].Port > 0) &&
					i < len(r) && !read[r[i]] {
					read[r[i]], more = true, true
				}
			}
		}
	}
	for _, b := range s.Bits() {
		if read[b] || x.Wires[b.Net].Port > 0 {
			return ""
		}
	}
	return "nothing reads this name of the net"
}

func constantBit(b rtl.Bit) func(*mutator) string {
	return func(m *mutator) string {
		return m.setBit("is "+b.String(), func(_ *export.Module,
			old rtl.SigBit) (rtl.SigBit, bool) {
			return rtl.SigBit{Const: b}, old.Net != 0 || old.Const != b
		})(m)
	}
}

// other is a bit of another wire that something drives.
func (m *mutator) other(x *export.Module, old rtl.SigBit) (rtl.SigBit,
	bool) {
	for range 100 {
		c := x.Cells[m.pick(len(x.Cells))]
		for _, p := range c.Ports {
			if !m.output(&c, p) || p.Sig.Width() == 0 {
				continue
			}
			b := p.Sig.Bits()[m.pick(p.Sig.Width())]
			return b, b != old
		}
	}
	return old, false
}

func (m *mutator) wires(ok func(w export.Wire) bool) []*export.Wire {
	var out []*export.Wire
	for _, x := range m.modules(false) {
		for i := range x.Wires[1:] {
			if ok(x.Wires[i+1]) {
				out = append(out, &x.Wires[i+1])
			}
		}
	}
	return out
}

//nolint:unused // recorded proofs
func isPort(w export.Wire) bool { return w.Port > 0 }

// top is the module that is no model and has no instance.
func (m *mutator) top() *export.Module {
	for _, x := range m.modules(false) {
		if len(m.cells(func(c *export.Cell) bool {
			return c.Type == x.ID
		})) == 0 {
			return x
		}
	}
	return m.n.Modules[0]
}

func (m *mutator) ports(f func(x *export.Module, w *export.Wire) string,
) string {
	x := m.top()
	var all []int
	for i, w := range x.Wires {
		if w.Port > 0 {
			all = append(all, i)
		}
	}
	return one(m, all, func(i int) string {
		id := x.Wires[i].ID
		if s := f(x, &x.Wires[i]); s != "" {
			return id + " " + s
		}
		return ""
	})
}

func oneBits(s string) export.Value {
	return export.Value{Bits: rtl.Const(s)}
}

// siblings are types with the same pins and parameters.
var siblings = [][]string{
	{"$and", "$or", "$xor", "$add", "$sub"},
	{"$eq", "$ne", "$lt"},
	{"$not", "$logic_not", "$reduce_or"},
	{`\SB_DFFR`, `\SB_DFFSR`},
}

// attribute adds an attribute to a module, a cell or a wire.
func attribute(id string, v export.Value) func(m *mutator) string {
	return func(m *mutator) string {
		p := export.Prop{ID: id, Value: v}
		switch m.pick(3) {
		case 0:
			x := m.modules(false)
			y := x[m.pick(len(x))]
			y.Attrs = append(y.Attrs, p)
			return y.ID + " has " + id
		case 1:
			return one(m, m.cells(nil), func(c place) string {
				c.c.Attrs = append(c.c.Attrs, p)
				return c.String() + " has " + id
			})
		}
		return one(m, m.wires(func(export.Wire) bool { return true }),
			func(w *export.Wire) string {
				w.Attrs = append(w.Attrs, p)
				return w.ID + " has " + id
			})
	}
}

func setParam(what string, f func(m *mutator, v rtl.Const) (rtl.Const,
	bool),
) func(m *mutator) string {
	return func(m *mutator) string {
		all := m.params(func(p export.Prop) bool {
			return !p.Value.IsText && p.Value.Bits != ""
		})
		for range 100 {
			if len(all) == 0 {
				return ""
			}
			p := all[m.pick(len(all))]
			v := &p.c.Params[p.i].Value
			old := v.Bits
			b, ok := f(m, old)
			if !ok {
				continue
			}
			v.Bits = b
			at := 0
			for at < len(b)-1 && at < len(old)-1 &&
				b[len(b)-1-at] == old[len(old)-1-at] {
				at++
			}
			m.why = unusedRow(p.c, p.c.Params[p.i].ID, at)
			return fmt.Sprintf("%v %s[%d] %s", p, p.c.Params[p.i].ID, at,
				what)
		}
		return ""
	}
}

func setAt(v rtl.Const, at int, c byte) rtl.Const {
	b := []byte(v)
	b[len(b)-1-at] = c
	return rtl.Const(b)
}

// mutations are all kinds.
var mutations = []mutation{
	// Cells.
	{"cell gone", false, func(m *mutator) string {
		return one(m, m.cells(nil), func(p place) string {
			s := p.String()
			p.m.Cells = slices.Delete(p.m.Cells, p.i, p.i+1)
			return s
		})
	}},
	{"cell twice", true, func(m *mutator) string {
		return one(m, m.cells(nil), func(p place) string {
			c := *p.c
			c.ID += "$twice"
			s := p.String()
			p.m.Cells = append(p.m.Cells, c)
			return s
		})
	}},
	{"cell name twice", true, func(m *mutator) string {
		if m.mapped {
			return "" // the keys of a JSON object; see TestOneKey
		}
		return one(m, m.cells(nil), func(p place) string {
			s := p.String()
			c := *p.c
			p.m.Cells = slices.Insert(p.m.Cells, p.i, c)
			return s
		})
	}},
	{"cell type", false, func(m *mutator) string {
		var all []place
		for _, s := range siblings {
			all = append(all, m.cells(func(c *export.Cell) bool {
				return slices.Contains(s, c.Type)
			})...)
		}
		return one(m, all, func(p place) string {
			old := p.c.Type
			for _, s := range siblings {
				if i := slices.Index(s, old); i >= 0 {
					p.c.Type = s[(i+1+m.pick(len(s)-1))%len(s)]
				}
			}
			return fmt.Sprintf("%v %s is %s", p, old, p.c.Type)
		})
	}},
	{"cell type unknown", true, func(m *mutator) string {
		types := []string{"$dlatch", "$tribuf", "$assume", "$anyseq",
			"$print", "$lut", `\SB_IO`, `\SB_DFFN`, "$div"}
		return one(m, m.cells(nil), func(p place) string {
			p.c.Type = types[m.pick(len(types))]
			return p.String() + " is " + p.c.Type
		})
	}},
	{"property", true, func(m *mutator) string {
		types := []string{"$assume", "$assert", "$cover", "$live",
			"$fair"}
		x := m.top()
		t := types[m.pick(len(types))]
		x.Cells = append(x.Cells, export.Cell{ID: `\claim`, Type: t,
			Ports: []export.PortConn{
				{ID: `\A`, HasDir: true, Sig: rtl.C("0")},
				{ID: `\EN`, HasDir: true, Sig: rtl.C("1")},
			}})
		return t
	}},
	// Pins.
	{"pin gone", false, func(m *mutator) string {
		return one(m, m.pins(func(*export.Cell, export.PortConn) bool {
			return true
		}), func(p place) string {
			s := p.String() + " " + p.c.Ports[p.i].ID
			p.c.Ports = slices.Delete(p.c.Ports, p.i, p.i+1)
			return s
		})
	}},
	{"pin more", true, func(m *mutator) string {
		return one(m, m.cells(nil), func(p place) string {
			p.c.Ports = append(p.c.Ports, export.PortConn{ID: `\SPARE`,
				HasDir: true, Sig: rtl.C("1")})
			return p.String()
		})
	}},
	{"pin narrow", true, func(m *mutator) string {
		return one(m, m.pins(func(_ *export.Cell,
			p export.PortConn) bool {
			return p.Sig.Width() > 1
		}), func(p place) string {
			q := &p.c.Ports[p.i]
			q.Sig = q.Sig.Slice(0, q.Sig.Width()-1)
			return p.String() + " " + q.ID
		})
	}},
	{"pin wide", true, func(m *mutator) string {
		return one(m, m.pins(m.input), func(p place) string {
			q := &p.c.Ports[p.i]
			q.Sig = rtl.Cat(rtl.C("0"), q.Sig)
			return p.String() + " " + q.ID
		})
	}},
	{"pin 0", false, constantBit(rtl.Zero)},
	{"pin 1", false, constantBit(rtl.One)},
	{"pin x", false, constantBit(rtl.X)},
	{"pin z", true, constantBit(rtl.Z)},
	{"pin other", false, func(m *mutator) string {
		return m.setBit("is another", m.other)(m)
	}},
	{"pin open", true, func(m *mutator) string {
		return m.setBit("is open", func(x *export.Module,
			_ rtl.SigBit) (rtl.SigBit, bool) {
			x.Wires = append(x.Wires, export.Wire{ID: `\nothing`,
				Width: 1})
			return rtl.SigBit{Net: rtl.NetID(len(x.Wires) - 1)}, true
		})(m)
	}},
	{"pins swapped", false, func(m *mutator) string {
		return one(m, m.cells(func(c *export.Cell) bool {
			a, b := c.Port("I0"), c.Port("I1")
			if len(a) == 0 {
				a, b = c.Port("A"), c.Port("B")
			}
			return len(a) > 0 && a.Width() == b.Width() && !a.Same(b)
		}), func(p place) string {
			var at []int
			for i, q := range p.c.Ports {
				if slices.Contains([]string{`\A`, `\B`, `\I0`, `\I1`},
					q.ID) {
					at = append(at, i)
				}
			}
			a, b := &p.c.Ports[at[0]], &p.c.Ports[at[1]]
			a.Sig, b.Sig = b.Sig, a.Sig
			return p.String()
		})
	}},
	{"pin bits swapped", false, func(m *mutator) string {
		//nolint:revive // recorded proofs
		return one(m, m.pins(func(c *export.Cell,
			p export.PortConn) bool {
			b := p.Sig.Bits()
			return len(b) > 1 && b[0] != b[len(b)-1]
		}), func(p place) string {
			q := &p.c.Ports[p.i]
			b := slices.Clone(q.Sig.Bits())
			b[0], b[len(b)-1] = b[len(b)-1], b[0]
			q.Sig = rtl.FromBits(b)
			return p.String() + " " + q.ID
		})
	}},
	{"pin direction", true, func(m *mutator) string {
		if !m.mapped {
			return "" // RTLIL does not say it
		}
		return one(m, m.pins(func(*export.Cell, export.PortConn) bool {
			return true
		}), func(p place) string {
			q := &p.c.Ports[p.i]
			q.Dir = map[rtl.Dir]rtl.Dir{rtl.In: rtl.Out}[q.Dir]
			return p.String() + " " + q.ID
		})
	}},
	// Parameters.
	{"parameter gone", true, func(m *mutator) string {
		return one(m, m.params(nil), func(p place) string {
			s := p.String() + " " + p.c.Params[p.i].ID
			p.c.Params = slices.Delete(p.c.Params, p.i, p.i+1)
			return s
		})
	}},
	{"parameter more", true, func(m *mutator) string {
		names := []string{`\SPARE`, `\INIT_FILE`, `\NEG_TRIGGER2`}
		return one(m, m.cells(nil), func(p place) string {
			id := names[m.pick(len(names))]
			p.c.Params = append(p.c.Params, export.Prop{ID: id,
				Value: oneBits("1")})
			return p.String() + " " + id
		})
	}},
	{"parameter bit", false, setParam("is flipped", func(m *mutator,
		v rtl.Const) (rtl.Const, bool) {
		at := m.pick(len(v))
		c := v[len(v)-1-at]
		if c != '0' && c != '1' {
			return v, false
		}
		return setAt(v, at, c^1), true
	})},
	{"parameter x", false, setParam("is x", func(m *mutator,
		v rtl.Const) (rtl.Const, bool) {
		at := m.pick(len(v))
		return setAt(v, at, 'x'), v[len(v)-1-at] != 'x'
	})},
	{"parameter z", true, setParam("is z", func(m *mutator,
		v rtl.Const) (rtl.Const, bool) {
		return setAt(v, m.pick(len(v)), 'z'), true
	})},
	{"parameter text", true, func(m *mutator) string {
		return one(m, m.params(func(p export.Prop) bool {
			return !p.Value.IsText
		}), func(p place) string {
			p.c.Params[p.i].Value = export.Value{Text: "ON", IsText: true}
			return p.String() + " " + p.c.Params[p.i].ID
		})
	}},
	// Ports of the top.
	{"port gone", true, func(m *mutator) string {
		return m.ports(func(x *export.Module, w *export.Wire) string {
			for i := range x.Wires {
				if x.Wires[i].Port > w.Port {
					x.Wires[i].Port--
				}
			}
			w.Port = 0
			return "is no port"
		})
	}},
	{"port more", true, func(m *mutator) string {
		x := m.top()
		n := 0
		for _, w := range x.Wires {
			n = max(n, w.Port)
		}
		dir := []rtl.Dir{rtl.In, rtl.Out}[m.pick(2)]
		x.Wires = append(x.Wires, export.Wire{ID: `\spare`, Width: 1,
			Port: n + 1, Dir: dir})
		if dir == rtl.Out {
			x.Conns = append(x.Conns, export.Connect{
				L: rtl.Sig{{Net: rtl.NetID(len(x.Wires) - 1),
					Width: 1}}, R: rtl.C("0")})
		}
		return dir.String() + " spare"
	}},
	{"port name", true, func(m *mutator) string {
		return m.ports(func(_ *export.Module, w *export.Wire) string {
			w.ID += "_"
			return "is " + w.ID
		})
	}},
	{"port direction", true, func(m *mutator) string {
		return m.ports(func(_ *export.Module, w *export.Wire) string {
			w.Dir = []rtl.Dir{rtl.In, rtl.Out, rtl.InOut}[(int(w.Dir)+1+
				m.pick(2))%3]
			return "is an " + w.Dir.String()
		})
	}},
	{"port width", true, func(m *mutator) string {
		return m.ports(func(x *export.Module, w *export.Wire) string {
			w.Width++
			if w.Dir == rtl.Out {
				i := rtl.NetID(slices.IndexFunc(x.Wires,
					func(o export.Wire) bool { return o.ID == w.ID }))
				x.Conns = append(x.Conns, export.Connect{
					L: rtl.Sig{{Net: i, Lo: w.Width - 1, Width: 1}},
					R: rtl.C("0")})
			}
			return "is wider"
		})
	}},
	{"port order", false, func(m *mutator) string {
		return m.ports(func(x *export.Module, w *export.Wire) string {
			for i := range x.Wires {
				if o := &x.Wires[i]; o != w && o.Port > 0 {
					o.Port, w.Port = w.Port, o.Port
					return "changes places with " + o.ID
				}
			}
			return ""
		})
	}},
	// Wires and connections.
	{"wire name", false, func(m *mutator) string {
		return one(m, m.wires(func(w export.Wire) bool {
			return w.Port == 0
		}), func(w *export.Wire) string {
			w.ID += "$other"
			return w.ID
		})
	}},
	{"wire name twice", true, func(m *mutator) string {
		if m.mapped {
			return ""
		}
		x := m.top()
		w := x.Wires[1+m.pick(len(x.Wires)-1)]
		w.Port = 0
		x.Wires = append(x.Wires, w)
		return w.ID
	}},
	{"wire more", false, func(m *mutator) string {
		x := m.top()
		x.Wires = append(x.Wires, export.Wire{ID: `\nothing`, Width: 3})
		return "nothing"
	}},
	{"two drivers", true, func(m *mutator) string {
		return one(m, m.pins(m.output), func(p place) string {
			b := p.c.Ports[p.i].Sig.Bits()[0]
			p.m.Conns = append(p.m.Conns, export.Connect{
				L: rtl.FromBits([]rtl.SigBit{b}), R: rtl.C("0")})
			return p.String() + " " + p.c.Ports[p.i].ID
		})
	}},
	{"connection gone", false, m1(func(m *mutator, x *export.Module,
		i int) string {
		s := x.Wires[x.Conns[i].L[0].Net].ID
		m.why = unread(x, x.Conns[i].L)
		x.Conns = slices.Delete(x.Conns, i, i+1)
		return s
	})},
	{"connection other", false, m1(func(m *mutator, x *export.Module,
		i int) string {
		k := &x.Conns[i]
		at := m.pick(k.R.Width())
		b, ok := m.other(x, k.R.Bits()[at])
		if !ok {
			return ""
		}
		k.R = m.bit(k.R, at, b)
		m.why = unread(x, k.L)
		return fmt.Sprintf("%s[%d]", x.Wires[k.L[0].Net].ID, at)
	})},
	{"connection inverted", false, m1(func(m *mutator, x *export.Module,
		i int) string {
		k := &x.Conns[i]
		for at, b := range k.R.Bits() {
			if b.Net == 0 && b.Const.Defined() {
				b.Const ^= 1
				k.R = m.bit(k.R, at, b)
				m.why = unread(x, k.L)
				return fmt.Sprintf("%s[%d]", x.Wires[k.L[0].Net].ID, at)
			}
		}
		return ""
	})},
	{"loop", true, func(m *mutator) string {
		x := m.top()
		n := rtl.NetID(len(x.Wires))
		x.Wires = append(x.Wires, export.Wire{ID: `\loop`, Width: 1},
			export.Wire{ID: `\loop2`, Width: 1})
		a, b := rtl.Sig{{Net: n, Width: 1}}, rtl.Sig{{Net: n + 1,
			Width: 1}}
		x.Conns = append(x.Conns, export.Connect{L: a, R: b},
			export.Connect{L: b, R: a})
		return "loop"
	}},
	// Attributes.
	{"attribute with a meaning", true, func(m *mutator) string {
		ids := []string{`\keep`, `\blackbox`, `\whitebox`,
			`\keep_hierarchy`, `\nomem2reg`, `\ram_style`, `\onehot`,
			`\gclk`, `\anyseq`, `\anyconst`, `\parallel_case`,
			`\techmap_autopurge`, `\replaced_by_gclk`, `\defaultvalue`}
		return attribute(ids[m.pick(len(ids))], oneBits("1"))(m)
	}},
	{"attribute top", true, attribute(`\top`, oneBits("0"))},
	{"attribute src", false, attribute(`\src`,
		export.Value{Text: "a.vhd:1", IsText: true})},
	{"attributes gone", false, func(m *mutator) string {
		return one(m, m.wires(func(w export.Wire) bool {
			return len(w.Attrs) > 0 && !slices.ContainsFunc(w.Attrs,
				func(p export.Prop) bool { return p.ID == `\init` })
		}), func(w *export.Wire) string {
			w.Attrs = nil
			return w.ID
		})
	}},
	{"init more", false, func(m *mutator) string {
		return one(m, m.wires(func(w export.Wire) bool {
			return !slices.ContainsFunc(w.Attrs, func(p export.Prop) bool {
				return p.ID == `\init`
			})
		}), func(w *export.Wire) string {
			w.Attrs = append(w.Attrs, export.Prop{ID: `\init`,
				Value: oneBits(strings.Repeat("1", w.Width))})
			return w.ID
		})
	}},
	//nolint:revive // recorded proofs
	{"init bit", false, m2(func(m *mutator, w *export.Wire,
		p *export.Prop) string {
		v := p.Value.Bits
		at := strings.LastIndexAny(string(v), "01")
		p.Value.Bits = setAt(v, len(v)-1-at, v[at]^1)
		return fmt.Sprintf("%s[%d]", w.ID, len(v)-1-at)
	})},
	//nolint:revive // recorded proofs
	{"init width", true, m2(func(m *mutator, w *export.Wire,
		p *export.Prop) string {
		p.Value.Bits += "0"
		return w.ID
	})},
	// Modules.
	{"module more", true, func(m *mutator) string {
		m.n.Modules = append(m.n.Modules, &export.Module{ID: `\spare`,
			Wires: make([]export.Wire, 1)})
		return "spare"
	}},
	{"model gone", true, model(func(m *mutator, i int) {
		m.n.Modules = slices.Delete(m.n.Modules, i, i+1)
	})},
	{"model no black box", true, model(func(m *mutator, i int) {
		x := m.n.Modules[i]
		x.Attrs = slices.DeleteFunc(x.Attrs, func(p export.Prop) bool {
			return p.ID == `\blackbox`
		})
	})},
	{"model port gone", true, model(func(m *mutator, i int) {
		x := m.n.Modules[i]
		x.Wires = x.Wires[:len(x.Wires)-1]
	})},
	{"model with contents", true, model(func(m *mutator, i int) {
		x := m.n.Modules[i]
		x.Cells = append(x.Cells, export.Cell{ID: `\claim`,
			Type: "$assume", Ports: []export.PortConn{{ID: `\A`,
				HasDir: true, Sig: rtl.C("0")}, {ID: `\EN`,
				HasDir: true, Sig: rtl.C("1")}}})
	})},
}

// m1 chooses a connection, m2 a wire with an init.
func m1(f func(m *mutator, x *export.Module, i int) string,
) func(m *mutator) string {
	return func(m *mutator) string {
		type at struct {
			x *export.Module
			i int
		}
		var all []at
		for _, x := range m.modules(false) {
			for i := range x.Conns {
				all = append(all, at{x, i})
			}
		}
		for range 100 {
			if s := one(m, all, func(a at) string {
				return f(m, a.x, a.i)
			}); s != "" || len(all) == 0 {
				return s
			}
		}
		return ""
	}
}

func m2(f func(m *mutator, w *export.Wire, p *export.Prop) string,
) func(m *mutator) string {
	return func(m *mutator) string {
		var all []func() string
		for _, w := range m.wires(func(export.Wire) bool { return true }) {
			for i := range w.Attrs {
				if w.Attrs[i].ID == `\init` {
					all = append(all, func() string {
						return f(m, w, &w.Attrs[i])
					})
				}
			}
		}
		return one(m, all, func(f func() string) string { return f() })
	}
}

func model(f func(m *mutator, i int)) func(m *mutator) string {
	return func(m *mutator) string {
		var all []int
		for i, x := range m.n.Modules {
			if m.mapped && len(x.Cells) == 0 {
				all = append(all, i)
			}
		}
		return one(m, all, func(i int) string {
			id := m.n.Modules[i].ID
			f(m, i)
			return id
		})
	}
}

// mutate makes one change to the text of a side. It returns "" if the side
// has no place for it. why says why the change does nothing, if it can.
func mutate(name string, text []byte, k mutation, i int) (what string,
	out []byte, why string, err error) {
	json := strings.HasSuffix(name, "netlist")
	read := export.ReadRTLIL
	if json {
		read = export.ReadJSON
	}
	n, err := read(text)
	if err != nil {
		return "", nil, "", err
	}
	m := newMutator(n, json, fmt.Sprintf("%s %s %d", name, k.kind, i))
	what = k.do(m)
	if what == "" {
		return "", nil, "", nil
	}
	if json {
		return what, n.JSON(), m.why, nil
	}
	return what, n.RTLIL(), m.why, nil
}
