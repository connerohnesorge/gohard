package impl

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// design is the part of a Yosys JSON netlist (write_json, and nextpnr's
// --write) the record needs.
type design struct {
	Modules map[string]module `json:"modules"`
}

type module struct {
	Attributes map[string]any      `json:"attributes"`
	Ports      map[string]jsonPort `json:"ports"`
	Cells      map[string]jsonCell `json:"cells"`
	Nets       map[string]jsonNet  `json:"netnames"`
}

type jsonPort struct {
	Direction string `json:"direction"`
	Bits      []bit  `json:"bits"`
}

type jsonCell struct {
	Type        string            `json:"type"`
	Parameters  map[string]any    `json:"parameters"`
	Attributes  map[string]any    `json:"attributes"`
	Directions  map[string]string `json:"port_directions"`
	Connections map[string][]bit  `json:"connections"`
}

type jsonNet struct {
	Bits       []bit          `json:"bits"`
	Offset     int            `json:"offset"`
	Upto       int            `json:"upto"`
	Attributes map[string]any `json:"attributes"`
}

// bit is a net number, or constant for a "0", "1", "x" or "z".
type bit int

const constant bit = -1

func (b *bit) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		*b = constant
		return nil
	}
	var n int
	err := json.Unmarshal(data, &n)
	*b = bit(n)
	return err
}

func (m module) set(attr string) bool {
	s, ok := m.Attributes[attr].(string)
	return ok && strings.Contains(s, "1")
}

func src(attrs map[string]any) string {
	s, _ := attrs["src"].(string)
	return s
}

// netlist is the top module of a mapped netlist with the indexes the
// critical path needs.
type netlist struct {
	name string
	top  module
	// nets maps "count[3]" to its bit, driver a bit to the name of the
	// cell that drives it, and regs a bit to the register whose data
	// input it is.
	nets   map[string]bit
	driver map[bit]string
	regs   map[bit]string
}

// parseNetlist finds the top module of a mapped netlist: the one marked
// top, or the only one that is not a library cell.
func parseNetlist(data []byte) (*netlist, error) {
	var d design
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	var tops, all []string
	for _, name := range sortedKeys(d.Modules) {
		m := d.Modules[name]
		if m.set("blackbox") || m.set("whitebox") {
			continue
		}
		all = append(all, name)
		if m.set("top") {
			tops = append(tops, name)
		}
	}
	if len(tops) == 0 {
		tops = all
	}
	if len(tops) != 1 {
		return nil, fmt.Errorf("the netlist has %d top modules",
			len(tops))
	}
	n := &netlist{name: tops[0], top: d.Modules[tops[0]],
		nets: map[string]bit{}, driver: map[bit]string{},
		regs: map[bit]string{}}
	if len(n.top.Ports) == 0 {
		return nil, fmt.Errorf("the top module %s has no ports", n.name)
	}
	for _, name := range sortedKeys(n.top.Nets) {
		net := n.top.Nets[name]
		if len(net.Bits) == 1 {
			n.nets[name] = net.Bits[0]
			continue
		}
		for i, b := range net.Bits {
			at := i
			if net.Upto != 0 {
				at = len(net.Bits) - 1 - i
			}
			n.nets[fmt.Sprintf("%s[%d]", name, net.Offset+at)] = b
		}
	}
	for _, name := range sortedKeys(n.top.Cells) {
		c := n.top.Cells[name]
		for _, port := range sortedKeys(c.Connections) {
			for _, b := range c.Connections[port] {
				switch {
				case b == constant:
				case c.Directions[port] == "output":
					n.driver[b] = name
				case isRegister(c.Type) && (port == "D" || port == "DI"):
					n.regs[b] = name
				}
			}
		}
	}
	return n, nil
}

// isRegister reports whether a mapped cell type is a flip-flop: SB_DFF*
// (iCE40), TRELLIS_FF (ECP5) or DFF* (Gowin).
func isRegister(typ string) bool {
	return strings.HasPrefix(typ, "SB_DFF") || typ == "TRELLIS_FF" ||
		strings.HasPrefix(typ, "DFF")
}

func (n *netlist) ports() []Port {
	out := []Port{}
	for _, name := range sortedKeys(n.top.Ports) {
		p := n.top.Ports[name]
		out = append(out, Port{Name: name, Direction: p.Direction,
			Width: len(p.Bits)})
	}
	return out
}

func (n *netlist) cells() []CellCount {
	count := map[string]int{}
	for _, name := range sortedKeys(n.top.Cells) {
		// $scopeinfo cells only carry the hierarchy.
		if t := n.top.Cells[name].Type; !strings.HasPrefix(t, "$") {
			count[t]++
		}
	}
	out := []CellCount{}
	for _, t := range sortedKeys(count) {
		out = append(out, CellCount{Type: t, Count: count[t]})
	}
	return out
}

// globalSuffixes are what nextpnr-ice40 adds to the name of a net for the
// part behind the global buffer it puts in.
var globalSuffixes = []string{"_$glb_clk", "_$glb_ce", "_$glb_sr"}

// net finds the net of the netlist that a net of the placed design is,
// also behind a global buffer.
func (n *netlist) net(name string) (string, bit, bool) {
	b, ok := n.nets[name]
	for i := 0; !ok && i < len(globalSuffixes); i++ {
		if base, cut := strings.CutSuffix(name, globalSuffixes[i]); cut {
			name = base
			b, ok = n.nets[name]
		}
	}
	return name, b, ok
}

// netSrc is the src attribute of the cell driving a net, or of the net.
func (n *netlist) netSrc(net string) string {
	net, b, ok := n.net(net)
	if !ok {
		return ""
	}
	s := src(n.top.Cells[n.driver[b]].Attributes)
	if i := strings.LastIndexByte(net, '['); i > 0 {
		s += "|" + src(n.top.Nets[net[:i]].Attributes)
	}
	return s + "|" + src(n.top.Nets[net].Attributes)
}

// tracePath is the gohard.path attribute: the VHDL object or process that
// GoHard's exporter says a net or cell is of (docs/export.md).
func tracePath(attrs map[string]any) string {
	s, _ := attrs["gohard.path"].(string)
	return s
}

// netPath is the path of a net, of the vector it is a bit of, or of the
// cell that drives it.
func (n *netlist) netPath(net string) string {
	net, b, ok := n.net(net)
	if !ok {
		return ""
	}
	if i := strings.LastIndexByte(net, '['); i > 0 {
		if p := tracePath(n.top.Nets[net[:i]].Attributes); p != "" {
			return p
		}
	}
	return cmp.Or(tracePath(n.top.Nets[net].Attributes),
		tracePath(n.top.Cells[n.driver[b]].Attributes))
}

func (n *netlist) cellPath(name string) string {
	c, _ := n.cell(name)
	return tracePath(c.Attributes)
}

// clockName is the port a clock net comes from through an input buffer
// (Gowin names the net after the buffer), else the net itself.
func (n *netlist) clockName(net string) string {
	c := n.top.Cells[n.driver[n.nets[net]]]
	if c.Type != "IBUF" || len(c.Connections["I"]) != 1 {
		return net
	}
	for _, name := range sortedKeys(n.top.Ports) {
		p := n.top.Ports[name]
		if len(p.Bits) == 1 && p.Bits[0] == c.Connections["I"][0] {
			return name
		}
	}
	return net
}

// packedSuffixes are what nextpnr adds to the name of a cell it packed
// into a logic cell.
var packedSuffixes = []string{"_DFFLC", "_LC", "$CARRY", "$COMB",
	"$CCU2_COMB0", "$CCU2_COMB1"}

// cell finds the cell of the netlist that a placed cell was made of.
func (n *netlist) cell(name string) (jsonCell, bool) {
	c, ok := n.top.Cells[name]
	for i := 0; !ok && i < len(packedSuffixes); i++ {
		base, cut := strings.CutSuffix(name, packedSuffixes[i])
		if cut {
			c, ok = n.top.Cells[base]
		}
	}
	return c, ok
}

// cellSrc is the src attribute of a placed cell: its own, or that of
// the register it was packed with.
func (n *netlist) cellSrc(name string) string {
	c, ok := n.cell(name)
	if !ok {
		return ""
	}
	s := src(c.Attributes)
	for _, port := range sortedKeys(c.Connections) {
		if c.Directions[port] != "output" {
			continue
		}
		for _, b := range c.Connections[port] {
			if r, ok := n.regs[b]; ok {
				s += "|" + src(n.top.Cells[r].Attributes)
			}
		}
	}
	return s
}

// placementDigest hashes where nextpnr placed each cell.
func placementDigest(placed []byte) (string, error) {
	var d design
	if err := json.Unmarshal(placed, &d); err != nil {
		return "", err
	}
	if len(d.Modules) != 1 {
		return "", errors.New("the placed netlist is not one module")
	}
	var b strings.Builder
	for _, top := range sortedKeys(d.Modules) {
		m := d.Modules[top]
		for _, name := range sortedKeys(m.Cells) {
			bel, _ := m.Cells[name].Attributes["NEXTPNR_BEL"].(string)
			fmt.Fprintf(&b, "%q %q\n", name, bel)
		}
	}
	return hash([]byte(b.String())), nil
}

func sortedKeys[K cmp.Ordered, V any](m map[K]V) []K {
	return slices.Sorted(maps.Keys(m))
}
