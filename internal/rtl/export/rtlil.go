package export

import (
	"bytes"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// RTLIL returns d as Yosys RTLIL text, for read_rtlil. d must be valid.
func RTLIL(d *rtl.Design, o Options) ([]byte, error) {
	n, err := FromDesign(d, o)
	if err != nil {
		return nil, err
	}
	return n.RTLIL(), nil
}

// RTLIL returns the RTLIL text of n.
func (n *Netlist) RTLIL() []byte {
	w := rtlilWriter{}
	// Yosys numbers the names it invents from here on.
	w.line("autoidx 1")
	for _, m := range n.Modules {
		w.module(m)
	}
	return w.b.Bytes()
}

type rtlilWriter struct {
	b bytes.Buffer
	m *Module
}

func (w *rtlilWriter) line(f ...string) {
	for _, s := range f {
		w.b.WriteString(s)
	}
	w.b.WriteByte('\n')
}

func (w *rtlilWriter) attrs(in string, ps []Prop) {
	for _, p := range ps {
		w.line(in, "attribute ", p.ID, " ", p.Value.rtlil())
	}
}

func (w *rtlilWriter) module(m *Module) {
	w.m = m
	w.attrs("", m.Attrs)
	w.line("module ", m.ID)
	for _, p := range m.Params {
		w.line("  parameter ", p)
	}
	for i := range m.Wires {
		x := &m.Wires[i]
		if x.ID == "" {
			continue
		}
		w.attrs("  ", x.Attrs)
		f := []string{"  wire "}
		if x.Width != 1 {
			f = append(f, "width ", itoa(x.Width), " ")
		}
		if x.Offset != 0 {
			f = append(f, "offset ", itoa(x.Offset), " ")
		}
		if x.Upto {
			f = append(f, "upto ")
		}
		if x.Signed {
			f = append(f, "signed ")
		}
		if x.Port != 0 {
			f = append(f, dirNames[x.Dir], " ", itoa(x.Port), " ")
		}
		w.line(append(f, x.ID)...)
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		w.attrs("  ", c.Attrs)
		w.line("  cell ", c.Type, " ", c.ID)
		for _, p := range c.Params {
			s := "    parameter "
			if p.Value.Signed {
				s += "signed "
			}
			w.line(s, p.ID, " ", p.Value.rtlil())
		}
		for _, p := range c.Ports {
			w.line("    connect ", p.ID, " ", w.sig(p.Sig))
		}
		w.line("  end")
	}
	for _, c := range m.Conns {
		w.line("  connect ", w.sig(c.L), " ", w.sig(c.R))
	}
	w.line("end")
}

var dirNames = [...]string{"input", "output", "inout"}

func (w *rtlilWriter) sig(s rtl.Sig) string {
	chunk := func(c rtl.Chunk) string {
		if c.Net == 0 {
			return bits(c.Const).rtlil()
		}
		x := &w.m.Wires[c.Net]
		switch {
		case c.Lo == 0 && c.Width == x.Width:
			return x.ID
		case c.Width == 1:
			return x.ID + " [" + itoa(c.Lo) + "]"
		}
		return x.ID + " [" + itoa(c.Lo+c.Width-1) + ":" + itoa(c.Lo) + "]"
	}
	if len(s) == 1 {
		return chunk(s[0])
	}
	var b strings.Builder
	b.WriteString("{ ")
	//nolint:modernize // recorded proofs
	for i := len(s) - 1; i >= 0; i-- {
		b.WriteString(chunk(s[i]))
		b.WriteByte(' ')
	}
	b.WriteByte('}')
	return b.String()
}

func (v Value) rtlil() string {
	if v.IsText {
		return quote(v.Text)
	}
	n := len(v.Bits)
	if v.Signed {
		return itoa(n) + "'s" + string(v.Bits)
	}
	if n == 32 {
		if x, ok := v.Bits.Uint64(); ok && x < 1<<31 {
			return itoa(int(x))
		}
	}
	if n > 1 && strings.Count(string(v.Bits), "x") == n {
		return itoa(n) + "'x"
	}
	return itoa(n) + "'" + string(v.Bits)
}

// quote writes a string as RTLIL does.
func quote(s string) string {
	b := []byte{'"'}
	for i := range len(s) {
		switch c := s[i]; {
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\t':
			b = append(b, '\\', 't')
		case c < ' ' || c >= 0x7f:
			b = append(b, '\\', '0'+c>>6, '0'+c>>3&7, '0'+c&7)
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		default:
			b = append(b, c)
		}
	}
	return string(append(b, '"'))
}
