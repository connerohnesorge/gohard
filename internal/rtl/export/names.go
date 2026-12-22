package export

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// ID returns the RTLIL identifier of an IR name: the one rule from
// VHDL paths to netlist names that every format, the constraint files'
// port check and the trace share.
//
//   - A name of a VHDL object keeps its text: gen(3).q is \gen(3).q,
//     and the trace shows the same object as tb.dut.gen(3).q.
//   - A generated name, one with a path segment that starts with $, is
//     private to Yosys: $add$q stays, and u0.$add$q is $.u0.$add$q.
//   - Bytes that some netlist format gives a meaning are written %XX:
//     blanks, control characters, everything outside ASCII and
//     % \ " # = [ ].
//
// Name is its inverse, and no two names have the same identifier.
func ID(name string) string {
	switch {
	case name == "$":
		return loneDollar
	case strings.HasPrefix(name, "$."):
		return "$%2E" + escape(name[2:])
	case strings.HasPrefix(name, "$"):
		return escape(name)
	case strings.Contains(name, ".$"):
		return "$." + escape(name)
	}
	return `\` + escape(name)
}

// Name returns the IR name an RTLIL identifier stands for. An
// identifier that ID cannot have made, as Yosys invents them, gives a
// name too; ok is then false.
func Name(id string) (name string, ok bool) {
	if id == loneDollar {
		return "$", true
	}
	rest, public := strings.CutPrefix(id, `\`)
	if !public && strings.HasPrefix(id, "$.") {
		rest = id[2:]
	}
	name = unescape(rest)
	return name, name != "" && ID(name) == id
}

// loneDollar stands for the name $, as Yosys has no identifier of one
// character. ID makes it of no other name: a $ is never escaped.
const loneDollar = "$%24"

func special(c byte) bool {
	return c <= ' ' || c > '~' || strings.IndexByte(`%\"#=[]`, c) >= 0
}

func escape(s string) string { return escapeIf(s, special) }

// safe escapes only what is not printable ASCII, for the text of
// attributes: Yosys 0.72 writes invalid JSON for other bytes.
func safe(s string) string {
	return escapeIf(s, func(c byte) bool {
		return c < ' ' || c > '~' || c == '%'
	})
}

func escapeIf(s string, special func(c byte) bool) string {
	const hex = "0123456789ABCDEF"
	n := 0
	for i := range len(s) {
		if special(s[i]) {
			n++
		}
	}
	if n == 0 {
		return s
	}
	b := make([]byte, 0, len(s)+2*n)
	for i := range len(s) {
		c := s[i]
		if special(c) {
			b = append(b, '%', hex[c>>4], hex[c&15])
			continue
		}
		b = append(b, c)
	}
	return string(b)
}

// unescape inverts escape and safe.
func unescape(s string) string {
	if strings.IndexByte(s, '%') < 0 {
		return s
	}
	b := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			v, err := strconv.ParseUint(s[i+1:i+3], 16, 8)
			if err == nil {
				b = append(b, byte(v))
				i += 2
				continue
			}
		}
		b = append(b, s[i])
	}
	return string(b)
}

// plain returns an identifier as Yosys prints it in JSON, BLIF and
// reports: without the backslash of a public name, unless what follows
// would then read as another name.
func plain(id string) string {
	if len(id) < 2 || id[0] != '\\' || id[1] == '$' || id[1] == '\\' ||
		id[1] >= '0' && id[1] <= '9' {
		return id
	}
	return id[1:]
}

// unplain inverts plain.
func unplain(s string) string {
	if s != "" && s[0] != '\\' && s[0] != '$' {
		return `\` + s
	}
	return s
}

// BitName returns the name of bit number bit of a net or port in BLIF
// and in nextpnr, for example in a .pcf file: q, or q[2] if it is
// wider than one bit.
func BitName(name string, width, bit int) string {
	s := plain(ID(name))
	if width > 1 {
		s += "[" + itoa(bit) + "]"
	}
	return s
}

func itoa(n int) string { return strconv.Itoa(n) }

// A NameRow is one entry of the name table.
type NameRow struct {
	Kind    string // "module", "port", "net", "cell" or "alias"
	Module  string // the IR module
	Name    string // the IR name; of a net, also its trace path below root
	Path    string // with Options.Root, in the top module; else Name
	Netlist string // as Yosys prints it
	Width   int    // of ports and nets
}

// Names lists every name of d with its netlist name, sorted by module
// and name. An alias has no netlist name: it is an object without a net
// of its own (rtl.Alias).
func Names(d *rtl.Design, o Options) []NameRow {
	var out []NameRow
	mods := moduleIDs(d)
	for _, m := range d.Modules {
		add := func(kind, name string, w int) {
			r := NameRow{
				Kind: kind, Module: m.Name, Name: name, Path: name,
				Width: w,
			}
			if m.Name == d.Top {
				r.Path = o.path(name)
			}
			if kind != "alias" {
				r.Netlist = plain(ID(name))
			}
			out = append(out, r)
		}
		out = append(out, NameRow{
			Kind: "module", Module: m.Name, Name: m.Name, Path: m.Name,
			Netlist: plain(mods[m.Name]),
		})
		ports := map[rtl.NetID]bool{}
		for _, p := range m.Ports {
			ports[p.Net] = true
		}
		for i := range m.Nets {
			if n := &m.Nets[i]; n.Name != "" {
				kind := "net"
				if ports[rtl.NetID(i)] {
					kind = "port"
				}
				add(kind, n.Name, n.Width)
			}
		}
		for i := range m.Cells {
			if c := &m.Cells[i]; c.Name != "" {
				add("cell", c.Name, 0)
			}
		}
		for _, a := range m.Aliases {
			add("alias", a.Path, a.Sig.Width())
		}
	}
	slices.SortStableFunc(out, func(a, b NameRow) int {
		if c := strings.Compare(a.Module, b.Module); c != 0 {
			return c
		}
		if (a.Kind == "module") != (b.Kind == "module") {
			if a.Kind == "module" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

// moduleIDs gives every module its identifier. The top module gets its
// entity's name, which is what the user types after -top, unless
// another module needs it.
func moduleIDs(d *rtl.Design) map[string]string {
	out := make(map[string]string, len(d.Modules))
	taken := false
	top := d.Module(d.Top)
	for _, m := range d.Modules {
		out[m.Name] = ID(m.Name)
		taken = taken || top != nil && m != top && m.Name == top.Entity
	}
	if top != nil && top.Entity != "" && !taken {
		out[top.Name] = ID(top.Entity)
	}
	return out
}

// TopID returns the netlist name of the top module, as the -top option
// of Yosys takes it.
func TopID(d *rtl.Design) string { return plain(moduleIDs(d)[d.Top]) }
