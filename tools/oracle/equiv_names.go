package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

// GHDL's netlist has the ports and signals of the VHDL, but lays
// composites out in another way: the first field of a record is in the
// lowest bits, where the IR has it in the highest, and in Verilog a port
// that is a record is one port per field. The functions here know both.

// ghdlBits returns the bits of an object of type t, whose lowest bit in
// the IR is lo, in the order of GHDL, lowest first.
func ghdlBits(d *rtl.Design, t *rtl.Type, lo, width int) []int {
	switch {
	case t == nil:
	case t.Kind == rtl.RecordType:
		var out []int
		hi := lo + width
		for _, f := range t.Fields {
			ft := d.Type(f.Type)
			hi -= ft.Width
			out = append(out, ghdlBits(d, ft, hi, ft.Width)...)
		}
		return out
	case t.Kind == rtl.ArrayType && d.Type(t.Elem).Width > 0:
		// The leftmost element is in the highest bits of both.
		var out []int
		el := d.Type(t.Elem)
		for i := 0; i < width; i += el.Width {
			out = append(out, ghdlBits(d, el, lo+i, el.Width)...)
		}
		return out
	}
	out := make([]int, width)
	for i := range out {
		out[i] = lo + i
	}
	return out
}

// bitsOf returns the bits of net id in the given order, lowest first.
func bitsOf(id rtl.NetID, bits []int) rtl.Sig {
	var s rtl.Sig
	for _, b := range bits {
		s = append(s, rtl.Chunk{Net: id, Lo: b, Width: 1})
	}
	return s.Norm()
}

// refTop is the module that gives GHDL's netlist the ports of the IR.
const refTop = "gohard_reference"

// refCell is GHDL's top in it: no name of a port.
const refCell = "gohard_ghdl"

// adapter returns the RTLIL module refTop around the module top of
// GHDL. split is how its Verilog has the ports.
func adapter(d *rtl.Design, top string, split bool) []byte {
	m := d.Module(d.Top)
	out := &export.Module{ID: `\` + refTop, Wires: make([]export.Wire, 1)}
	u := export.Cell{ID: `\` + refCell, Type: `\` + top}
	for i, p := range m.Ports {
		n := m.Net(p.Net)
		out.Wires = append(out.Wires, export.Wire{ID: export.ID(n.Name),
			Width: n.Width, Port: i + 1, Dir: p.Dir})
		id := rtl.NetID(len(out.Wires) - 1)
		conn := func(name string, bits []int) {
			u.Ports = append(u.Ports, export.PortConn{ID: `\` + name,
				Dir: p.Dir, HasDir: true, Sig: bitsOf(id, bits)})
		}
		t := d.Type(n.Type)
		if !split {
			conn(n.Name, ghdlBits(d, t, 0, n.Width))
			continue
		}
		leaves(d, t, n.Name, 0, n.Width, func(name string, t *rtl.Type,
			lo, w int,
		) {
			conn(name, ghdlBits(d, t, lo, w))
		})
	}
	out.Cells = []export.Cell{u}
	return (&export.Netlist{Modules: []*export.Module{out}}).RTLIL()
}

// leaves calls f for each part of a port that is a port of its own in
// GHDL's Verilog: what is no record.
func leaves(d *rtl.Design, t *rtl.Type, name string, lo, w int,
	f func(name string, t *rtl.Type, lo, w int),
) {
	if t == nil || t.Kind != rtl.RecordType {
		f(name, t, lo, w)
		return
	}
	hi := lo + w
	for _, x := range t.Fields {
		ft := d.Type(x.Type)
		hi -= ft.Width
		leaves(d, ft, name+"["+x.Name+"]", hi, ft.Width, f)
	}
}

// ghdlName is the name GHDL gives an object of an entity in Verilog:
// generates and blocks are part of it.
func ghdlName(name string) string {
	return strings.NewReplacer(".", "_", "(", "[", ")", "]").Replace(name)
}

// A cut is a signal of the IR under the name and in the bit order of
// GHDL's netlist, once both are flat.
type cut struct {
	ghdl  string // in the flat netlist below refTop
	wire  string // in GoHard's flat netlist
	width int
	bits  []int
}

// cutsOf lists the signals that hold registers, and the words of the
// memories: what both netlists must have in common if they are the same
// hardware.
func cutsOf(d *rtl.Design) []cut {
	mods := map[string]*rtl.Module{}
	for _, m := range d.Modules {
		mods[m.Name] = m
	}
	var out []cut
	var walk func(m *rtl.Module, ir, ghdl string)
	walk = func(m *rtl.Module, ir, ghdl string) {
		state := map[rtl.NetID]bool{}
		for i := range m.Cells {
			c := &m.Cells[i]
			state[c.Y] = c.Reg != nil
			if c.Mem == nil {
				continue
			}
			for _, r := range c.Mem.Reads {
				state[r.Data] = len(r.Clock) > 0
			}
		}
		for i := range m.Nets {
			n := &m.Nets[i]
			if n.Name == "" || strings.Contains(n.Name, "$") ||
				!state[rtl.NetID(i)] && !slices.ContainsFunc(n.Assign,
					func(x rtl.Chunk) bool { return state[x.Net] }) {
				continue
			}
			t := d.Type(n.Type)
			if isPort := slices.ContainsFunc(m.Ports,
				func(p rtl.Port) bool { return p.Net == rtl.NetID(i) },
			); !isPort {
				out = append(out, cut{ghdl + ghdlName(n.Name), ir + n.Name,
					n.Width, ghdlBits(d, t, 0, n.Width)})
				continue
			}
			leaves(d, t, n.Name, 0, n.Width, func(name string, t *rtl.Type,
				lo, w int,
			) {
				out = append(out, cut{ghdl + name, ir + n.Name, w,
					ghdlBits(d, t, lo, w)})
			})
		}
		for i := range m.Cells {
			c := &m.Cells[i]
			switch {
			case c.Kind == rtl.Mem && len(c.Mem.Writes) > 0:
				down := descending(m, c.Mem)
				for a := range c.Mem.Depth {
					at := a // GHDL counts from the lowest index
					if down {
						at = c.Mem.Depth - 1 - a
					}
					out = append(out, cut{
						ghdl + ghdlName(c.Name) + "[" + strconv.Itoa(at) + "]",
						ir + c.Name + "[" + strconv.Itoa(a) + "]",
						c.Mem.Width, nil})
				}
			case c.Kind == rtl.Inst && mods[c.Inst.Of].Kind == rtl.Logic:
				walk(mods[c.Inst.Of], ir+c.Name+".",
					ghdl+ghdlName(c.Name)+".")
			}
		}
	}
	walk(d.Module(d.Top), "", refCell+".")
	return out
}

// uncutBy lists the cuts of GoHard's netlist that wires, the public
// wires of GHDL's flat netlist, does not have.
func uncutBy(cuts []cut, wires map[string]int) []string {
	var out []string
	for _, c := range cuts {
		if wires[c.ghdl] != c.width {
			out = append(out, c.ghdl)
		}
	}
	return out
}

// cutScripts returns the Yosys commands that give the cuts one name in
// both flat netlists.
func cutScripts(cuts []cut) (gold, gate []string, names []export.Cut) {
	for i, c := range cuts {
		name := "cut" + strconv.Itoa(i)
		names = append(names, export.Cut{Name: name, Width: c.width})
		add := fmt.Sprintf("add -wire %s %d", name, c.width)
		gold = append(gold, add, "connect -set "+name+` \`+c.ghdl)
		from := `\` + c.wire
		parts := []string{}
		for _, s := range bitsOf(1, c.bits) {
			parts = append(parts, fmt.Sprintf("%s[%d:%d]", from,
				s.Lo+s.Width-1, s.Lo))
		}
		if c.bits == nil {
			parts = []string{from}
		}
		slices.Reverse(parts)
		gate = append(gate, add, "connect -set "+name+" "+
			strings.Join(parts, ","))
	}
	return gold, gate, names
}

var wireLine = regexp.MustCompile(
	`(?m)^  wire (?:width (\d+) )?.*?(?:# )?\\(\S+)$`)

// publicWires reads the public wires of a module from RTLIL text.
func publicWires(il []byte) map[string]int {
	out := map[string]int{}
	for _, m := range wireLine.FindAllSubmatch(il, -1) {
		w := 1
		if len(m[1]) > 0 {
			w, _ = strconv.Atoi(string(m[1]))
		}
		out[string(m[2])] = w
	}
	return out
}

// descending reports whether the addresses of a memory are its last
// address less something: what an array with a downto range gives. A
// wrong answer pairs the wrong words, which no proof survives.
func descending(m *rtl.Module, mem *rtl.Memory) bool {
	var ports []rtl.Sig
	for _, r := range mem.Reads {
		ports = append(ports, r.Addr)
	}
	for _, w := range mem.Writes {
		ports = append(ports, w.Addr)
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind != rtl.Sub || !slices.ContainsFunc(ports,
			func(a rtl.Sig) bool { return len(a) > 0 && a[0].Net == c.Y }) {
			continue
		}
		k, _ := c.A.Const()
		if n, ok := k.Uint64(); ok && n == uint64(mem.Depth-1) {
			return true
		}
	}
	return false
}
