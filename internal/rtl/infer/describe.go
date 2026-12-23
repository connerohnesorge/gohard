package infer

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// A Describer says what the objects of one module became in hardware.
// It only reads the module.
type Describer struct {
	// Text returns the source text of an origin, to name logic that has
	// no name of its own; nil or "" if it is not at hand.
	Text func(rtl.Span) string

	d *rtl.Design
	x *index
	t types
}

// NewDescriber returns a describer of m.
func NewDescriber(d *rtl.Design, m *rtl.Module) *Describer {
	return &Describer{d: d, x: newIndex(m), t: typesOf(d)}
}

// maxText is the longest source text that names logic.
const maxText = 48

// Bit names a bit for a reader: the VHDL object, or the text of the
// expression that computes it.
func (z *Describer) Bit(b rtl.SigBit) string {
	if b.Net == 0 {
		return "'" + b.Const.String() + "'"
	}
	if !generated(z.x.m.Net(b.Net).Name) {
		return z.t.bitName(z.x.m, b)
	}
	b = z.x.r.Bit(b)
	if b.Net == 0 {
		return "'" + b.Const.String() + "'"
	}
	if !generated(z.x.m.Net(b.Net).Name) {
		return z.t.bitName(z.x.m, b)
	}
	id := z.x.driver[b.Net]
	if id == 0 {
		return "logic"
	}
	c := z.x.m.Cell(id)
	if c.Kind == rtl.Not && len(c.A.Bits()) == 1 {
		if s := z.Bit(c.A.Bits()[0]); !strings.Contains(s, " ") {
			return "not " + s
		}
	}
	switch c.Kind {
	case rtl.And, rtl.Or, rtl.Xor, rtl.Not, rtl.Mux, rtl.Pmux,
		rtl.ReduceAnd, rtl.ReduceOr, rtl.ReduceXor:
		// Folded from several conditions: its origin is one of them.
		return "logic"
	}
	return z.logic(c.Srcs)
}

func (z *Describer) logic(srcs []rtl.Span) string {
	if z.Text == nil || len(srcs) == 0 {
		return "logic"
	}
	s := strings.Join(strings.Fields(z.Text(srcs[0])), " ")
	if s == "" || len(s) > maxText {
		return "logic"
	}
	return s
}

// Cond words a condition of an edge of a state machine.
func (z *Describer) Cond(c Cond) string {
	s := z.Bit(c.Bit)
	named := BitName(z.d, z.x.m, z.x.r.Bit(c.Bit)) != ""
	level := "0"
	if c.Value {
		level = "1"
	}
	switch {
	case named:
		return s + " = '" + level + "'"
	case c.Value:
		return s
	case strings.HasPrefix(s, "not "):
		return strings.TrimPrefix(s, "not ")
	}
	return "not (" + s + ")"
}

// enum reports whether b is one bit of a code.
func (z *Describer) enum(b rtl.SigBit) bool {
	for _, f := range z.t.fields(z.x.m, b.Net) {
		if b.Bit >= f.lo && b.Bit < f.lo+f.w {
			return f.typ != nil && f.typ.Kind == rtl.EnumType
		}
	}
	return false
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// literal writes a constant as VHDL.
func literal(c rtl.Const) string {
	if len(c) == 1 {
		return "'" + string(c) + "'"
	}
	if len(c)%4 == 0 && c.Defined() && len(c) <= 128 {
		var b strings.Builder
		for i := 0; i < len(c); i += 4 {
			v, _ := c[i : i+4].Uint64()
			fmt.Fprintf(&b, "%X", v)
		}
		return `x"` + b.String() + `"`
	}
	if len(c) > 64 {
		return "a constant"
	}
	return `"` + string(c) + `"`
}

// of writes the constant c of the state s, as its literal if it is an
// enumeration.
func of(s field, c rtl.Const) string {
	if s.typ != nil && s.typ.Kind == rtl.EnumType {
		if i := codeIndex(s.typ, c); i >= 0 {
			return s.typ.Literals[i].Name
		}
	}
	if s.typ != nil && s.typ.Kind == rtl.IntType && s.typ.Low >= 0 {
		if v, ok := c.Uint64(); ok {
			return strconv.FormatUint(v, 10)
		}
	}
	return literal(c)
}

func (z *Describer) clock(s rtl.Sig, neg bool) string {
	name := z.Bit(s.Bits()[0])
	if neg {
		return "falling_edge(" + name + ")"
	}
	return "rising_edge(" + name + ")"
}

// control describes the reset and the enable of the bits at to at+f.w-1
// of a register.
func (z *Describer) control(id rtl.CellID, f field, at int) []string {
	var out []string
	r := z.x.m.Cell(id).Reg
	level := func(s rtl.Sig, low bool) string {
		n := z.Bit(s.Bits()[0])
		if low {
			return n + " (active low)"
		}
		return n
	}
	switch r.Reset {
	case rtl.ResetAsync:
		out = append(out, "asynchronous reset "+level(r.Rst, r.RstLow)+
			" to "+of(f, r.Value.Slice(at, f.w)))
	case rtl.ResetSync:
		if z.x.ownReset(id) {
			break // a transition of the register
		}
		out = append(out, "synchronous reset "+level(r.Rst, r.RstLow)+
			" to "+of(f, r.Value.Slice(at, f.w)))
	case rtl.ResetLoad:
		out = append(out, "asynchronous load "+level(r.Rst, r.RstLow))
	}
	if len(r.En) > 0 {
		b := z.x.r.Bit(r.En.Bits()[0])
		switch n := z.Bit(b); {
		case b.Net == 0 && b.Const != rtl.One:
			out = append(out, "never loaded")
		case n == "logic", b.Net != 0 && z.enum(b):
			out = append(out, "enable")
		default:
			out = append(out, "enable "+n)
		}
	}
	if r.InitFrom == rtl.InitDecl {
		if v := r.Init.Slice(at, f.w); !unknown(v) {
			out = append(out, "starts at "+of(f, v))
		}
	}
	return out
}

// Object describes the VHDL object called name, a path relative to the
// module such as "gen(3).q" or "ctrl.state": one line per part that is
// hardware of its own kind. It is empty if the module has no such
// object.
func (z *Describer) Object(name string) []string {
	for i := 1; i < len(z.x.m.Cells); i++ {
		if c := z.x.m.Cell(rtl.CellID(i)); c.Kind == rtl.Mem &&
			strings.EqualFold(c.Name, name) {
			return []string{memoryText(c.Mem)}
		}
	}
	// The net itself, or a field of a record.
	var fs []field
	for i := 1; i < len(z.x.m.Nets); i++ {
		n := z.x.m.Nets[i].Name
		if n == "" || len(n) > len(name) ||
			!strings.EqualFold(n, name[:len(n)]) {
			continue
		}
		all := z.t.fields(z.x.m, rtl.NetID(i))
		if len(n) == len(name) {
			fs = all
			break
		}
		if rest := name[len(n):]; rest[0] != '.' && rest[0] != '(' {
			continue
		}
		for _, f := range all {
			p := f.path
			if len(p) >= len(name) && strings.EqualFold(p[:len(name)],
				name) && (len(p) == len(name) || p[len(name)] == '.' ||
				p[len(name)] == '(') {
				fs = append(fs, f)
			}
		}
	}
	if len(fs) == 1 {
		return z.field(fs[0])
	}
	return z.summary(fs)
}

// summary counts the bits of a composite object by kind.
func (z *Describer) summary(fs []field) []string {
	bits := map[string]int{}
	var kinds []string
	total := 0
	for _, f := range fs {
		for _, b := range f.sig().Bits() {
			k := z.kind(z.x.r.Bit(b))
			if bits[k] == 0 {
				kinds = append(kinds, k)
			}
			bits[k]++
			total++
		}
	}
	switch {
	case total == 0:
		return nil
	case len(kinds) == 1:
		return []string{kinds[0] + ", " + plural(total, "bit")}
	}
	var parts []string
	for _, k := range kinds {
		parts = append(parts, strconv.Itoa(bits[k])+" "+k)
	}
	return []string{plural(total, "bit") + ": " +
		strings.Join(parts, ", ")}
}

func (z *Describer) kind(b rtl.SigBit) string {
	if b.Net == 0 {
		return "constant"
	}
	n := z.x.m.Net(b.Net)
	id := z.x.driver[b.Net]
	switch {
	case n.Tri:
		return "three-state bus"
	case id == 0 && slices.Contains(z.x.m.Ports,
		rtl.Port{Net: b.Net, Dir: rtl.In}):
		return "input"
	case id == 0:
		return "undriven"
	}
	switch z.x.m.Cell(id).Kind {
	case rtl.Dff:
		return "register"
	case rtl.Latch:
		return "latch"
	case rtl.Mem:
		return "memory output"
	case rtl.Inst:
		return "instance output"
	}
	return "combinational"
}

func (z *Describer) field(f field) []string {
	s := z.x.r.Sig(f.sig())
	bits := plural(f.w, "bit")
	if c, ok := s.Const(); ok {
		if unknown(c) {
			return []string{"undriven, " + bits}
		}
		return []string{"constant " + of(f, c)}
	}
	// The parts with one driver each.
	type part struct {
		id     rtl.CellID
		net    rtl.NetID
		at, lo int
		w      int
	}
	var ps []part
	at := 0
	for _, c := range s {
		p := part{z.x.driver[c.Net], c.Net, at, c.Lo, c.Width}
		if n := len(ps); c.Net != 0 && (n == 0 ||
			ps[n-1].net != p.net) {
			ps = append(ps, p)
		}
		at += c.Width
	}
	if len(ps) != 1 {
		return z.summary([]field{f})
	}
	p := ps[0]
	if p.id == 0 {
		return []string{z.kind(rtl.SigBit{Net: p.net}) + ", " + bits}
	}
	c := z.x.m.Cell(p.id)
	if p.w != f.w && (c.Kind == rtl.Dff || c.Kind == rtl.Latch) {
		return z.summary([]field{f})
	}
	switch c.Kind {
	case rtl.Dff:
		head := []string{"register", bits,
			z.clock(c.Reg.Clock, c.Reg.ClockNeg)}
		return append([]string{strings.Join(append(head,
			z.control(p.id, f, p.lo)...), ", ")}, z.notes(f)...)
	case rtl.Latch:
		return []string{strings.Join(append([]string{"latch", bits},
			z.control(p.id, f, p.lo)...), ", ")}
	case rtl.Mem:
		for i := range c.Mem.Reads {
			r := &c.Mem.Reads[i]
			if r.Data != p.net {
				continue
			}
			if len(r.Clock) > 0 {
				return []string{"output of memory " + c.Name + ", " + bits +
					", " + z.clock(r.Clock, r.ClockNeg)}
			}
		}
		return []string{"output of memory " + c.Name + ", " + bits}
	case rtl.Inst:
		for _, k := range c.Inst.Conns {
			if k.Dir == rtl.Out && len(k.Sig) > 0 &&
				k.Sig[0].Net == p.net {
				return []string{"output " + k.Port + " of instance " +
					c.Name + ", " + bits}
			}
		}
	}
	if z.x.m.Net(p.net).Tri {
		return []string{"three-state bus, " + bits}
	}
	return []string{"combinational, " + bits + ", " + z.operator(c)}
}

// operator names the last cell of a piece of logic.
func (z *Describer) operator(c *rtl.Cell) string {
	switch c.Kind {
	case rtl.Mux, rtl.Pmux:
		n := z.x.arms(rtl.Sig{{Net: c.Y, Width: z.x.m.Net(c.Y).Width}},
			maxArms)
		return strconv.Itoa(len(n)) + "-input multiplexer"
	case rtl.Bmux:
		return strconv.Itoa(1<<c.S.Width()) + "-input multiplexer"
	case rtl.Add:
		return "adder"
	case rtl.Sub, rtl.Neg:
		return "subtractor"
	case rtl.Mul:
		return fmt.Sprintf("multiplier %dx%d", c.A.Width(), c.B.Width())
	case rtl.Macc:
		return fmt.Sprintf("multiply-accumulate %dx%d", c.A.Width(),
			c.B.Width())
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		return "divider"
	case rtl.Shl, rtl.Shr, rtl.Sshr, rtl.Shiftx:
		return "shifter"
	case rtl.Eq, rtl.Ne, rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge:
		return "comparator"
	case rtl.Demux:
		return "decoder"
	}
	return "gates"
}

// notes says what the passes found out about the register of a field.
func (z *Describer) notes(f field) []string {
	var out []string
	for i := range z.x.m.Notes {
		n := &z.x.m.Notes[i]
		if n.Subject == f.path {
			if s := noteText(n); s != "" {
				out = append(out, s)
			}
		}
	}
	slices.Sort(out)
	return out
}

func noteText(n *rtl.Note) string {
	at := func(k string) string {
		v, _ := n.Attr(k)
		return v
	}
	var s string
	switch n.Kind {
	case NoteFSM:
		s = "state machine, " + at("states") + " states, " +
			at("encoding")
		if v := at("reset"); v != "" {
			s += ", starts in " + v
		}
		if v := at("unreachable"); v != "" {
			s += ", unreachable: " + strings.ReplaceAll(v, " ", ", ")
		}
		if v := at("dead_ends"); v != "" {
			s += ", never left: " + strings.ReplaceAll(v, " ", ", ")
		}
		return s
	case NoteCounter:
		s = "counter, " + at("width") + " bits, steps " +
			strings.ReplaceAll(at("step"), " ", ", ")
	case NoteShift:
		s = "shift register, " + at("stages") + " stages of " +
			at("width") + " bits"
		if at("width") == "1" {
			s = strings.TrimSuffix(s, "s")
		}
		if v := at("direction"); v != "" {
			s += ", " + v
		}
		if v := at("first"); v != "" {
			s += ", from " + v
		}
	case NoteMacc:
		s = "multiply-accumulate " + at("size") + ", " + at("format") +
			", " + at("form")
		if at("form") == "a*b" {
			s = "multiplier " + at("size") + ", " + at("format")
		}
		if at("accumulates") != "" {
			s += ", accumulates"
		}
		var regs []string
		for _, k := range []string{"reg_a", "reg_b", "reg_p"} {
			if at(k) != "" {
				regs = append(regs, strings.TrimPrefix(k, "reg_"))
			}
		}
		if len(regs) > 0 {
			s += ", registers at " + strings.Join(regs, ", ")
		}
		return s
	}
	if at("loads") != "" {
		s += ", loadable"
	}
	return s
}

// memoryText describes a memory: "RAM 256x32, 1 write, 1 read at the
// clock (old word)".
func memoryText(m *rtl.Memory) string {
	kind := "RAM"
	if len(m.Writes) == 0 {
		kind = "ROM"
	}
	s := fmt.Sprintf("%s %dx%d", kind, m.Depth, m.Width)
	if n := len(m.Writes); n > 0 {
		s += ", " + plural(n, "write port")
	}
	comb, old, fresh, other := 0, 0, 0, 0
	for i := range m.Reads {
		r := &m.Reads[i]
		switch {
		case len(r.Clock) == 0:
			comb++
		case len(r.Collide) == 0:
			other++
		case !slices.ContainsFunc(r.Collide,
			func(c rtl.Collision) bool { return c != rtl.ReadOld }):
			old++
		case !slices.ContainsFunc(r.Collide,
			func(c rtl.Collision) bool { return c != rtl.ReadNew }):
			fresh++
		default:
			other++
		}
	}
	for _, x := range []struct {
		n    int
		what string
	}{{old, " read-first"}, {fresh, " write-first"}, {other, " clocked"},
		{comb, " combinational"}} {
		if x.n > 0 {
			s += ", " + plural(x.n, "read port") + x.what
		}
	}
	if m.InitFrom != rtl.InitNone {
		s += ", with contents"
	}
	return s
}
