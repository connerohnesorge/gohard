package impl

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
)

// GoHard is the front end of GoHard's own synthesis (#75) and iCE40
// mapping (#99): no program runs before nextpnr. JSON is the mapped
// netlist (MappedJSON) and Files the VHDL below the top.
type GoHard struct {
	JSON     []byte
	Files    []File
	Generics []string
}

// Name implements Frontend.
func (GoHard) Name() string { return "gohard" }

// Plan implements Frontend.
func (g GoHard) Plan(string) (Plan, error) {
	return Plan{Inputs: g.Files, Generics: g.Generics, Mapped: g.JSON},
		nil
}

// NativeDevice is the device GoHard maps for when it builds for p; ok
// is false for a part it has no mapping for.
func NativeDevice(p parts.Part) (d techmap.Device, ok bool) {
	if p.Family == parts.ICE40 {
		switch p.Device {
		case "up5k":
			return techmap.UP5K, true
		case "hx1k":
			return techmap.HX1K, true
		case "hx8k":
			return techmap.HX8K, true
		}
	}
	return 0, false
}

// MappedJSON is the netlist nextpnr reads of a design of techmap.Map.
// The IR has the VHDL's names in lower case and a record in one net;
// constraint files name the ports as GHDL and Yosys do, so the ports
// take the names of ports, those of the top in target.Ports, and a
// record becomes one port for each element.
func MappedJSON(d *rtl.Design, ports []constraint.Port,
	texts rtl.Texts,
) ([]byte, error) {
	top := d.Module(d.Top)
	if top == nil {
		return nil, fmt.Errorf("the netlist has no module %s", d.Top)
	}
	n, err := export.FromDesign(d, export.Options{Mapped: true,
		Texts: texts})
	if err != nil {
		return nil, err
	}
	id := export.TopID(d)
	m := n.Module(`\` + id)
	if m == nil {
		return nil, fmt.Errorf("the netlist has no module %s", id)
	}
	byDecl := make([][]constraint.Port, len(top.Ports))
	for _, p := range ports {
		if p.Decl < 0 || p.Decl >= len(byDecl) {
			return nil, fmt.Errorf("the port %s is not in the netlist",
				p.Ident)
		}
		byDecl[p.Decl] = append(byDecl[p.Decl], p)
	}
	order := 0
	for i, p := range top.Ports {
		name := export.ID(top.Net(p.Net).Name)
		at := 0
		for k := range m.Wires {
			if m.Wires[k].ID == name && m.Wires[k].Port > 0 {
				at = k
			}
		}
		if at == 0 || len(byDecl[i]) == 0 {
			return nil, fmt.Errorf("no net for the port %s", name[1:])
		}
		if order, err = namePort(m, rtl.NetID(at), d, top.Net(p.Net).Type,
			byDecl[i], order); err != nil {
			return nil, err
		}
	}
	vendorNames(n, m.ID)
	return n.JSON(), nil
}

// vendorNames gives the primitives of the iCE40 that the VHDL has as
// components (SB_PLL40_CORE, SB_HFOSC) the names nextpnr knows: all of
// them are upper case, and the IR has VHDL names in lower case. Their
// parameters are strings and bits, not VHDL text with quotes. The module
// top is the design itself, whatever its name.
func vendorNames(n *export.Netlist, top string) {
	const prefix = `\sb_`
	have := map[string]bool{}
	for _, m := range n.Modules {
		have[m.ID] = true
		for i := range m.Cells {
			c := &m.Cells[i]
			if !strings.HasPrefix(c.Type, prefix) {
				continue
			}
			c.Type = strings.ToUpper(c.Type)
			for k := range c.Ports {
				c.Ports[k].ID = strings.ToUpper(c.Ports[k].ID)
			}
			for k := range c.Params {
				p := &c.Params[k]
				p.ID = strings.ToUpper(p.ID)
				p.Value = vendorValue(p.Value)
			}
		}
	}
	n.Modules = slices.DeleteFunc(n.Modules, func(m *export.Module) bool {
		if m.ID == top || !strings.HasPrefix(m.ID, prefix) {
			return false
		}
		m.ID = strings.ToUpper(m.ID)
		for i := range m.Wires {
			m.Wires[i].ID = strings.ToUpper(m.Wires[i].ID)
		}
		again := have[m.ID]
		have[m.ID] = true
		return again
	})
}

// vendorValue turns the image of a VHDL string, bit or bit_vector into
// what it says.
func vendorValue(v export.Value) export.Value {
	s := v.Text
	if !v.IsText || len(s) < 2 || s[0] != s[len(s)-1] ||
		s[0] != '"' && s[0] != '\'' {
		return v
	}
	s = strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
	if s != "" && strings.Trim(s, "01") == "" {
		return export.Value{Bits: rtl.Const(s)}
	}
	return export.Value{Text: s, IsText: true}
}

// namePort gives the port wire at, of the type t, the names of its
// elements as, and numbers them from order+1.
func namePort(m *export.Module, at rtl.NetID, d *rtl.Design, t string,
	as []constraint.Port, order int,
) (int, error) {
	for _, p := range as {
		if p.Shape == constraint.Unknown {
			return 0, fmt.Errorf("the bits of the port %s are not known",
				p.Ident)
		}
		if strings.HasPrefix(p.Name(), `\`) {
			return 0, fmt.Errorf("the port name %s cannot be in a "+
				"netlist", p.Ident)
		}
	}
	whole := m.Wires[at]
	bits := portBits(d, t, whole.Width)
	if len(as) == 1 && as[0].Field == "" {
		if whole.Width != max(as[0].Width, 1) {
			return 0, fmt.Errorf("the port %s has %d bits, not %d",
				as[0].Ident, whole.Width, as[0].Width)
		}
		if slices.IsSortedFunc(bits, func(a, b int) int {
			return b - a
		}) {
			order++
			m.Wires[at].ID, m.Wires[at].Port = `\`+as[0].Name(), order
			return order, nil
		}
	}
	m.Wires[at].Port = 0
	for _, p := range as { // the first element has the highest bits
		w := max(p.Width, 1)
		if w > len(bits) {
			bits = nil
			break
		}
		order++
		e := whole
		e.ID, e.Width, e.Port = `\`+p.Name(), w, order
		m.Wires = append(m.Wires, e)
		low := make([]rtl.SigBit, w) // from the lowest
		for i, b := range bits[:w] {
			low[w-1-i] = rtl.SigBit{Net: at, Bit: b}
		}
		inner := rtl.FromBits(low)
		bits = bits[w:]
		outer := rtl.Sig{{Net: rtl.NetID(len(m.Wires) - 1), Width: w}}
		if whole.Dir == rtl.Out {
			inner, outer = outer, inner
		}
		m.Conns = append(m.Conns, export.Connect{L: inner, R: outer})
	}
	if bits == nil || len(bits) > 0 {
		return 0, fmt.Errorf("the elements of the port %s have not "+
			"%d bits", as[0].Ident, whole.Width)
	}
	return order, nil
}

// portBits lists the bits of a port of the type t in the order in which
// the netlist of GHDL has them, from the highest. The IR puts the first
// element of a record in the highest bits. GHDL does too for a record
// port, whose elements become ports of their own; but in an array of
// records it puts it in the lowest ones.
func portBits(d *rtl.Design, t string, width int) []int {
	var out []int
	var walk func(t string, hi, width int, array bool)
	walk = func(name string, hi, width int, array bool) {
		t := d.Type(name)
		if t == nil || t.Width != width || width == 0 ||
			t.Kind != rtl.ArrayType && t.Kind != rtl.RecordType {
			for i := range width {
				out = append(out, hi-1-i)
			}
			return
		}
		if t.Kind == rtl.ArrayType {
			n := int(t.Elems())
			for i := range n {
				walk(t.Elem, hi-i*(width/n), width/n, true)
			}
			return
		}
		type part struct{ hi, width int }
		parts := make([]part, len(t.Fields))
		for i, f := range t.Fields {
			w := 0
			if e := d.Type(f.Type); e != nil {
				w = e.Width
			}
			parts[i] = part{hi, w}
			hi -= w
		}
		for i := range parts {
			if array {
				i = len(parts) - 1 - i
			}
			walk(t.Fields[i].Type, parts[i].hi, parts[i].width, array)
		}
	}
	walk(t, width, width, false)
	return out
}
