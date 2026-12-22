package ice40

import (
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

type port struct {
	name  string
	dir   rtl.Dir
	width int
}

func in(name string, w int) port  { return port{name, rtl.In, w} }
func out(name string, w int) port { return port{name, rtl.Out, w} }

func ones(names string, dir rtl.Dir) []port {
	var ps []port
	for _, n := range strings.Fields(names) {
		ps = append(ps, port{n, dir, 1})
	}
	return ps
}

// cells lists the ports of the primitives this package knows, in the
// order of Yosys's techlibs/ice40/cells_sim.v. The registers and the
// memories with other clock edges are added by init.
var cells = map[string][]port{
	"SB_LUT4":  append(ones("O", rtl.Out), ones("I0 I1 I2 I3", rtl.In)...),
	"SB_CARRY": append(ones("CO", rtl.Out), ones("I0 I1 CI", rtl.In)...),
	"SB_GB": {
		in("USER_SIGNAL_TO_GLOBAL_BUFFER", 1),
		out("GLOBAL_BUFFER_OUTPUT", 1),
	},
	"SB_IO": slices.Concat([]port{{"PACKAGE_PIN", rtl.InOut, 1}},
		ones("LATCH_INPUT_VALUE CLOCK_ENABLE INPUT_CLK OUTPUT_CLK "+
			"OUTPUT_ENABLE D_OUT_0 D_OUT_1", rtl.In),
		ones("D_IN_0 D_IN_1", rtl.Out)),
	"SB_MAC16": slices.Concat(ones("CLK CE", rtl.In),
		[]port{in("C", 16), in("A", 16), in("B", 16), in("D", 16)},
		ones("AHOLD BHOLD CHOLD DHOLD IRSTTOP IRSTBOT ORSTTOP ORSTBOT "+
			"OLOADTOP OLOADBOT ADDSUBTOP ADDSUBBOT OHOLDTOP OHOLDBOT "+
			"CI ACCUMCI SIGNEXTIN", rtl.In),
		[]port{out("O", 32)}, ones("CO ACCUMCO SIGNEXTOUT", rtl.Out)),
}

// ramKinds are the suffixes of SB_RAM40_4K by the falling edges of the
// read and the write clock.
var ramKinds = map[string][2]bool{
	"": {}, "NR": {true, false}, "NW": {false, true},
	"NRNW": {true, true},
}

func init() {
	for _, name := range slices.Sorted(maps.Keys(dffs())) {
		ps := []port{out("Q", 1), in("C", 1)}
		s := dffShape(name)
		if s.en {
			ps = append(ps, in("E", 1))
		}
		if s.kind != rtl.ResetNone {
			ps = append(ps, in(s.pin, 1))
		}
		cells[name] = append(ps, in("D", 1))
	}
	for _, k := range slices.Sorted(maps.Keys(ramKinds)) {
		neg := ramKinds[k]
		rclk, wclk := "RCLK", "WCLK"
		if neg[0] {
			rclk += "N"
		}
		if neg[1] {
			wclk += "N"
		}
		cells["SB_RAM40_4K"+k] = []port{
			out("RDATA", 16), in(rclk, 1), in("RCLKE", 1), in("RE", 1),
			in("RADDR", 11), in(wclk, 1), in("WCLKE", 1), in("WE", 1),
			in("WADDR", 11), in("MASK", 16), in("WDATA", 16),
		}
	}
}

// A shape is what the name of a register says.
type shape struct {
	neg, en, value bool
	kind           rtl.ResetKind
	pin            string // of the reset, "" if there is none
}

// DFF returns the register cell with these features. value is what the
// reset gives. A synchronous reset with an enable acts only while the
// enable is 1.
func DFF(neg, en bool, reset rtl.ResetKind, value bool) string {
	name := "SB_DFF"
	if neg {
		name += "N"
	}
	if en {
		name += "E"
	}
	if reset != rtl.ResetNone {
		pin := "R"
		if value {
			pin = "S"
		}
		if reset == rtl.ResetSync {
			name += "S"
		}
		name += pin
	}
	return name
}

func dffs() map[string]shape {
	m := map[string]shape{}
	for i := range 4 {
		for _, k := range []rtl.ResetKind{
			rtl.ResetNone, rtl.ResetAsync, rtl.ResetSync,
		} {
			for _, v := range []bool{false, true} {
				s := shape{neg: i&1 != 0, en: i&2 != 0, kind: k, value: v}
				if k == rtl.ResetNone {
					if v {
						continue
					}
				} else if s.pin = "R"; v {
					s.pin = "S"
				}
				m[DFF(s.neg, s.en, k, v)] = s
			}
		}
	}
	return m
}

func dffShape(name string) shape { return dffs()[name] }

// Names returns the names of all cells, sorted.
func Names() []string {
	var out []string
	for n := range cells {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func newModule(name string) (*rtl.Module, *rtl.Builder) {
	m := rtl.NewModule(name)
	m.Entity = name
	b := rtl.NewBuilder(&rtl.Design{}, m)
	for _, p := range cells[name] {
		b.Port(p.name, p.dir, p.width)
	}
	return m, b
}

// Primitive returns the empty module of a cell, nil if it is not known.
func Primitive(name string) *rtl.Module {
	if cells[name] == nil {
		return nil
	}
	m, _ := newModule(name)
	m.Kind = rtl.Primitive
	return m
}

// Pad returns SB_IO with only the pins of a tri-state pad without
// registers: the others stay open, which is not the same as 0 for a
// clock.
func Pad() *rtl.Module {
	m := rtl.NewModule("SB_IO")
	m.Entity, m.Kind = "SB_IO", rtl.Primitive
	b := rtl.NewBuilder(&rtl.Design{}, m)
	for _, p := range cells["SB_IO"] {
		switch p.name {
		case "PACKAGE_PIN", "OUTPUT_ENABLE", "D_OUT_0", "D_IN_0":
			b.Port(p.name, p.dir, p.width)
		}
	}
	return m
}
