package parts

import (
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Board is one development board: its part and what the part's pins
// are wired to.
type Board struct {
	// Name is the name gohard.yaml uses, such as "icebreaker".
	Name string
	// Part is the part number and Die its die revision, "" when the
	// part number names it (see Resolve).
	Part, Die  string
	Resources  []Resource
	Connectors []Connector
}

// Resource is one thing on a board: a clock, an LED, one signal of an
// interface ("uart_0.rx") or a bus of pins.
type Resource struct {
	Name string
	// Dir is the direction seen from the FPGA: "i", "o", "io" or
	// "oe".
	Dir string
	// Pins are the package pins, bit 0 first.
	Pins []string
	// ClockHz is the frequency of a clock, or 0.
	ClockHz int64
	// Inverted reports an active-low resource.
	Inverted bool
	// Attrs are the I/O attributes in the names of the family's flow,
	// sorted by name.
	Attrs []Attr
}

// Attr is one I/O attribute.
type Attr struct{ Name, Value string }

// Connector is a header or socket; Contacts maps its contacts to pins
// in the board's order.
type Connector struct {
	Name     string
	Contacts []Contact
}

// Contact is one contact of a connector.
type Contact struct{ Name, Pin string }

// Boards returns every board, sorted by name. Callers must not modify
// them.
func Boards() []Board { return boards() }

// BoardNames returns the names of every board, sorted.
func BoardNames() []string {
	var out []string
	for _, b := range boards() {
		out = append(out, b.Name)
	}
	return out
}

// LookupBoard returns the board called name, in any letter case.
func LookupBoard(name string) (Board, bool) {
	for _, b := range boards() {
		if strings.EqualFold(b.Name, name) {
			return b, true
		}
	}
	return Board{}, false
}

// Pin returns the resources wired to a package pin.
func (b Board) Pin(pin string) []Resource {
	var out []Resource
	for _, r := range b.Resources {
		if slices.Contains(r.Pins, pin) {
			out = append(out, r)
		}
	}
	return out
}

var boards = sync.OnceValue(func() []Board {
	bs, _ := decodeBoards(string(Data("boards.txt")))
	return bs
})

// decodeBoards reads boards.txt (the grammar is in its header); bad
// lists the lines that are malformed.
func decodeBoards(src string) (out []Board, bad []int) {
	var group []int // the boards the next lines describe
	n := 0
	for line := range strings.Lines(src) {
		n++
		f := strings.Fields(line)
		switch {
		case len(f) == 0 || strings.HasPrefix(f[0], "#"):
		case (f[0] == "board" || f[0] == "also") && len(f) == 5:
			if f[0] == "board" {
				group = nil
			}
			b := Board{Name: f[1], Part: f[2], Die: f[3]}
			if b.Die == "-" {
				b.Die = ""
			}
			group = append(group, len(out))
			out = append(out, b)
		case f[0] == "pin" && len(f) >= 4 && len(group) > 0:
			r := Resource{Name: f[1], Dir: f[2],
				Pins: strings.Split(f[3], ",")}
			for _, a := range f[4:] {
				k, v, _ := strings.Cut(a, "=")
				switch k {
				case "clock":
					r.ClockHz, _ = strconv.ParseInt(v, 10, 64)
				case "inv":
					r.Inverted = true
				default:
					r.Attrs = append(r.Attrs, Attr{k, v})
				}
			}
			for _, i := range group {
				out[i].Resources = append(out[i].Resources, r)
			}
		case f[0] == "conn" && len(f) >= 2 && len(group) > 0:
			c := Connector{Name: f[1]}
			for _, a := range f[2:] {
				k, v, _ := strings.Cut(a, ":")
				c.Contacts = append(c.Contacts, Contact{k, v})
			}
			for _, i := range group {
				out[i].Connectors = append(out[i].Connectors, c)
			}
		default:
			bad = append(bad, n)
		}
	}
	slices.SortFunc(out, func(a, b Board) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out, bad
}
