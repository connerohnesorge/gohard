package constraint

import (
	"slices"
	"strconv"
	"strings"
)

// Shape is how a port's type maps to nets.
type Shape uint8

// Shapes.
const (
	// Unknown is a type GoHard has no naming rule for (a record), or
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
	Shape Shape
	// Width is the number of bits of a Vector.
	Width int
	// Indexed reports that Left and Right are the VHDL bounds of a
	// one-dimensional array of bits, so Element can name a bit.
	Indexed     bool
	Left, Right int64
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

// Net is the name of one net: bit counts from 0 at the right end of a
// vector and is ignored for a scalar.
func (p Port) Net(bit int) string {
	if p.Shape != Vector {
		return NetName(p.Ident)
	}
	return NetName(p.Ident) + "[" + strconv.Itoa(bit) + "]"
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
	if p.Shape != Vector || !p.Indexed {
		return p.Ident
	}
	i := p.Right + int64(bit)
	if p.Left < p.Right {
		i = p.Right - int64(bit)
	}
	return p.Ident + "(" + strconv.FormatInt(i, 10) + ")"
}

// Top is the entity a constraint file is about.
type Top struct {
	Name  string
	Ports []Port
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
	// Unchecked: the port's shape is not known.
	Unchecked
)

// Match is a looked-up name.
type Match struct {
	Status Status
	// Port is an index into Top.Ports, -1 for NoPort.
	Port int
	// Bit is the bit the name selects, or -1.
	Bit int
	// Base is the length of the name without its index.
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
	return Match{Port: -1, Bit: -1}
}

func (t Top) match(i, base, bit int, folded bool) Match {
	m := Match{Port: i, Bit: bit, Base: base}
	p := t.Ports[i]
	switch {
	case p.Shape == Unknown:
		m.Status = Unchecked
	case p.Shape == Scalar && bit >= 0:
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
				strings.EqualFold(p.Ident, name)
		}
		return NetName(p.Ident) == name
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
		d := distance(strings.ToLower(base),
			strings.ToLower(NetName(p.Ident)))
		if d <= len(base)/2 && (best < 0 || d < dist) {
			best, dist = i, d
		}
	}
	if best < 0 {
		return ""
	}
	p := t.Ports[best]
	if p.Shape == Vector {
		if n, err := strconv.Atoi(index); err == nil && n >= 0 &&
			n < p.Width {
			return p.Net(n)
		}
		return p.Net(0)
	}
	return NetName(p.Ident)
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
