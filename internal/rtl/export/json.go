package export

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// JSON returns d as a Yosys JSON netlist (yosys -p 'help write_json'):
// for read_json, and with Options.Mapped for nextpnr. d must be valid.
func JSON(d *rtl.Design, o Options) ([]byte, error) {
	n, err := FromDesign(d, o)
	if err != nil {
		return nil, err
	}
	for _, m := range n.Modules {
		for i := range m.Cells {
			for _, p := range m.Cells[i].Params {
				if p.Value.IsText && !ascii(p.Value.Text) {
					// \u00e9 is one byte to Yosys and two to nextpnr.
					return nil, fmt.Errorf("%s: %s: JSON cannot say the "+
						"parameter %s = %q", m.ID, m.Cells[i].ID, p.ID,
						p.Value.Text)
				}
			}
		}
	}
	return n.JSON(), nil
}

// JSON returns the JSON netlist of n. Every bit that a port or a cell
// drives has one number, counted from 2 per module: first the ports in
// their order, then the cells, then what is left. A wire that is only
// another name shares the number.
func (n *Netlist) JSON() []byte {
	w := jsonWriter{}
	w.b.WriteString("{\n  \"creator\": \"gohard\",\n  \"modules\": {")
	for i, m := range n.Modules {
		w.sep(i)
		w.module(m)
	}
	w.b.WriteString("\n  }\n}\n")
	return w.b.Bytes()
}

type jsonWriter struct {
	b    bytes.Buffer
	next int
	num  map[rtl.SigBit]int
	by   map[rtl.SigBit]rtl.SigBit // what drives each connected bit
}

func (w *jsonWriter) sep(i int) {
	if i > 0 {
		w.b.WriteByte(',')
	}
	w.b.WriteByte('\n')
}

func (w *jsonWriter) put(s ...string) {
	for _, x := range s {
		w.b.WriteString(x)
	}
}

func (w *jsonWriter) open(in, key string) {
	w.put(in, jsonText(key), ": {")
}

func (w *jsonWriter) module(m *Module) {
	w.next, w.num = 2, map[rtl.SigBit]int{}
	w.by = map[rtl.SigBit]rtl.SigBit{}
	for _, c := range m.Conns {
		l, r := c.L.Bits(), c.R.Bits()
		for i := range l {
			w.by[l[i]] = r[i]
		}
	}
	const in = "      "
	w.open("    ", plain(m.ID))
	w.put("\n", in)
	w.props("attributes", in, m.Attrs)
	w.put(",\n")
	w.open(in, "ports")
	n := 0
	for _, i := range portOrder(m) {
		x := &m.Wires[i]
		w.sep(n)
		n++
		w.open(in+"  ", plain(x.ID))
		w.put("\n", in, "    \"direction\": ", jsonText(dirNames[x.Dir]),
			",\n", in, "    \"bits\": ")
		w.bits(whole(m, i))
		w.put("\n", in, "  }")
	}
	w.put("\n", in, "},\n")
	w.open(in, "cells")
	for i := range m.Cells {
		w.sep(i)
		w.cell(&m.Cells[i])
	}
	w.put("\n", in, "},\n")
	w.open(in, "netnames")
	for i := 1; i < len(m.Wires); i++ {
		x := &m.Wires[i]
		w.sep(i - 1)
		w.open(in+"  ", plain(x.ID))
		w.put("\n", in, "    \"hide_name\": ", hide(x.ID), ",\n", in,
			"    \"bits\": ")
		w.bits(whole(m, rtl.NetID(i)))
		w.put(",\n", in, "    ")
		w.props("attributes", in+"    ", x.Attrs)
		w.put("\n", in, "  }")
	}
	w.put("\n", in, "}\n    }")
}

func whole(m *Module, i rtl.NetID) rtl.Sig {
	return rtl.Sig{{Net: i, Width: m.Wires[i].Width}}
}

// portOrder returns the port wires in the order of their numbers.
func portOrder(m *Module) []rtl.NetID {
	var out []rtl.NetID
	for i := range m.Wires {
		if m.Wires[i].Port > 0 {
			out = append(out, rtl.NetID(i))
		}
	}
	slices.SortStableFunc(out, func(a, b rtl.NetID) int {
		return m.Wires[a].Port - m.Wires[b].Port
	})
	return out
}

func hide(id string) string {
	if id[0] == '$' {
		return "1"
	}
	return "0"
}

func (w *jsonWriter) cell(c *Cell) {
	const in = "          "
	w.open("        ", plain(c.ID))
	w.put("\n", in, "\"hide_name\": ", hide(c.ID), ",\n", in,
		"\"type\": ", jsonText(plain(c.Type)), ",\n", in)
	w.props("parameters", in, c.Params)
	w.put(",\n", in)
	w.props("attributes", in, c.Attrs)
	w.put(",\n")
	dirs := true
	for _, p := range c.Ports {
		dirs = dirs && p.HasDir
	}
	if dirs {
		w.open(in, "port_directions")
		for i, p := range c.Ports {
			w.sep(i)
			w.put(in, "  ", jsonText(plain(p.ID)), ": ",
				jsonText(dirNames[p.Dir]))
		}
		w.put("\n", in, "},\n")
	}
	w.open(in, "connections")
	for i, p := range c.Ports {
		w.sep(i)
		w.put(in, "  ", jsonText(plain(p.ID)), ": ")
		w.bits(p.Sig)
	}
	w.put("\n", in, "}\n        }")
}

func (w *jsonWriter) props(name, in string, ps []Prop) {
	w.put(jsonText(name), ": {")
	for i, p := range ps {
		w.sep(i)
		w.put(in, "  ", jsonText(plain(p.ID)), ": ",
			jsonText(p.Value.json()))
	}
	w.put("\n", in, "}")
}

// json returns the value as write_json prints it: constants as digits,
// strings with one more blank if they would read as a constant. A
// don't care becomes x: read_json takes a - for a string.
func (v Value) json() string {
	if !v.IsText {
		return strings.ReplaceAll(string(v.Bits), "-", "x")
	}
	if strings.Trim(strings.TrimLeft(v.Text, "01xz"), " ") == "" {
		return v.Text + " "
	}
	return v.Text
}

func (w *jsonWriter) bits(s rtl.Sig) {
	w.b.WriteString("[")
	for i, b := range s.Bits() {
		if i > 0 {
			w.b.WriteByte(',')
		}
		w.b.WriteByte(' ')
		b = w.driver(b)
		if b.Net == 0 {
			c := b.Const
			if c == rtl.Dash {
				c = rtl.X
			}
			w.put(`"`, c.String(), `"`)
			continue
		}
		n, ok := w.num[b]
		if !ok {
			n = w.next
			w.num[b] = n
			w.next++
		}
		w.put(itoa(n))
	}
	w.b.WriteString(" ]")
}

// driver follows the connections to what drives b, and shortens them so
// that a long chain is walked only once.
func (w *jsonWriter) driver(b rtl.SigBit) rtl.SigBit {
	end := b
	for n := 0; end.Net != 0; n++ {
		d, ok := w.by[end]
		if !ok {
			break
		}
		if end = d; n > len(w.by) { // they go round in a circle
			end = rtl.SigBit{Const: rtl.X}
		}
	}
	for b != end {
		next, ok := w.by[b]
		if !ok {
			break
		}
		w.by[b] = end
		b = next
	}
	return end
}

// jsonText quotes a string in ASCII.
func jsonText(s string) string {
	const hex = "0123456789abcdef"
	b := []byte{'"'}
	for _, c := range s {
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', byte(c))
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\t':
			b = append(b, '\\', 't')
		case c >= 1<<16:
			b = append(b, string(c)...)
		case c < ' ' || c >= 0x7f:
			b = append(b, '\\', 'u', hex[c>>12&15], hex[c>>8&15],
				hex[c>>4&15], hex[c&15])
		default:
			b = append(b, byte(c))
		}
	}
	return string(append(b, '"'))
}
