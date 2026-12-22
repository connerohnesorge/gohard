package constraint

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/parts"
)

// Shape is how a port's type maps to nets.
type Shape uint8

// Shapes.
const (
	// Unknown is a type GoHard has no naming rule for, or
	// bounds that are not static; the port is not checked.
	Unknown Shape = iota
	// Scalar is one net named as the port.
	Scalar
	// Vector is Width nets named port[0] up.
	Vector
)

// Port is a port of the top entity, with the net names synthesis gives
// it. GHDL and GoHard number the bits of a vector from 0 at its right
// end whatever its VHDL bounds are, so x(0 to 3) has x[0] for x(3).
type Port struct {
	// Ident is the identifier as its declaration writes it, with the
	// backslashes of an extended identifier.
	Ident string
	// Field selects one element of a record port as the netlist names
	// it, "[deep][lo]"; such a port has one Port per element.
	Field string
	// Decl is the place of the port in the entity's declaration, from
	// 0; elements of one record share it.
	Decl  int
	Shape Shape
	// Width is the number of bits of a Vector.
	Width int
	// Indexed reports that Left and Right are the VHDL bounds of a
	// one-dimensional array of bits, so Element can name a bit.
	Indexed     bool
	Left, Right int64
	// VHDL reports that the tool keeps the VHDL index of a bit, so
	// x(8) of x(8 downto 1) is x[8] (Top.For).
	VHDL bool
	// Mode is the VHDL mode ("in").
	Mode string
	// Path, Line, Col and EndCol locate the identifier.
	Path              string
	Line, Col, EndCol int
}

// NetName is the name synthesis gives a port, a rule measured with
// yosys, its GHDL plugin and nextpnr 0.11.1 (#81): a basic identifier
// keeps the letter case of its declaration, and an extended identifier
// loses its backslashes when only letters, digits and underscores are
// between them, or else keeps them.
func NetName(ident string) string {
	if len(ident) < 3 || ident[0] != '\\' {
		return ident
	}
	in := ident[1 : len(ident)-1]
	for i := 0; i < len(in); i++ {
		c := in[i]
		if c != '_' && (c < '0' || c > '9') && (c|0x20 < 'a' ||
			c|0x20 > 'z') {
			return ident
		}
	}
	return in
}

// Name is the name of the port without an index.
func (p Port) Name() string { return NetName(p.Ident) + p.Field }

// Net is the name of one net: bit counts from 0 at the right end of a
// vector and is ignored for a scalar.
func (p Port) Net(bit int) string {
	if p.Shape != Vector && !(p.VHDL && p.Indexed) {
		return p.Name()
	}
	return p.Name() + "[" + strconv.FormatInt(p.index(bit),
		10) + "]"
}

// index is the number a net's name gives to bit.
func (p Port) index(bit int) int64 {
	switch {
	case !p.VHDL || !p.Indexed:
		return int64(bit)
	case p.Left < p.Right:
		return p.Right - int64(bit)
	}
	return p.Right + int64(bit)
}

// bit is the inverse of index; it may be outside the port.
func (p Port) bit(index int) int {
	switch {
	case !p.VHDL || !p.Indexed:
		return index
	case p.Left < p.Right:
		return int(p.Right - int64(index))
	}
	return int(int64(index) - p.Right)
}

// Nets returns every net, bit 0 first, or nil for an Unknown shape.
func (p Port) Nets() []string {
	switch p.Shape {
	case Scalar:
		return []string{p.Net(0)}
	case Vector:
		out := make([]string, p.Width)
		for i := range out {
			out[i] = p.Net(i)
		}
		return out
	}
	return nil
}

// Element is the VHDL name of bit: "x(3)" for x[0] of x(0 to 3).
func (p Port) Element(bit int) string {
	name := p.Ident + strings.NewReplacer("[", ".", "]", "").Replace(
		p.Field)
	if p.Shape != Vector || !p.Indexed {
		return name
	}
	i := p.Right + int64(bit)
	if p.Left < p.Right {
		i = p.Right - int64(bit)
	}
	return name + "(" + strconv.FormatInt(i, 10) + ")"
}

// Top is the entity a constraint file is about.
type Top struct {
	Name  string
	Ports []Port
}

// VendorNames reports a format whose tools (Quartus, Vivado, Radiant)
// synthesize the VHDL themselves and keep its indices, unlike yosys. An
// SDC file belongs to the flow of the family.
func VendorNames(f Format, fam parts.Family) bool {
	return f.Tcl() && (f != SDC || Native(fam) == FormatNone)
}

// For returns t with the names the files of format f use for a part of
// the family.
func (t Top) For(f Format, fam parts.Family) *Top {
	if !VendorNames(f, fam) {
		return &t
	}
	t.Ports = slices.Clone(t.Ports)
	for i := range t.Ports {
		p := &t.Ports[i]
		p.VHDL = true
		if p.Field != "" { // each vendor names elements its own way
			p.Field, p.Shape = "", Unknown
		}
	}
	return &t
}

// Status is the result of looking a constraint's name up in a Top.
type Status uint8

// Lookup results.
const (
	// NoPort: no port has the name, in any letter case.
	NoPort Status = iota
	// Found: the name is a net of the port.
	Found
	// Whole: the name is a vector without an index.
	Whole
	// WrongCase: the name differs from the net in letter case only.
	WrongCase
	// BadIndex: the port is a vector without that bit.
	BadIndex
	// NotVector: the name indexes a scalar.
	NotVector
	// Unchecked: the name is of a port, but GoHard has no rule for the
	// part it selects.
	Unchecked
)

// Match is a looked-up name.
type Match struct {
	Status Status
	// Port is an index into Top.Ports, -1 for NoPort.
	Port int
	// Bit is the bit the name selects, or -1.
	Bit int
	// Base is the length of the name without its index; it ends in the
	// Port.Field.
	Base int
}

// Lookup finds the port that name means, exactly when it can.
func (t Top) Lookup(name string) Match {
	if i := t.port(name, false); i >= 0 {
		return t.match(i, len(name), -1, false)
	}
	base, bit, indexed := cutIndex(name)
	if indexed {
		if i := t.port(base, false); i >= 0 {
			return t.match(i, len(base), bit, false)
		}
	}
	if i := t.port(name, true); i >= 0 {
		return t.match(i, len(name), -1, true)
	}
	if indexed {
		if i := t.port(base, true); i >= 0 {
			return t.match(i, len(base), bit, true)
		}
	}
	if i := strings.IndexAny(name, "[."); i > 0 {
		if n := t.port(name[:i], false); n >= 0 &&
			t.Ports[n].part(name[i:]) {
			return Match{Unchecked, n, -1, i}
		}
	}
	return Match{Port: -1, Bit: -1}
}

// part reports whether sel, "[a]", ".a", "[1][0]" or "[7:0]", may
// select a part of the port: a field, an element or a slice, which only
// the vendor tools name.
func (p Port) part(sel string) bool {
	return p.Shape == Unknown || p.VHDL && (!p.Indexed ||
		sel[0] == '[' && strings.Trim(sel, "[]0123456789:.") == "")
}

func (t Top) match(i, base, bit int, folded bool) Match {
	p := t.Ports[i]
	m := Match{Port: i, Bit: bit, Base: base}
	if bit >= 0 && p.VHDL && p.Indexed {
		bit = p.bit(bit)
		m.Bit = max(bit, 0)
		if bit < 0 || bit >= p.Width {
			m.Status = BadIndex
			return m
		}
	}
	switch {
	case p.Shape == Unknown,
		p.VHDL && !p.Indexed && p.Shape == Vector && bit >= 0:
		m.Status = Unchecked
	case p.Shape == Scalar && bit >= 0 && !(p.VHDL && p.Indexed):
		m.Status = NotVector
	case p.Shape == Vector && bit < 0:
		m.Status = Whole
	case p.Shape == Vector && bit >= p.Width:
		m.Status = BadIndex
	case folded:
		m.Status = WrongCase
	default:
		m.Status = Found
	}
	return m
}

// port returns the index of the port whose net name is name. An
// extended identifier never matches in another letter case.
func (t Top) port(name string, fold bool) int {
	return slices.IndexFunc(t.Ports, func(p Port) bool {
		if fold {
			return !strings.HasPrefix(p.Ident, `\`) &&
				strings.EqualFold(p.Name(), name)
		}
		return p.Name() == name
	})
}

// cutIndex splits name[3].
func cutIndex(name string) (base string, bit int, ok bool) {
	i := strings.LastIndexByte(name, '[')
	if i <= 0 || !strings.HasSuffix(name, "]") {
		return name, -1, false
	}
	n, err := strconv.ParseUint(name[i+1:len(name)-1], 10, 31)
	if err != nil {
		return name, -1, false
	}
	return name[:i], int(n), true
}

// Suggest returns the port name closest to name, "" when none is
// close, in the form the files use: x(3) gives x[3].
func (t Top) Suggest(name string) string {
	base, index := name, ""
	if i := strings.LastIndexAny(name, "[("); i > 0 {
		base = name[:i]
		index = strings.Trim(name[i:], "[()]")
	}
	best, dist := -1, 0
	for i, p := range t.Ports {
		n := strings.ToLower(p.Name())
		d := distance(strings.ToLower(base), n)
		if p.Field != "" {
			d = min(d, distance(strings.ToLower(name), n))
		}
		if d <= len(base)/2 && (best < 0 || d < dist) {
			best, dist = i, d
		}
	}
	if best < 0 {
		return ""
	}
	p := t.Ports[best]
	if p.Shape == Vector {
		if n, err := strconv.Atoi(index); err == nil {
			if b := p.bit(n); b >= 0 && b < p.Width {
				return p.Net(b)
			}
		}
		return p.Net(0)
	}
	return p.Name()
}

// distance is the edit distance between two short names.
func distance(a, b string) int {
	if len(a) > 200 || len(b) > 200 {
		return len(a) + len(b)
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		prev := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := prev
			if a[i-1] != b[j-1] {
				cost++
			}
			prev = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}
