package rtl

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// A Problem is one broken rule of the IR.
type Problem struct {
	Module string // "" for the design
	Object string // the net, cell or type
	Msg    string
}

func (p Problem) String() string {
	s := p.Msg
	if p.Object != "" {
		s = p.Object + ": " + s
	}
	if p.Module != "" {
		s = p.Module + ": " + s
	}
	return s
}

// ValidationErrors is the error Validate returns.
type ValidationErrors []Problem

func (p ValidationErrors) Error() string {
	s := make([]string, 0, len(p))
	for i, x := range p {
		if i == 20 {
			s = append(s, fmt.Sprintf("and %d more", len(p)-i))
			break
		}
		s = append(s, x.String())
	}
	return "invalid RTL: " + strings.Join(s, "\n")
}

// Validate checks every rule of docs/rtl-ir.md except the absence of
// combinational loops, which are legal IR (see Loops). It returns nil
// or ValidationErrors in a deterministic order, and never panics.
func Validate(d *Design) error {
	v := validator{d: d, types: map[string]*Type{}, mods: map[string]*Module{}}
	v.design()
	if v.ports() {
		for _, m := range d.Modules {
			v.module(m)
		}
	}
	if len(v.out) == 0 {
		v.recursion()
	}
	if len(v.out) == 0 {
		return nil
	}
	return v.out
}

type validator struct {
	d     *Design
	m     *Module
	types map[string]*Type
	mods  map[string]*Module
	out   ValidationErrors
}

func (v *validator) badf(obj, format string, args ...any) {
	p := Problem{Object: obj, Msg: fmt.Sprintf(format, args...)}
	if v.m != nil {
		p.Module = v.m.Name
	}
	v.out = append(v.out, p)
}

func goodName(s string) bool {
	if s == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

func (v *validator) meta(obj string, m *Meta) {
	v.spans(obj, m.Srcs)
	for i, a := range m.Attrs {
		if !goodName(a.Key) {
			v.badf(obj, "bad attribute name %q", a.Key)
		}
		if i > 0 && m.Attrs[i-1].Key >= a.Key {
			v.badf(obj, "attributes not sorted at %q", a.Key)
		}
	}
}

func (v *validator) spans(obj string, srcs []Span) {
	for _, s := range srcs {
		if s.File < 1 || int(s.File) > len(v.d.Files) || s.Start < 0 ||
			s.End < s.Start {
			v.badf(obj, "bad origin %v", s)
		}
	}
}

func (v *validator) design() {
	d := v.d
	files := map[string]bool{}
	for _, f := range d.Files {
		if !goodName(f.Path) || files[f.Path] {
			v.badf(f.Path, "empty, bad or duplicate file path")
		}
		files[f.Path] = true
	}
	for i := range d.Types {
		t := &d.Types[i]
		if !goodName(t.Name) || v.types[t.Name] != nil {
			v.badf(t.Name, "empty, bad or duplicate type name")
			continue
		}
		v.types[t.Name] = t
	}
	for i := range d.Types {
		v.typ(&d.Types[i])
	}
	for _, m := range d.Modules {
		if !goodName(m.Name) || v.mods[m.Name] != nil {
			v.badf(m.Name, "empty, bad or duplicate module name")
			continue
		}
		v.mods[m.Name] = m
	}
	if m := v.mods[d.Top]; m == nil {
		v.badf(d.Top, "no such top module")
	} else if m.Kind != Logic {
		v.badf(d.Top, "the top module has no body")
	}
}

// ports checks that every port has a net, which looking a port up by
// name relies on.
func (v *validator) ports() bool {
	n := len(v.out)
	for _, m := range v.d.Modules {
		for _, p := range m.Ports {
			if p.Net < 1 || int(p.Net) >= len(m.Nets) {
				v.badf(m.Name, "port of net %d, which does not exist",
					p.Net)
			}
		}
	}
	return len(v.out) == n
}

func (v *validator) typ(t *Type) {
	if t.Width < 1 || t.Width > MaxWidth {
		v.badf(t.Name, "bad width %d", t.Width)
		return
	}
	// An element is strictly narrower or equal; a cycle is caught by
	// requiring the referenced type to be declared with a width that
	// adds up, and equal widths by depth.
	elem := func(name string) int {
		e := v.types[name]
		if e == nil {
			v.badf(t.Name, "no type %q", name)
			return 0
		}
		return e.Width
	}
	want := t.Width
	switch t.Kind {
	case LogicType, BitType:
		want = 1
	case EnumType:
		seen := map[Const]bool{}
		names := map[string]bool{}
		for _, l := range t.Literals {
			if l.Code.Width() != t.Width || !l.Code.Defined() ||
				seen[l.Code] {
				v.badf(t.Name, "bad or duplicate code of %s", l.Name)
			}
			if !goodName(l.Name) || names[l.Name] {
				v.badf(t.Name, "bad or duplicate literal %q", l.Name)
			}
			seen[l.Code], names[l.Name] = true, true
		}
		if len(t.Literals) == 0 {
			v.badf(t.Name, "no literals")
		}
	case IntType:
		if t.Low > t.High {
			v.badf(t.Name, "empty range")
			return
		}
		want = IntWidth(t.Low, t.High)
	case ArrayType:
		n, w := t.Elems(), elem(t.Elem)
		if n < 1 || n > MaxWidth {
			v.badf(t.Name, "bad range")
			return
		}
		want = int(min(n*int64(w), MaxWidth+1))
	case RecordType:
		want = 0
		names := map[string]bool{}
		for _, f := range t.Fields {
			if !goodName(f.Name) || names[f.Name] {
				v.badf(t.Name, "bad or duplicate field %q", f.Name)
			}
			names[f.Name] = true
			want += elem(f.Type)
		}
	default:
		v.badf(t.Name, "bad kind")
	}
	if want != t.Width {
		v.badf(t.Name, "width is %d, want %d", t.Width, want)
	}
	if v.typeCycle(t) {
		v.badf(t.Name, "contains itself")
	}
}

// typeCycle follows single-element types, the only way widths that add
// up can still be cyclic.
func (v *validator) typeCycle(t *Type) bool {
	at := t
	for range len(v.d.Types) + 1 {
		next := ""
		switch {
		case at.Kind == ArrayType && at.Elems() == 1:
			next = at.Elem
		case at.Kind == RecordType && len(at.Fields) == 1:
			next = at.Fields[0].Type
		}
		if at = v.types[next]; at == nil {
			return false
		}
	}
	return true
}

// sig checks the chunks of s and reports whether they are in range. A
// width of -1 accepts any, but not none.
func (v *validator) sig(obj, port string, s Sig, width int) bool {
	w := 0
	for _, c := range s {
		switch {
		case c.Net == 0:
			if c.Width != len(c.Const) || c.Width < 1 || !c.Const.Valid() {
				v.badf(obj, "%s: bad constant", port)
				return false
			}
		case c.Net < 0 || int(c.Net) >= len(v.m.Nets) ||
			v.m.Nets[c.Net].Name == "":
			v.badf(obj, "%s: no net %d", port, c.Net)
			return false
		case c.Const != "" || c.Width < 1 || c.Lo < 0 ||
			c.Lo > v.m.Nets[c.Net].Width-c.Width:
			v.badf(obj, "%s: bad slice of %s", port, v.m.Nets[c.Net].Name)
			return false
		}
		w += c.Width
	}
	if w == 0 && width != 0 {
		v.badf(obj, "%s: not connected", port)
		return false
	}
	if width >= 0 && w != width {
		v.badf(obj, "%s: width is %d, want %d", port, w, width)
		return false
	}
	return true
}

// tri checks that s is made of tri nets only.
func (v *validator) tri(obj, port string, s Sig, width int) {
	if !v.sig(obj, port, s, width) {
		return
	}
	for _, c := range s {
		if c.Net == 0 || !v.m.Nets[c.Net].Tri {
			v.badf(obj, "%s: not a slice of a tri net", port)
			return
		}
	}
}

func (v *validator) module(m *Module) {
	v.m = m
	defer func() { v.m = nil }()
	v.meta("", &m.Meta)
	v.params("", m.Generics, false)
	if len(m.Nets) == 0 || len(m.Cells) == 0 ||
		m.Nets[0].Name != "" || m.Cells[0].Name != "" {
		v.badf("", "nets and cells must start with an unused entry")
		return
	}
	names := map[string]bool{}
	name := func(what, s string) {
		if !goodName(s) || names[s] {
			v.badf(s, "bad or duplicate %s name", what)
		}
		names[s] = true
	}
	drivers := make([]int, len(m.Nets))
	for i := 1; i < len(m.Nets); i++ {
		n := &m.Nets[i]
		if n.Name == "" {
			continue
		}
		name("net", n.Name)
		v.net(n)
		if len(n.Assign) > 0 {
			drivers[i]++
		}
	}
	ports := map[NetID]bool{}
	for _, p := range m.Ports {
		if p.Net < 1 || int(p.Net) >= len(m.Nets) || ports[p.Net] ||
			m.Nets[p.Net].Name == "" {
			v.badf("", "bad or duplicate port of net %d", p.Net)
			continue
		}
		ports[p.Net] = true
		n := &m.Nets[p.Net]
		if p.Dir > InOut || (p.Dir == InOut) != n.Tri {
			v.badf(n.Name, "an inout port, and no other, is a tri net")
		}
		if p.Dir == In {
			drivers[p.Net]++
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Name == "" && c.Kind == NoKind {
			continue
		}
		name("cell", c.Name)
		v.meta(c.Name, &c.Meta)
		v.cell(c)
		c.Outputs(func(_ string, id NetID) {
			if id > 0 && int(id) < len(m.Nets) {
				drivers[id]++
			}
		})
	}
	if m.Kind != Logic {
		for i := 1; i < len(m.Nets); i++ {
			if m.Nets[i].Name != "" && !ports[NetID(i)] ||
				len(m.Nets[i].Assign) > 0 {
				v.badf("", "a %s has ports only", m.Kind)
				break
			}
		}
		if len(m.Cells) > 1 {
			v.badf("", "a %s has no cells", m.Kind)
		}
	} else {
		for i := 1; i < len(m.Nets); i++ {
			n := &m.Nets[i]
			switch {
			case n.Name == "":
			case n.Tri && drivers[i] > 0:
				v.badf(n.Name, "a tri net has a driver that is no tribuf")
			case !n.Tri && drivers[i] != 1:
				v.badf(n.Name, "%d drivers, want 1", drivers[i])
			}
		}
	}
	for i := range m.Aliases {
		a := &m.Aliases[i]
		v.meta(a.Path, &a.Meta)
		v.typed(a.Path, a.Type, a.Sig.Width())
		v.sig(a.Path, "alias", a.Sig, -1)
		if !goodName(a.Path) {
			v.badf(a.Path, "bad alias path")
		}
	}
	for i := range m.Notes {
		n := &m.Notes[i]
		v.meta(n.Subject, &n.Meta)
		if !goodName(n.Kind) || !goodName(n.Subject) {
			v.badf(n.Subject, "bad note")
		}
	}
}

func (v *validator) typed(obj, typ string, width int) {
	if typ == "" {
		return
	}
	if t := v.types[typ]; t == nil {
		v.badf(obj, "no type %q", typ)
	} else if t.Width != width {
		v.badf(obj, "width is %d, but %s has %d", width, typ, t.Width)
	}
}

func (v *validator) net(n *Net) {
	v.meta(n.Name, &n.Meta)
	if n.Width < 1 || n.Width > MaxWidth {
		v.badf(n.Name, "bad width %d", n.Width)
	}
	v.typed(n.Name, n.Type, n.Width)
	if len(n.Assign) > 0 {
		v.sig(n.Name, "assign", n.Assign, n.Width)
	}
}

func (v *validator) params(obj string, ps []Param, sorted bool) {
	for i, p := range ps {
		if !goodName(p.Name) ||
			sorted && i > 0 && ps[i-1].Name >= p.Name {
			v.badf(obj, "bad, unsorted or duplicate parameter %q", p.Name)
		}
		if p.Kind > ParamText ||
			p.Kind == ParamBits && (p.Bits == "" || !p.Bits.Valid()) {
			v.badf(obj, "bad value of parameter %q", p.Name)
		}
		x := Param{Name: p.Name, Kind: p.Kind}
		switch p.Kind {
		case ParamInt:
			x.Int = p.Int
		case ParamBits:
			x.Bits = p.Bits
		case ParamText:
			x.Text = p.Text
		}
		if x != p {
			v.badf(obj, "parameter %q has two values", p.Name)
		}
	}
}

// out checks an output net and returns its width, or -1.
func (v *validator) output(obj string, id NetID) int {
	if id < 1 || int(id) >= len(v.m.Nets) || v.m.Nets[id].Name == "" {
		v.badf(obj, "no output net")
		return -1
	}
	return v.m.Nets[id].Width
}

func (v *validator) cell(c *Cell) {
	if c.Kind == NoKind || c.Kind >= kindEnd {
		v.badf(c.Name, "bad kind")
		return
	}
	if c.Scope != "" && !goodName(c.Scope) {
		v.badf(c.Name, "bad scope")
	}
	if c.Signed && !c.Kind.TakesSigned() {
		v.badf(c.Name, "%s takes no sign", c.Kind)
	}
	if c.Sub && c.Kind != Macc {
		v.badf(c.Name, "sub on %s", c.Kind)
	}
	isReg := c.Kind == Dff || c.Kind == Latch
	if (c.Reg != nil) != isReg || (c.Mem != nil) != (c.Kind == Mem) ||
		(c.Inst != nil) != (c.Kind == Inst) {
		v.badf(c.Name, "wrong operand block for %s", c.Kind)
		return
	}
	if (len(c.Bus) > 0) != (c.Kind == Tribuf) {
		v.badf(c.Name, "bus of %s", c.Kind)
	}
	w := 0
	if c.Kind.Comb() || isReg {
		if w = v.output(c.Name, c.Y); w < 0 {
			return
		}
	} else if c.Y != 0 {
		v.badf(c.Name, "%s has no output y", c.Kind)
	}
	switch {
	case isReg:
		v.operands(c, 0, 0, 0, 0)
		v.reg(c, w)
	case c.Kind == Mem:
		v.operands(c, 0, 0, 0, 0)
		v.memory(c)
	case c.Kind == Inst:
		v.operands(c, 0, 0, 0, 0)
		v.instance(c)
	case c.Kind == Tribuf:
		v.operands(c, c.Bus.Width(), 0, 0, 1)
		v.tri(c.Name, "bus", c.Bus, -1)
	case c.Kind.Property():
		v.operands(c, 1, 0, 0, 1)
	default:
		v.comb(c, w)
	}
}

// operands checks A, B, C and S against widths; -1 is any width but 0,
// and 0 not connected.
func (v *validator) operands(c *Cell, a, b, cc, s int) {
	v.sig(c.Name, "a", c.A, a)
	v.sig(c.Name, "b", c.B, b)
	v.sig(c.Name, "c", c.C, cc)
	v.sig(c.Name, "s", c.S, s)
}

func (v *validator) comb(c *Cell, w int) {
	one := func() {
		if w != 1 {
			v.badf(c.Name, "y: width is %d, want 1", w)
		}
	}
	switch c.Kind {
	case Not, Neg:
		v.operands(c, w, 0, 0, 0)
	case ReduceAnd, ReduceOr, ReduceXor:
		one()
		v.operands(c, -1, 0, 0, 0)
	case And, Or, Xor, Xnor, Add, Sub, Div, Mod, ModFloor:
		v.operands(c, w, w, 0, 0)
	case Mul, Shiftx:
		v.operands(c, -1, -1, 0, 0)
	case Macc:
		v.operands(c, -1, -1, -1, 0)
	case Shl, Shr, Sshr:
		v.operands(c, w, -1, 0, 0)
	case Eq, Ne, Lt, Le, Gt, Ge:
		one()
		v.operands(c, -1, c.A.Width(), 0, 0)
	case Mux:
		v.operands(c, w, w, 0, 1)
	case Pmux:
		if v.sig(c.Name, "s", c.S, -1) {
			v.operands(c, w, w*c.S.Width(), 0, c.S.Width())
		}
	case Bmux:
		if n := c.S.Width(); n < 1 || n > 20 || w<<n > MaxWidth<<1 {
			v.badf(c.Name, "s: bad width %d", n)
		} else {
			v.operands(c, w<<n, 0, 0, n)
		}
	case Demux:
		if n := c.S.Width(); n < 1 || n > 20 || w>>n<<n != w {
			v.badf(c.Name, "s: bad width %d", n)
		} else {
			v.operands(c, w>>n, 0, 0, n)
		}
	}
}

func (v *validator) reg(c *Cell, w int) {
	r, n := c.Reg, c.Name
	v.sig(n, "d", r.D, w)
	if c.Kind == Dff {
		v.sig(n, "clk", r.Clock, 1)
		if len(r.En) > 0 {
			v.sig(n, "en", r.En, 1)
		}
	} else {
		v.sig(n, "en", r.En, 1)
		if len(r.Clock) > 0 || r.ClockNeg {
			v.badf(n, "a latch has no clock")
		}
		if r.Reset != ResetNone && r.Reset != ResetAsync {
			v.badf(n, "a latch has only an asynchronous reset")
		}
	}
	value, load := 0, 0
	switch r.Reset {
	case ResetNone:
	case ResetAsync, ResetSync:
		value = w
	case ResetLoad:
		load = w
	default:
		v.badf(n, "bad reset kind")
		return
	}
	if r.Reset == ResetNone {
		if len(r.Rst) > 0 || r.RstLow {
			v.badf(n, "reset signal without a reset kind")
		}
	} else {
		v.sig(n, "rst", r.Rst, 1)
	}
	v.sig(n, "load", r.Load, load)
	v.konst(n, "value", r.Value, value)
	if r.EnGatesReset && (r.Reset != ResetSync || len(r.En) == 0) {
		v.badf(n, "gated needs a synchronous reset and an enable")
	}
	v.init(n, "init", r.Init, r.InitFrom, w)
	// FreeInit trusts this origin, so it must be true. An asynchronous
	// load gives a signal, which cannot be checked.
	if r.InitFrom == InitReset && r.Reset != ResetLoad &&
		(r.Reset == ResetNone || r.Init != r.Value) {
		v.badf(n, "init is from the reset, which does not give it")
	}
}

func (v *validator) konst(obj, port string, c Const, w int) {
	if c.Width() != w || !c.Valid() {
		v.badf(obj, "%s: want a constant of %d bits", port, w)
	}
}

func (v *validator) init(obj, port string, c Const, from InitFrom, w int) {
	if from == InitNone {
		w = 0
	}
	if from > InitReset {
		v.badf(obj, "bad origin of %s", port)
	}
	v.konst(obj, port, c, w)
}

func (v *validator) memory(c *Cell) {
	m, n := c.Mem, c.Name
	if m.Depth < 1 || m.Width < 1 || m.Width > MaxWidth ||
		m.Depth > MaxMemBits/m.Width {
		v.badf(n, "bad size %d x %d", m.Depth, m.Width)
		return
	}
	for i := range m.Reads {
		r, p := &m.Reads[i], "read "+itoa(i)
		v.spans(n, r.Srcs)
		v.sig(n, p+" addr", r.Addr, -1)
		if w := v.output(n, r.Data); w >= 0 && w != m.Width {
			v.badf(n, "%s data: width is %d, want %d", p, w, m.Width)
		}
		if len(r.Clock) == 0 {
			if r.ClockNeg || len(r.En) > 0 || len(r.Rst) > 0 ||
				r.Value != "" || r.Init != "" || len(r.Collide) > 0 {
				v.badf(n, "%s: only an address without a clock", p)
			}
			continue
		}
		v.sig(n, p+" clk", r.Clock, 1)
		if len(r.En) > 0 {
			v.sig(n, p+" en", r.En, 1)
		}
		w := 0
		if len(r.Rst) > 0 {
			v.sig(n, p+" srst", r.Rst, 1)
			w = m.Width
		}
		v.konst(n, p+" value", r.Value, w)
		if r.Init != "" {
			v.konst(n, p+" init", r.Init, m.Width)
		}
		if len(r.Collide) != len(m.Writes) {
			v.badf(n, "%s: %d collision rules for %d write ports", p,
				len(r.Collide), len(m.Writes))
		}
		for _, x := range r.Collide {
			if x > ReadX {
				v.badf(n, "%s: bad collision rule", p)
			}
		}
	}
	for i := range m.Writes {
		w, p := &m.Writes[i], "write "+itoa(i)
		v.spans(n, w.Srcs)
		v.sig(n, p+" addr", w.Addr, -1)
		v.sig(n, p+" data", w.Data, m.Width)
		v.sig(n, p+" en", w.En, m.Width)
		v.sig(n, p+" clk", w.Clock, 1)
	}
	if (m.InitFrom == InitNone) != (len(m.Init) == 0) ||
		m.InitFrom > InitDecl {
		v.badf(n, "init words and their origin disagree")
	}
	for i, w := range m.Init {
		if w.Addr < 0 || w.Addr >= m.Depth ||
			i > 0 && m.Init[i-1].Addr >= w.Addr {
			v.badf(n, "bad or unsorted init address %d", w.Addr)
		}
		v.konst(n, "init word "+itoa(w.Addr), w.Data, m.Width)
	}
}

func (v *validator) instance(c *Cell) {
	n, obj := c.Inst, c.Name
	v.params(obj, n.Params, true)
	of := v.mods[n.Of]
	if of == nil {
		v.badf(obj, "no module %q", n.Of)
		return
	}
	if of.Kind == Logic && len(n.Params) > 0 {
		v.badf(obj, "parameters on a module with a body")
	}
	seen := map[string]bool{}
	for i, x := range n.Conns {
		if i > 0 && n.Conns[i-1].Port >= x.Port {
			v.badf(obj, "bad, unsorted or duplicate port %q", x.Port)
		}
		seen[x.Port] = true
		p, ok := of.Port(x.Port)
		if !ok || p.Dir != x.Dir {
			v.badf(obj, "%s has no %s port %q", n.Of, x.Dir, x.Port)
			continue
		}
		w := of.Nets[p.Net].Width
		if x.Dir == InOut {
			v.tri(obj, x.Port, x.Sig, w)
			continue
		}
		if !v.sig(obj, x.Port, x.Sig, w) || x.Dir == In {
			continue
		}
		if _, whole := v.m.Whole(x.Sig); !whole || len(x.Sig) != 1 {
			v.badf(obj, "%s: an output drives one whole net", x.Port)
		}
	}
	for _, p := range of.Ports {
		name := of.Nets[p.Net].Name
		if p.Dir == In && !seen[name] {
			v.badf(obj, "input %q is not connected", name)
		}
	}
}

// recursion reports instantiation cycles. It runs on otherwise valid
// designs only.
func (v *validator) recursion() {
	state := map[*Module]int{} // 1: on the path, 2: done
	var walk func(m *Module)
	walk = func(m *Module) {
		state[m] = 1
		for i := range m.Cells {
			n := m.Cells[i].Inst
			if n == nil {
				continue
			}
			switch of := v.mods[n.Of]; state[of] {
			case 0:
				walk(of)
			case 1:
				v.badf(m.Name, "instantiates itself through %q", n.Of)
			}
		}
		state[m] = 2
	}
	for _, m := range v.d.Modules {
		if state[m] == 0 {
			walk(m)
		}
	}
}
