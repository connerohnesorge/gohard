package export

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/gates"
)

// Limits of a BLIF export: the format has no words and no memories, so
// a large design is better handed over as RTLIL.
const (
	blifGates  = 1 << 22
	blifMemory = 1 << 16
)

// BLIF returns d as BLIF, for ABC, Yosys read_blif and small dumps. d
// must be valid. It holds what is left after gates.Memories and
// gates.Split:
//
//   - a gate is a .names with at most three inputs, and an x or z
//     becomes 0;
//   - a register or latch without an asynchronous reset is a .latch;
//     its enable and synchronous reset are logic in front of it. One
//     with an asynchronous reset or load is a .subckt of Yosys's gate,
//     such as $_DFF_PN0_; ABC does not know those, and BLIF cannot say
//     their power-up value, which a comment gives;
//   - a tribuf is a .subckt $_TBUF_, an inout port is in .inputs and
//     .outputs;
//   - the parameters of a black box are .param lines, as Yosys writes
//     and reads them;
//   - a property becomes a comment.
//
// Bit i of a net wider than one bit is called name[i] (BitName).
func BLIF(d *rtl.Design, o Options) ([]byte, error) {
	d, err := Normalize(d)
	if err != nil {
		return nil, err
	}
	if d, err = gates.Memories(d, blifMemory); err != nil {
		return nil, err
	}
	d = plainRegs(d)
	if d, err = gates.Split(d, blifGates); err != nil {
		return nil, err
	}
	w := blifWriter{d: d, o: o, ids: moduleIDs(d)}
	mods := slices.Clone(d.Modules)
	slices.SortFunc(mods, func(a, b *rtl.Module) int {
		// The first model of a file is the main one.
		if (a.Name == d.Top) != (b.Name == d.Top) {
			if a.Name == d.Top {
				return -1
			}
			return 1
		}
		return strings.Compare(w.ids[a.Name], w.ids[b.Name])
	})
	for _, m := range mods {
		if err := w.module(m); err != nil {
			return nil, fmt.Errorf("%s: %w", m.Name, err)
		}
	}
	return w.b.Bytes(), nil
}

// plainRegs moves the enable and the synchronous reset of registers
// into logic, unless they have an asynchronous reset too.
func plainRegs(d *rtl.Design) *rtl.Design {
	out := *d
	out.Modules = make([]*rtl.Module, len(d.Modules))
	for i, m := range d.Modules {
		n := *m
		n.Nets, n.Cells = slices.Clone(m.Nets), slices.Clone(m.Cells)
		out.Modules[i] = &n
		b := rtl.NewBuilder(&out, &n)
		for _, k := range gates.ByName(m) {
			c := &m.Cells[k]
			if c.Kind != rtl.Dff || c.Reg.Reset == rtl.ResetAsync ||
				c.Reg.Reset == rtl.ResetLoad {
				continue
			}
			b.Srcs, b.Scope, b.Hint = c.Srcs, c.Scope, c.Name
			r := *c.Reg
			reset := func() {
				if r.Reset == rtl.ResetSync {
					x, y := rtl.C(r.Value), r.D
					if r.RstLow {
						x, y = y, x
					}
					r.D = b.Mux(r.Rst, x, y)
				}
			}
			if r.EnGatesReset {
				reset()
			}
			if len(r.En) > 0 {
				r.D = b.Mux(r.En, r.D, n.Sig(c.Y))
			}
			if !r.EnGatesReset {
				reset()
			}
			r.En, r.Rst, r.Value = nil, nil, ""
			r.Reset, r.RstLow, r.EnGatesReset = rtl.ResetNone, false, false
			if r.InitFrom != rtl.InitNone {
				r.InitFrom = rtl.InitDecl
			}
			n.Cells[k].Reg = &r
		}
	}
	return &out
}

type blifWriter struct {
	b   bytes.Buffer
	d   *rtl.Design
	o   Options
	ids map[string]string
	m   *rtl.Module
	// used says which of the constant nets 0 and 1 are needed, and
	// konst is what they are called.
	used  [2]bool
	konst [2]string
}

func (w *blifWriter) line(f ...string) {
	for i, s := range f {
		if i > 0 {
			w.b.WriteByte(' ')
		}
		w.b.WriteString(s)
	}
	w.b.WriteByte('\n')
}

func (w *blifWriter) bit(b rtl.SigBit) string {
	if b.Net == 0 {
		k := 0
		if b.Const == rtl.One {
			k = 1
		}
		w.used[k] = true
		return w.konst[k]
	}
	n := &w.m.Nets[b.Net]
	return BitName(n.Name, n.Width, b.Bit)
}

// names returns the names of the bits of s, least significant first.
func (w *blifWriter) names(s rtl.Sig) []string {
	bits := s.Bits()
	out := make([]string, len(bits))
	for i, b := range bits {
		out[i] = w.bit(b)
	}
	return out
}

func (w *blifWriter) src(srcs []rtl.Span) {
	if w.o.Texts == nil {
		return
	}
	if s := w.d.Src(srcs, w.o.Texts); s != "" {
		w.line("#", s)
	}
}

func (w *blifWriter) module(m *rtl.Module) error {
	w.m, w.used = m, [2]bool{}
	// A netlist that was BLIF before has nets of these names.
	w.konst = [2]string{"$false", "$true"}
	for k := range w.konst {
		for m.FindNet(w.konst[k]) != 0 {
			w.konst[k] += "_"
		}
	}
	w.src(m.Srcs)
	w.line(".model", plain(w.ids[m.Name]))
	for _, p := range m.Ports {
		names := strings.Join(w.names(m.Sig(p.Net)), " ")
		if p.Dir != rtl.Out {
			w.line(".inputs", names)
		}
		if p.Dir != rtl.In {
			w.line(".outputs", names)
		}
	}
	if m.Kind != rtl.Logic {
		w.line(".blackbox")
		w.line(".end")
		return nil
	}
	byName := func(n int, name func(i int) string) []int {
		var out []int
		for i := 1; i < n; i++ {
			if name(i) != "" {
				out = append(out, i)
			}
		}
		slices.SortFunc(out, func(a, b int) int {
			return strings.Compare(name(a), name(b))
		})
		return out
	}
	for _, i := range byName(len(m.Cells), func(i int) string {
		return m.Cells[i].Name
	}) {
		c := &m.Cells[i]
		if !c.Kind.Comb() {
			w.line("#", plain(ID(c.Name)))
			w.src(c.Srcs)
		}
		if err := w.cell(c); err != nil {
			return fmt.Errorf("%s: %w", c.Name, err)
		}
	}
	for _, i := range byName(len(m.Nets), func(i int) string {
		return m.Nets[i].Name
	}) {
		from := w.names(m.Nets[i].Assign)
		to := w.names(m.Sig(rtl.NetID(i)))
		for k := range from {
			w.line(".names", from[k], to[k])
			w.line("1 1")
		}
	}
	// Yosys drives these names itself in what it writes, and so do we.
	if w.used[0] {
		w.line(".names", w.konst[0])
	}
	if w.used[1] {
		w.line(".names", w.konst[1])
		w.line("1")
	}
	w.line(".end")
	return nil
}

var covers = map[rtl.Kind]string{
	rtl.Not: "0 1\n", rtl.And: "11 1\n", rtl.Or: "1- 1\n-1 1\n",
	rtl.Xor: "10 1\n01 1\n", rtl.Mux: "1-0 1\n-11 1\n",
}

func pol(neg bool) string {
	if neg {
		return "N"
	}
	return "P"
}

func (w *blifWriter) cell(c *rtl.Cell) error {
	switch {
	case w.o.Mapped && c.Inst == nil:
		return fmt.Errorf("%s is not a technology primitive", c.Kind)
	case c.Kind.Comb():
		f := []string{".names"}
		for _, s := range []rtl.Sig{c.A, c.B, c.S} {
			f = append(f, w.names(s)...)
		}
		w.line(append(f, w.names(w.m.Sig(c.Y))...)...)
		w.b.WriteString(covers[c.Kind])
	case c.Reg != nil:
		w.reg(c)
	case c.Kind == rtl.Tribuf:
		a, y, en := w.names(c.A), w.names(c.Bus), w.names(c.S)[0]
		for i := range a {
			w.line(".subckt $_TBUF_", "A="+a[i], "E="+en, "Y="+y[i])
		}
	case c.Inst != nil:
		f := []string{".subckt", plain(w.ids[c.Inst.Of])}
		of := w.d.Module(c.Inst.Of)
		for _, x := range c.Inst.Conns {
			p, _ := of.Port(x.Port)
			formal := of.Net(p.Net)
			for i, s := range w.names(x.Sig) {
				f = append(f, BitName(formal.Name, formal.Width, i)+"="+s)
			}
		}
		w.line(f...)
		for _, p := range c.Inst.Params {
			v := param(p)
			s := string(v.Bits)
			if v.IsText {
				// Yosys takes the text as it is, without escapes.
				if strings.ContainsFunc(v.Text, func(c rune) bool {
					return c < ' ' || c > '~' || c == '"' || c == '\\'
				}) {
					return fmt.Errorf("BLIF cannot say the parameter "+
						"%s = %q", p.Name, v.Text)
				}
				s = `"` + v.Text + `"`
			}
			w.line(".param", escape(p.Name), s)
		}
	}
	return nil
}

func (w *blifWriter) reg(c *rtl.Cell) {
	r := c.Reg
	d, q := w.names(r.D), w.names(w.m.Sig(c.Y))
	init := func(i int) string {
		if b := r.Init.Bit(i); r.InitFrom != 0 && b.Defined() {
			return b.String()
		}
		return "2"
	}
	latch := c.Kind == rtl.Latch
	en := ""
	if len(r.En) > 0 {
		en = w.names(r.En)[0]
	}
	if r.Reset == rtl.ResetNone {
		kind, clk := "ah", en
		if !latch {
			kind, clk = "re", w.names(r.Clock)[0]
			if r.ClockNeg {
				kind = "fe"
			}
		}
		for i := range q {
			w.line(".latch", d[i], q[i], kind, clk, init(i))
		}
		return
	}
	rst := w.names(r.Rst)[0]
	var load []string
	if r.Reset == rtl.ResetLoad {
		load = w.names(r.Load)
	}
	for i := range q {
		var typ string
		ports := []string{"D=" + d[i]}
		value := "0"
		if r.Value.Bit(i) == rtl.One {
			value = "1"
		}
		switch {
		case latch:
			typ = "DLATCH_P" + pol(r.RstLow) + value
			ports = append(ports, "E="+en, "R="+rst)
		case load != nil:
			typ = "ALDFF"
			ports = append(ports, "L="+rst, "AD="+load[i])
			value = ""
		default:
			typ = "DFF"
			ports = append(ports, "R="+rst)
		}
		if !latch {
			ports = append(ports, "C="+w.names(r.Clock)[0])
			e := ""
			if en != "" {
				typ, e = typ+"E", "P"
				ports = append(ports, "E="+en)
			}
			typ += "_" + pol(r.ClockNeg) + pol(r.RstLow) + value + e
		}
		ports = append(ports, "Q="+q[i])
		slices.Sort(ports)
		w.line(append([]string{".subckt", "$_" + typ + "_"}, ports...)...)
		if x := init(i); x != "2" {
			w.line("# init", q[i], x)
		}
	}
}
