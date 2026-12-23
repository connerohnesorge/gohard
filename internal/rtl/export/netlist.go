package export

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// A Netlist is a design as Yosys sees it: what an RTLIL or JSON file
// holds, without processes and memory objects. Every writer starts from
// one and every reader makes one.
type Netlist struct {
	Modules []*Module
}

// Module returns the module with the identifier id, or nil.
func (n *Netlist) Module(id string) *Module {
	for _, m := range n.Modules {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// A Module is one RTLIL module. A Sig of it refers to Wires by their
// index; entry 0 is unused.
type Module struct {
	ID    string // with its \ or $, as all identifiers here
	Attrs []Prop
	// Params are the parameters a black box takes. Only RTLIL has them.
	Params []string
	Wires  []Wire
	Cells  []Cell
	Conns  []Connect
}

// A Wire is a net or a port.
type Wire struct {
	ID    string
	Width int
	Port  int // position of a port, from 1; 0 is no port
	Dir   rtl.Dir
	// Offset, Upto and Signed say how the HDL numbered the bits. The
	// writers do not use them.
	Offset int
	Upto   bool
	Signed bool
	Attrs  []Prop
}

// A Cell is an instance of a module or of one of Yosys's own cells.
type Cell struct {
	ID     string
	Type   string
	Attrs  []Prop
	Params []Prop
	Ports  []PortConn
}

// A PortConn connects one port of a cell.
type PortConn struct {
	ID  string
	Dir rtl.Dir
	// HasDir is false if the file does not say the direction and the
	// cell type is not known.
	HasDir bool
	Sig    rtl.Sig
}

// A Connect makes R drive L.
type Connect struct{ L, R rtl.Sig }

// A Prop is an attribute or a parameter.
type Prop struct {
	ID    string
	Value Value
}

// A Value is a constant or a string.
type Value struct {
	Bits   rtl.Const
	Signed bool
	Text   string
	IsText bool
}

// num is a plain number, a constant of 32 bits.
func num(v int) Value { return Value{Bits: rtl.Uint(32, uint64(v))} }

func bits(c rtl.Const) Value { return Value{Bits: c} }

func text(s string) Value { return Value{Text: s, IsText: true} }

func flag(b bool) Value {
	if b {
		return num(1)
	}
	return num(0)
}

// int returns the value as a number, the default for a string or a
// constant that is none.
func (v Value) int(def int) int {
	if v.IsText {
		return def
	}
	if n, ok := v.Bits.Uint64(); ok && n < 1<<40 {
		return int(n)
	}
	return def
}

func prop(ps []Prop, id string) (Value, bool) {
	for _, p := range ps {
		if p.ID == id {
			return p.Value, true
		}
	}
	return Value{}, false
}

// Param returns the parameter or constant attribute called name.
func (c *Cell) Param(name string) (Value, bool) {
	return prop(c.Params, `\`+name)
}

// Port returns the signal at the port called name, nil if there is
// none.
func (c *Cell) Port(name string) rtl.Sig {
	for _, p := range c.Ports {
		if p.ID == `\`+name {
			return p.Sig
		}
	}
	return nil
}

func sortProps(ps []Prop) {
	slices.SortStableFunc(ps, func(a, b Prop) int {
		return strings.Compare(a.ID, b.ID)
	})
}

// portDirs are the output ports of Yosys's own cells; all others are
// inputs. $mem_v2 is the only cell with another output.
func internalDir(typ, port string) rtl.Dir {
	switch {
	case port == `\Y`, port == `\Q`,
		typ == "$mem_v2" && port == `\RD_DATA`:
		return rtl.Out
	}
	return rtl.In
}
