package export

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Options changes what an export contains, never what it means.
type Options struct {
	// Texts gives the text of a source file. Without it nothing gets a
	// src attribute.
	Texts rtl.Texts
	// Root is the trace path of the top module, for example tb.dut. It
	// goes in front of every gohard.path there.
	Root string
	// Mapped makes a cell that is no black box or primitive an error:
	// what a place and route tool reads has no others.
	Mapped bool
}

// path returns the trace path of a name of the top module.
func (o Options) path(name string) string {
	switch {
	case o.Root == "":
		return name
	case name == "":
		return o.Root
	}
	return o.Root + "." + name
}

// maxInit bounds the text of a memory's power-up words, in bits.
const maxInit = 1 << 26

// FromDesign converts d, which must be valid, to a netlist: Normalize,
// then one wire per net and one cell per cell. Wires and cells are
// sorted by IR name, parameters and attributes by identifier.
//
// Everything that a netlist has no place for goes into attributes whose
// names start with gohard. (docs/export.md lists them).
func FromDesign(d *rtl.Design, o Options) (*Netlist, error) {
	d, err := Normalize(d)
	if err != nil {
		return nil, err
	}
	l := lowerer{d: d, o: o, ids: moduleIDs(d), params: paramNames(d)}
	out := &Netlist{}
	for _, m := range d.Modules {
		n, err := l.module(m)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Name, err)
		}
		out.Modules = append(out.Modules, n)
	}
	slices.SortFunc(out.Modules, func(a, b *Module) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

type lowerer struct {
	d    *rtl.Design
	o    Options
	ids  map[string]string
	m    *rtl.Module
	wire []rtl.NetID // the wire of each net
	fsm  map[string]bool
	// params are the parameters each black box is given somewhere.
	params map[string][]string
}

// paramNames lists the parameters of every black box, sorted: hierarchy
// stops at an instance with one that its module does not declare.
func paramNames(d *rtl.Design) map[string][]string {
	out := map[string][]string{}
	add := func(of string, ps []rtl.Param) {
		for _, p := range ps {
			out[of] = append(out[of], `\`+escape(p.Name))
		}
	}
	for _, m := range d.Modules {
		if m.Kind != rtl.Logic {
			add(m.Name, m.Generics)
		}
		for i := range m.Cells {
			if x := m.Cells[i].Inst; x != nil {
				add(x.Of, x.Params)
			}
		}
	}
	for _, of := range slices.Sorted(maps.Keys(out)) {
		slices.Sort(out[of])
		out[of] = slices.Compact(out[of])
	}
	return out
}

func (l *lowerer) path(name string) string {
	if l.m.Name == l.d.Top {
		return l.o.path(name)
	}
	return name
}

func (l *lowerer) src(ps []Prop, id string, srcs []rtl.Span) []Prop {
	if l.o.Texts == nil {
		return ps
	}
	if s := l.d.Src(srcs, l.o.Texts); s != "" {
		return append(ps, Prop{id, text(s)})
	}
	return ps
}

// attrs returns the attributes of a Meta. A decimal number becomes one,
// so that keep=1 means to Yosys what it says; the few names that Yosys
// or this package gives a meaning of its own are moved out of the way.
func (l *lowerer) attrs(m *rtl.Meta) []Prop {
	var ps []Prop
	for _, a := range m.Attrs {
		id := `\` + escape(a.Key)
		v := text(a.Value)
		if reserved(a.Key) || !ascii(a.Value) {
			id = `\gohard.attr.` + escape(a.Key)
			v = text(safe(a.Value))
		}
		n, err := strconv.Atoi(a.Value)
		if err == nil && n >= 0 && n < 1<<31 && itoa(n) == a.Value {
			v = num(n)
		}
		ps = append(ps, Prop{id, v})
	}
	return l.src(ps, `\src`, m.Srcs)
}

func ascii(s string) bool {
	for i := range len(s) {
		if s[i] >= 0x7f {
			return false
		}
	}
	return true
}

func reserved(key string) bool {
	switch key {
	case "src", "init", "top", "blackbox", "fsm_encoding":
		return true
	}
	return strings.HasPrefix(key, "gohard.")
}

func (l *lowerer) module(m *rtl.Module) (*Module, error) {
	l.m = m
	out := &Module{ID: l.ids[m.Name], Wires: make([]Wire, 1)}
	out.Attrs = l.attrs(&m.Meta)
	put := func(id string, v Value) {
		out.Attrs = append(out.Attrs, Prop{`\` + id, v})
	}
	put("gohard.module", text(safe(m.Name)))
	put("gohard.unit", text(escape(m.Library)+" "+escape(m.Entity)+" "+
		escape(m.Arch)))
	if m.Name == l.d.Top {
		put("top", num(1))
	}
	if m.Kind != rtl.Logic {
		put("blackbox", num(1))
		put("gohard.kind", text(m.Kind.String()))
	}
	if len(m.Generics) > 0 {
		// The attributes are sorted, the generics have an order.
		var names []string
		for _, p := range m.Generics {
			names = append(names, escape(p.Name))
			v := param(p)
			if v.IsText {
				v.Text = safe(v.Text)
			}
			put("gohard.generic."+escape(p.Name), v)
		}
		put("gohard.generics", text(strings.Join(names, " ")))
	}
	sortProps(out.Attrs)
	out.Params = l.params[m.Name]
	l.fsm = map[string]bool{}
	for _, n := range m.Notes {
		if n.Kind == "fsm" {
			l.fsm[n.Subject] = true
		}
	}
	l.wires(m, out)
	order := make([]rtl.CellID, 0, len(m.Cells))
	for i := range m.Cells {
		if m.Cells[i].Name != "" {
			order = append(order, rtl.CellID(i))
		}
	}
	slices.SortFunc(order, func(a, b rtl.CellID) int {
		return strings.Compare(m.Cells[a].Name, m.Cells[b].Name)
	})
	for _, i := range order {
		c, err := l.cell(&m.Cells[i])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Cells[i].Name, err)
		}
		out.Cells = append(out.Cells, c)
	}
	return out, nil
}

func (l *lowerer) wires(m *rtl.Module, out *Module) {
	order := make([]rtl.NetID, 0, len(m.Nets))
	for i := range m.Nets {
		if m.Nets[i].Name != "" {
			order = append(order, rtl.NetID(i))
		}
	}
	slices.SortFunc(order, func(a, b rtl.NetID) int {
		return strings.Compare(m.Nets[a].Name, m.Nets[b].Name)
	})
	l.wire = make([]rtl.NetID, len(m.Nets))
	for _, i := range order {
		n := &m.Nets[i]
		l.wire[i] = rtl.NetID(len(out.Wires))
		w := Wire{ID: ID(n.Name), Width: n.Width, Attrs: l.attrs(&n.Meta)}
		if w.ID[0] == '\\' {
			w.Attrs = append(w.Attrs,
				Prop{`\gohard.path`, text(safe(l.path(n.Name)))})
		}
		if n.Type != "" {
			w.Attrs = append(w.Attrs, Prop{`\gohard.type`, text(safe(n.Type))})
		}
		if n.Tri {
			w.Attrs = append(w.Attrs, Prop{`\gohard.tri`, num(1)})
		}
		if l.fsm[n.Name] {
			// GoHard chose the codes; Yosys must not choose again.
			w.Attrs = append(w.Attrs, Prop{`\fsm_encoding`, text("user")})
		}
		out.Wires = append(out.Wires, w)
	}
	for i, p := range m.Ports {
		w := &out.Wires[l.wire[p.Net]]
		w.Port, w.Dir = i+1, p.Dir
	}
	for i := range m.Cells {
		if c := &m.Cells[i]; c.Reg != nil && c.Reg.InitFrom != 0 {
			w := &out.Wires[l.wire[c.Y]]
			w.Attrs = append(w.Attrs, Prop{`\init`, bits(c.Reg.Init)})
		}
	}
	for i := range out.Wires {
		sortProps(out.Wires[i].Attrs)
	}
	for _, i := range order {
		if a := m.Nets[i].Assign; len(a) > 0 {
			out.Conns = append(out.Conns,
				Connect{l.whole(i), l.sig(a)})
		}
	}
}

func (l *lowerer) whole(id rtl.NetID) rtl.Sig {
	return rtl.Sig{{Net: l.wire[id], Width: l.m.Nets[id].Width}}
}

func (l *lowerer) sig(s rtl.Sig) rtl.Sig {
	out := s.Norm()
	for i := range out {
		if out[i].Net != 0 {
			out[i].Net = l.wire[out[i].Net]
		}
	}
	return out
}

func param(p rtl.Param) Value {
	switch p.Kind {
	case rtl.ParamBits:
		return bits(p.Bits)
	case rtl.ParamText:
		return text(p.Text)
	}
	w := 32
	if p.Int != int64(int32(p.Int)) {
		w = 64
	}
	return Value{Bits: rtl.Int(w, p.Int), Signed: true}
}

// build collects the parameters and ports of one cell.
type build struct {
	l *lowerer
	c Cell
}

func (b *build) param(name string, v Value) {
	b.c.Params = append(b.c.Params, Prop{`\` + name, v})
}

// in connects an input; def is used if s is empty.
func (b *build) in(name string, s rtl.Sig, def rtl.Const) {
	x := b.l.sig(s)
	if len(s) == 0 {
		x = rtl.C(def)
	}
	b.c.Ports = append(b.c.Ports, PortConn{
		ID: `\` + name, Dir: rtl.In, HasDir: true, Sig: x,
	})
}

func (b *build) out(name string, s rtl.Sig) {
	b.c.Ports = append(b.c.Ports, PortConn{
		ID: `\` + name, Dir: rtl.Out, HasDir: true, Sig: s,
	})
}

// operand is an input with its width and signedness parameters.
func (b *build) operand(name string, s rtl.Sig, signed bool) {
	b.param(name+"_SIGNED", flag(signed))
	b.param(name+"_WIDTH", num(s.Width()))
	b.in(name, s, "")
}

func (l *lowerer) cell(c *rtl.Cell) (Cell, error) {
	b := build{l, Cell{ID: ID(c.Name), Type: c.Yosys()}}
	b.c.Attrs = l.attrs(&c.Meta)
	if p := l.path(c.Scope); p != "" {
		b.c.Attrs = append(b.c.Attrs, Prop{`\gohard.path`, text(safe(p))})
	}
	attr := func(id string, v Value) {
		b.c.Attrs = append(b.c.Attrs, Prop{`\` + id, v})
	}
	if l.o.Mapped && c.Inst == nil {
		return b.c, fmt.Errorf("%s is not a technology primitive", c.Kind)
	}
	w := 0
	if c.Y != 0 {
		w = l.m.Nets[c.Y].Width
	}
	switch k := c.Kind; {
	case c.Reg != nil:
		b.reg(c, w)
		if c.Reg.InitFrom != rtl.InitNone {
			attr("gohard.init_from", text(c.Reg.InitFrom.String()))
		}
	case c.Mem != nil:
		if err := b.memory(c); err != nil {
			return b.c, err
		}
		x := c.Mem
		for i := range x.Reads {
			b.c.Attrs = l.src(b.c.Attrs,
				`\gohard.read`+itoa(i), x.Reads[i].Srcs)
		}
		for i := range x.Writes {
			b.c.Attrs = l.src(b.c.Attrs,
				`\gohard.write`+itoa(i), x.Writes[i].Srcs)
		}
	case c.Inst != nil:
		if err := b.instance(c.Inst); err != nil {
			return b.c, err
		}
	case k == rtl.Tribuf:
		b.param("WIDTH", num(c.A.Width()))
		b.in("A", c.A, "")
		b.in("EN", c.S, "")
		b.out("Y", l.sig(c.Bus))
	case k.Property():
		b.in("A", c.A, "")
		b.in("EN", c.S, "")
	case k == rtl.Mux || k == rtl.Pmux:
		b.param("WIDTH", num(w))
		if k == rtl.Pmux {
			b.param("S_WIDTH", num(c.S.Width()))
		}
		b.in("A", c.A, "")
		b.in("B", c.B, "")
		b.in("S", c.S, "")
		b.out("Y", l.whole(c.Y))
	case k == rtl.Bmux || k == rtl.Demux:
		b.param("WIDTH", num(w))
		if k == rtl.Demux {
			b.param("WIDTH", num(c.A.Width()))
			b.c.Params = b.c.Params[1:]
		}
		b.param("S_WIDTH", num(c.S.Width()))
		b.in("A", c.A, "")
		b.in("S", c.S, "")
		b.out("Y", l.whole(c.Y))
	case k == rtl.Macc:
		if err := b.macc(c); err != nil {
			return b.c, err
		}
		b.param("Y_WIDTH", num(w))
		b.out("Y", l.whole(c.Y))
	default:
		b.operand("A", c.A, c.Signed || k == rtl.Sshr)
		if len(c.B) > 0 {
			b.operand("B", c.B, c.Signed)
		}
		b.param("Y_WIDTH", num(w))
		b.out("Y", l.whole(c.Y))
	}
	sortProps(b.c.Attrs)
	sortProps(b.c.Params)
	slices.SortFunc(b.c.Ports, func(x, y PortConn) int {
		return strings.Compare(x.ID, y.ID)
	})
	return b.c, nil
}

func (b *build) macc(c *rtl.Cell) error {
	width := func(name string, s rtl.Sig) error {
		if s.Width() >= 1<<16 {
			return fmt.Errorf("operand of %d bits; $macc_v2 takes 65535",
				s.Width())
		}
		b.param(name+"_WIDTHS", bits(rtl.Uint(16, uint64(s.Width()))))
		b.param(name+"_SIGNED", bits(bit(c.Signed)))
		b.in(name, s, "")
		return nil
	}
	b.param("NPRODUCTS", num(1))
	b.param("NADDENDS", num(1))
	b.param("PRODUCT_NEGATED", bits(bit(c.Sub)))
	b.param("ADDEND_NEGATED", bits("0"))
	for _, x := range []struct {
		name string
		s    rtl.Sig
	}{{"A", c.A}, {"B", c.B}, {"C", c.C}} {
		if err := width(x.name, x.s); err != nil {
			return err
		}
	}
	return nil
}

func bit(b bool) rtl.Const {
	if b {
		return "1"
	}
	return "0"
}

func (b *build) reg(c *rtl.Cell, w int) {
	r := c.Reg
	b.param("WIDTH", num(w))
	if c.Kind == rtl.Dff {
		b.param("CLK_POLARITY", bits(bit(!r.ClockNeg)))
		b.in("CLK", r.Clock, "")
	}
	if len(r.En) > 0 {
		b.param("EN_POLARITY", bits("1"))
		b.in("EN", r.En, "")
	}
	pol := bits(bit(!r.RstLow))
	switch r.Reset {
	case rtl.ResetAsync:
		b.param("ARST_POLARITY", pol)
		b.param("ARST_VALUE", bits(r.Value))
		b.in("ARST", r.Rst, "")
	case rtl.ResetSync:
		b.param("SRST_POLARITY", pol)
		b.param("SRST_VALUE", bits(r.Value))
		b.in("SRST", r.Rst, "")
	case rtl.ResetLoad:
		b.param("ALOAD_POLARITY", pol)
		b.in("ALOAD", r.Rst, "")
		b.in("AD", r.Load, "")
	}
	b.in("D", r.D, "")
	b.out("Q", b.l.whole(c.Y))
}

// vector joins one constant per port, port 0 in the low bits. Without
// ports it is one 0, as Yosys writes it.
func vector(n int, f func(i int) rtl.Const) Value {
	if n == 0 {
		return bits("0")
	}
	parts := make([]string, n)
	for i := range n {
		parts[n-1-i] = string(f(i))
	}
	return bits(rtl.Const(strings.Join(parts, "")))
}

func (b *build) memory(c *rtl.Cell) error {
	m := c.Mem
	nr, nw := len(m.Reads), len(m.Writes)
	abits := rtl.IntWidth(0, int64(m.Depth-1))
	if nr > 0 {
		abits = m.Reads[0].Addr.Width()
	} else if nw > 0 {
		abits = m.Writes[0].Addr.Width()
	}
	init := rtl.Const("x")
	if n := len(m.Init); n > 0 {
		last := m.Init[n-1].Addr
		if last >= maxInit/m.Width {
			return fmt.Errorf("the power-up value has more than %d bits",
				maxInit)
		}
		b := []byte(rtl.Fill((last+1)*m.Width, rtl.X))
		for _, w := range m.Init {
			copy(b[(last-w.Addr)*m.Width:], w.Data)
		}
		init = rtl.Const(b)
	}
	b.param("MEMID", text(b.c.ID))
	b.param("SIZE", num(m.Depth))
	b.param("OFFSET", num(0))
	b.param("ABITS", num(abits))
	b.param("WIDTH", num(m.Width))
	b.param("INIT", bits(init))
	b.param("RD_PORTS", num(nr))
	b.param("WR_PORTS", num(nw))
	unknown := rtl.Fill(m.Width, rtl.X)
	read := func(name string, f func(r *rtl.ReadPort) rtl.Const) {
		b.param("RD_"+name, vector(nr, func(i int) rtl.Const {
			return f(&m.Reads[i])
		}))
	}
	or := func(c, def rtl.Const) rtl.Const {
		if c == "" {
			return def
		}
		return c
	}
	read("CLK_ENABLE", func(r *rtl.ReadPort) rtl.Const {
		return bit(len(r.Clock) > 0)
	})
	read("CLK_POLARITY", func(r *rtl.ReadPort) rtl.Const {
		return bit(!r.ClockNeg)
	})
	read("CE_OVER_SRST", func(*rtl.ReadPort) rtl.Const { return "0" })
	read("WIDE_CONTINUATION", func(*rtl.ReadPort) rtl.Const {
		return "0"
	})
	read("ARST_VALUE", func(*rtl.ReadPort) rtl.Const { return unknown })
	read("SRST_VALUE", func(r *rtl.ReadPort) rtl.Const {
		return or(r.Value, unknown)
	})
	read("INIT_VALUE", func(r *rtl.ReadPort) rtl.Const {
		return or(r.Init, unknown)
	})
	collide := func(k rtl.Collision) func(i int) rtl.Const {
		return func(i int) rtl.Const {
			r := &m.Reads[i/nw]
			return bit(len(r.Collide) > 0 && r.Collide[i%nw] == k)
		}
	}
	b.param("RD_TRANSPARENCY_MASK", vector(nr*nw, collide(rtl.ReadNew)))
	b.param("RD_COLLISION_X_MASK", vector(nr*nw, collide(rtl.ReadX)))
	write := func(name string, n int, f func(i int) rtl.Const) {
		b.param("WR_"+name, vector(n, f))
	}
	write("CLK_ENABLE", nw, func(int) rtl.Const { return "1" })
	write("CLK_POLARITY", nw, func(i int) rtl.Const {
		return bit(!m.Writes[i].ClockNeg)
	})
	write("WIDE_CONTINUATION", nw, func(int) rtl.Const { return "0" })
	write("PRIORITY_MASK", nw*nw, func(n int) rtl.Const {
		w, v := &m.Writes[n/nw], &m.Writes[n%nw]
		return bit(n%nw < n/nw && w.ClockNeg == v.ClockNeg &&
			w.Clock.Same(v.Clock))
	})
	ports := func(name string, n int, f func(i int) rtl.Sig) {
		var s []rtl.Sig
		for i := n - 1; i >= 0; i-- {
			s = append(s, f(i))
		}
		b.in(name, rtl.Cat(s...), "")
	}
	def := func(s rtl.Sig, c rtl.Const) rtl.Sig {
		if len(s) == 0 {
			return rtl.C(c)
		}
		return s
	}
	ports("RD_CLK", nr, func(i int) rtl.Sig {
		return def(m.Reads[i].Clock, "x")
	})
	ports("RD_EN", nr, func(i int) rtl.Sig {
		return def(m.Reads[i].En, "1")
	})
	ports("RD_ARST", nr, func(int) rtl.Sig { return rtl.C("0") })
	ports("RD_SRST", nr, func(i int) rtl.Sig {
		return def(m.Reads[i].Rst, "0")
	})
	ports("RD_ADDR", nr, func(i int) rtl.Sig { return m.Reads[i].Addr })
	ports("WR_CLK", nw, func(i int) rtl.Sig { return m.Writes[i].Clock })
	ports("WR_EN", nw, func(i int) rtl.Sig { return m.Writes[i].En })
	ports("WR_ADDR", nw, func(i int) rtl.Sig { return m.Writes[i].Addr })
	ports("WR_DATA", nw, func(i int) rtl.Sig { return m.Writes[i].Data })
	var data rtl.Sig
	for i := range m.Reads {
		data = rtl.Cat(b.l.whole(m.Reads[i].Data), data)
	}
	b.out("RD_DATA", data)
	return nil
}

func (b *build) instance(n *rtl.Instance) error {
	b.c.Type = b.l.ids[n.Of]
	of := b.l.d.Module(n.Of)
	if b.l.o.Mapped && of.Kind == rtl.Logic {
		return fmt.Errorf("%s is not a technology primitive", n.Of)
	}
	for _, p := range n.Params {
		b.param(escape(p.Name), param(p))
	}
	for _, c := range n.Conns {
		b.c.Ports = append(b.c.Ports, PortConn{
			ID: ID(c.Port), Dir: c.Dir, HasDir: true, Sig: b.l.sig(c.Sig),
		})
	}
	return nil
}
