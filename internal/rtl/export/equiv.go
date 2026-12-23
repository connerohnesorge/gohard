package export

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// flattenLimit bounds the cells of a design that is flattened to find
// its clocks and names.
const flattenLimit = 1 << 20

// An EquivSide is one of the two netlists of an equivalence check.
type EquivSide struct {
	Read []string // Yosys commands that read it from Files
	Top  string   // Yosys id of its top module, "" for the design's
	// Flat are commands for the flat module, which has the memories as
	// registers. They have to add the wires of Equiv.Cuts.
	Flat []string
}

// A Cut is a signal that both sides have under one name, by the commands
// of EquivSide.Flat.
type Cut struct {
	Name  string // a public Yosys name without its backslash
	Width int
}

// Equiv says what to compare. The rule is the agreement law in one
// direction (docs/semantics.md, Q6): where Gold is 0 or 1, Gate is the
// same; where Gold is x, Gate may be anything. So Gold is the reference:
// GHDL's netlist when GoHard is checked, GoHard's when what a synthesis
// tool made of it is.
type Equiv struct {
	Gold, Gate EquivSide
	// Files are the files the commands read, as paths from the harness.
	Files []string
	// MultiClock makes one step one instant instead of one clock edge.
	// It is always so if the design has more than one clock, a clock
	// that is no input, or latches (docs/semantics.md, Q4).
	MultiClock bool
	// Cuts are more signals that have to agree. With the registers of
	// both sides among them, the proof is a short induction: if they
	// agree before a clock edge, they do after it. It fails also if only
	// a register differs and no output shows it.
	Cuts []Cut
}

// SBY returns a SymbiYosys file that proves with ABC's pdr that Gate
// refines Gold on every output. d gives the ports; it is either of the
// two or the design both come from. Inputs are 0 or 1, and an integer or
// enumeration has a value of its type. An unknown or undriven bit of Gate
// may have any value, in each step another; one of Gold allows all.
//
// The script stops unless both have the ports of d and no other, each
// with its width and direction: Yosys would leave out, cut or pad one that
// does not fit without a word. It also stops if the miter lost an output.
//
// Properties inside the two are removed: an assumption of either would
// limit what is compared, and a false one would prove anything. With one
// clock, the script stops if a register of either side has another clock
// than d says, since sby then forgets what clocks a register.
//
// Memories become registers, so it is for small ones only.
func SBY(d *rtl.Design, e Equiv) ([]byte, error) {
	top, err := equivTop(d)
	if err != nil {
		return nil, err
	}
	flat, err := rtl.Flatten(d, d.Top, flattenLimit)
	if err != nil {
		return nil, err
	}
	m := flat.Module(flat.Top)
	clock := oneClock(m)
	multi := e.MultiClock || clock == ""
	miter, err := equivMiter(flat, m, e.Cuts)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("[options]\nmode prove")
	step := "async2sync"
	if multi {
		p("multiclock on")
		step = "clk2fflogic"
	}
	p("\n[engines]\nabc pdr\n\n[script]")
	side := func(s EquivSide, name string, last ...string) {
		id := s.Top
		if id == "" {
			id = top
		}
		for _, c := range s.Read {
			p("%s", c)
		}
		p("hierarchy -check -top %s", id)
		for _, c := range PortChecks(id, topPorts(m)) {
			p("%s", c)
		}
		for _, c := range []string{"proc", "flatten", "chformal -remove"} {
			p("%s", c)
		}
		if twoClockMemory(m) {
			p("memory_nordff\nclk2fflogic\nmemory_map -formal")
		} else {
			p("memory_map")
		}
		if len(s.Flat) > 0 {
			p("cd %s", id)
			for _, c := range s.Flat {
				p("%s", c)
			}
			p("cd ..")
		}
		for _, c := range e.Cuts {
			p(`expose %s/w:\%s`, id, c.Name)
		}
		p("opt_clean")
		if !multi {
			p("select -assert-none t:$*latch* t:$_*LATCH*")
		}
		p("%s\ndffunmap", step)
		if !multi {
			// What is left of the registers when those that clock
			// clocks are taken away; %d is the difference.
			for _, c := range [][2]string{
				{"t:$dff", "CLK"}, {"t:$_*DFF*_", "C"},
			} {
				but := ""
				if clock != noClock {
					but = " w:" + clock + " %co1:+[" + c[1] + "] %d"
				}
				p("select -assert-none %s%s", c[0], but)
			}
		}
		for _, c := range last {
			p("%s", c)
		}
		p("opt_clean\nrename %s %s\ndesign -stash %s", id, name, name)
	}
	// xprop makes two ports of an output: its value and which bits are x.
	side(e.Gold, "gold", "setundef -undriven -undef",
		"xprop -formal -split-outputs -assume-def-inputs")
	side(e.Gate, "gate", "setundef -undriven -anyseq")
	p("design -copy-from gold -as gold gold")
	p("design -copy-from gate -as gate gate")
	p("read_rtlil miter.il\nhierarchy -check -top miter\nflatten\nopt_clean")
	p("select -assert-count %d t:$assert", outputs(m)+len(e.Cuts))
	p("\n[files]")
	for _, f := range e.Files {
		p("%s", f)
	}
	p("\n[file miter.il]\n%s", miter)
	return b.Bytes(), nil
}

// A PortShape is what both sides of a comparison must agree on about a
// port.
type PortShape struct {
	Name  string // as Yosys has it, without a backslash
	Width int
	Dir   rtl.Dir
}

// PortChecks returns Yosys commands that stop unless the module id has
// these ports and no other. They need Yosys to have the module selected
// whole, as it has after `hierarchy`.
func PortChecks(id string, ports []PortShape) []string {
	out := []string{"cd " + id}
	for _, p := range ports {
		is, not := "i", "o"
		if p.Dir == rtl.Out {
			is, not = not, is
		}
		// What a script would split or take for a pattern matches any
		// character: two ports that then look alike are an error.
		name := strings.Map(func(r rune) rune {
			if strings.ContainsRune(";*?[]\"'", r) {
				return '?'
			}
			return r
		}, p.Name)
		check := fmt.Sprintf("select -assert-count 1 %s:%s s:%d %%i",
			is, name, p.Width)
		if p.Dir == rtl.InOut {
			check += fmt.Sprintf(" %s:%s %%i", not, name)
		} else {
			check += fmt.Sprintf(" %s:%s %%d", not, name)
		}
		out = append(out, check)
	}
	return append(out, fmt.Sprintf("select -assert-count %d x:*",
		len(ports)), "cd ..")
}

func topPorts(m *rtl.Module) []PortShape {
	var out []PortShape
	for _, p := range m.Ports {
		n := m.Net(p.Net)
		out = append(out, PortShape{plain(ID(n.Name)), n.Width, p.Dir})
	}
	return out
}

func outputs(m *rtl.Module) int {
	n := 0
	for _, p := range m.Ports {
		if p.Dir == rtl.Out {
			n++
		}
	}
	return n
}

func equivTop(d *rtl.Design) (string, error) {
	m := d.Module(d.Top)
	if m == nil {
		return "", errors.New("no top module")
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.InOut {
			return "", fmt.Errorf("port %s is inout: compare a design "+
				"without tri-state ports", m.Net(p.Net).Name)
		}
	}
	return TopID(d), nil
}

// twoClockMemory reports whether a memory is written with more than one
// clock, which no set of registers is.
func twoClockMemory(m *rtl.Module) bool {
	for i := range m.Cells {
		x := m.Cells[i].Mem
		if x != nil && slices.ContainsFunc(x.Writes,
			func(w rtl.WritePort) bool {
				return !w.Clock.Same(x.Writes[0].Clock)
			}) {
			return true
		}
	}
	return false
}

// noClock is what oneClock returns for a module without state.
const noClock = "-"

// oneClock returns the netlist name of the input at one edge of which
// all state of a flat module changes, or "" if there is no such input.
func oneClock(m *rtl.Module) string {
	r := rtl.NewResolver(m)
	var clock rtl.Sig
	var neg, seen bool
	ok := true
	add := func(s rtl.Sig, n bool) {
		if len(s) == 0 {
			return
		}
		s = r.Sig(s)
		if !seen {
			clock, neg, seen = s, n, true
			b := s.Bits()[0]
			ok = ok && b.Net != 0 && slices.ContainsFunc(m.Ports,
				func(p rtl.Port) bool {
					return p.Net == b.Net && p.Dir == rtl.In
				})
		}
		ok = ok && neg == n && clock.Same(s)
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind == rtl.Latch {
			return ""
		}
		if c.Reg != nil {
			add(c.Reg.Clock, c.Reg.ClockNeg)
		}
		if c.Mem == nil {
			continue
		}
		for k := range c.Mem.Reads {
			add(c.Mem.Reads[k].Clock, c.Mem.Reads[k].ClockNeg)
		}
		for k := range c.Mem.Writes {
			add(c.Mem.Writes[k].Clock, c.Mem.Writes[k].ClockNeg)
		}
	}
	switch {
	case !ok:
		return ""
	case !seen:
		return noClock
	}
	return plain(ID(m.Net(clock.Bits()[0].Net).Name))
}

// equivMiter returns the module that has both netlists and one
// assertion per output: no bit differs that is not x in gold.
func equivMiter(d *rtl.Design, m *rtl.Module, cuts []Cut) (
	[]byte, error,
) {
	ports, err := miterPorts(d, m)
	if err != nil {
		return nil, err
	}
	for _, c := range cuts {
		ports = append(ports, miterPort{`\` + c.Name, c, miterSame, nil})
	}
	return miterOf(ports)
}

// A miterRole says what a miter does with a port of both netlists.
type miterRole uint8

const (
	miterIn     miterRole = iota // the same value for both
	miterSame                    // asserts that gate refines gold
	miterAssume                  // assumes it, and gives it back to gold
)

type miterPort struct {
	id string
	Cut
	role miterRole
	typ  *rtl.Type
}

func miterPorts(d *rtl.Design, m *rtl.Module) ([]miterPort, error) {
	var ports []miterPort
	for _, p := range m.Ports {
		x := m.Net(p.Net)
		id := ID(x.Name)
		if id[0] != '\\' {
			return nil, fmt.Errorf("port %s has no public name", x.Name)
		}
		role := miterSame
		if p.Dir == rtl.In {
			role = miterIn
		}
		ports = append(ports, miterPort{id, Cut{id[1:], x.Width}, role,
			d.Type(x.Type)})
	}
	return ports, nil
}

func miterOf(ports []miterPort) ([]byte, error) {
	out := &Module{ID: `\miter`, Wires: make([]Wire, 1)}
	wire := func(id string, w, port int) rtl.Sig {
		out.Wires = append(out.Wires, Wire{
			ID: id, Width: w, Port: port, Dir: rtl.In,
		})
		return rtl.Sig{{
			Net: rtl.NetID(len(out.Wires) - 1), Width: w,
		}}
	}
	conn := func(id string, s rtl.Sig) PortConn {
		return PortConn{ID: id, Sig: s}
	}
	gold := Cell{ID: `\u_gold`, Type: `\gold`}
	gate := Cell{ID: `\u_gate`, Type: `\gate`}
	cells, n := []Cell{}, 0
	op := func(name, typ string, signed bool, w int,
		in ...rtl.Sig,
	) rtl.Sig {
		c := Cell{ID: typ + "$" + name, Type: typ}
		y := wire(c.ID+"_y", w, 0)
		for i, s := range in {
			port := string(rune('A' + i))
			c.Params = append(c.Params,
				Prop{`\` + port + "_SIGNED", flag(signed)},
				Prop{`\` + port + "_WIDTH", num(s.Width())})
			c.Ports = append(c.Ports, conn(`\`+port, s))
		}
		c.Params = append(c.Params, Prop{`\Y_WIDTH`, num(w)})
		c.Ports = append(c.Ports, conn(`\Y`, y))
		cells = append(cells, c)
		return y
	}
	for _, x := range ports {
		id := x.id
		if x.role == miterIn {
			n++
			s := wire(id, x.Width, n)
			gold.Ports = append(gold.Ports, conn(id, s))
			gate.Ports = append(gate.Ports, conn(id, s))
			if ok := inType(op, id[1:], s, x.typ); ok != nil {
				cells = append(cells, Cell{
					ID: `\type.` + id[1:], Type: "$assume",
					Ports: []PortConn{
						conn(`\A`, ok), conn(`\EN`, rtl.C("1")),
					},
				})
			}
			continue
		}
		name := id[1:]
		v := wire("$gold$"+name, x.Width, 0)
		u := wire("$unknown$"+name, x.Width, 0)
		g := wire("$gate$"+name, x.Width, 0)
		gold.Ports = append(gold.Ports, conn(id+"_d", v),
			conn(id+"_x", u))
		gate.Ports = append(gate.Ports, conn(id, g))
		check := Cell{ID: `\same.` + name, Type: "$assert"}
		if x.role == miterAssume {
			check.Type = "$assume"
			// The state is what gate has: see Step.
			state := strings.TrimSuffix(id, nowPort) + statePort
			gold.Ports = append(gold.Ports, conn(state, g))
			n++
			gate.Ports = append(gate.Ports,
				conn(state, wire(state, x.Width, n)))
		}
		differ := op(name, "$and", false, x.Width,
			op(name, "$xor", false, x.Width, v, g),
			op(name, "$not", false, x.Width, u))
		check.Ports = []PortConn{
			conn(`\A`, op(name, "$logic_not", false, 1, differ)),
			conn(`\EN`, rtl.C("1")),
		}
		cells = append(cells, check)
	}
	if !slices.ContainsFunc(cells, func(c Cell) bool {
		return c.Type == "$assert"
	}) {
		return nil, errors.New("the design has no outputs")
	}
	out.Cells = append([]Cell{gold, gate}, cells...)
	return (&Netlist{Modules: []*Module{out}}).RTLIL(), nil
}

// inType returns the bit that says that an input has a value of its
// type, or nil if every code is one. Outside of it the tools may differ.
func inType(op func(name, typ string, signed bool, w int, in ...rtl.Sig,
) rtl.Sig, name string, s rtl.Sig, t *rtl.Type) rtl.Sig {
	w := s.Width()
	switch {
	case t == nil || t.Width != w || w > 63:
	case t.Kind == rtl.IntType:
		neg := t.Low < 0
		low, high := int64(0), int64(1)<<w-1
		if neg {
			low, high = -(int64(1) << (w - 1)), int64(1)<<(w-1)-1
		}
		if t.Low <= low && t.High >= high {
			return nil
		}
		return op(name, "$and", false, 1,
			op(name, "$ge", neg, 1, s, rtl.C(rtl.Int(w, t.Low))),
			op(name, "$le", neg, 1, s, rtl.C(rtl.Int(w, t.High))))
	case t.Kind == rtl.EnumType && uint64(len(t.Literals)) < 1<<w:
		var hits rtl.Sig
		for i, l := range t.Literals {
			hits = append(hits, op(name+"$"+strconv.Itoa(i), "$eq", false,
				1, s, rtl.C(l.Code))...)
		}
		return op(name, "$reduce_or", false, 1, hits)
	}
	return nil
}

// EQY returns the same check for EQY, which cuts the design into parts
// at the signals both sides have. Its rules come from the design: a
// state machine's register is not matched, as the other tool may encode
// it in another way, and an output that is also read inside stays in one
// part with what drives it.
//
// It has not been run: EQY is not among the tools this project has. The
// rules are those measured in #94.
func EQY(d *rtl.Design, e Equiv) ([]byte, error) {
	top, err := equivTop(d)
	if err != nil {
		return nil, err
	}
	flat, err := rtl.Flatten(d, d.Top, flattenLimit)
	if err != nil {
		return nil, err
	}
	m := flat.Module(flat.Top)
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("# From gohard. EQY has never run on it; see docs/export.md.")
	for _, s := range []struct {
		name string
		EquivSide
	}{{"gold", e.Gold}, {"gate", e.Gate}} {
		id := s.Top
		if id == "" {
			id = top
		}
		p("[%s]", s.name)
		for _, c := range s.Read {
			p("%s", c)
		}
		p("hierarchy -check -top %s", id)
		for _, c := range PortChecks(id, topPorts(m)) {
			p("%s", c)
		}
		p("prep -flatten -top %s\nmemory_map", id)
		if s.name == "gate" && id != top {
			p("rename %s %s", id, top)
		}
		p("")
	}
	name := strings.TrimPrefix(top, `\`)
	if states := fsmNets(m); len(states) > 0 {
		p("[match %s]", name)
		for _, n := range states {
			p("gold-nomatch %s\ngate-nomatch %s", n, n)
		}
		p("")
	}
	if outs := outputsRead(m); len(outs) > 0 {
		p("[collect %s]", name)
		for _, n := range outs {
			p("bind %s", n)
		}
		p("")
	}
	p("[strategy sat]\nuse sat\ndepth 5\n")
	p("[strategy pdr]\nuse sby\nengine abc pdr")
	return b.Bytes(), nil
}

// fsmNets returns the Yosys names, without the backslash, of the
// registers that a note calls state machines.
func fsmNets(m *rtl.Module) []string {
	var out []string
	for _, n := range slices.Sorted(maps.Keys(stateNets(m))) {
		out = append(out, plain(ID(n)))
	}
	slices.Sort(out)
	return out
}

// stateNets returns the names of the nets that hold a state machine: the
// subject of its note, or the record or array it is a part of.
func stateNets(m *rtl.Module) map[string]bool {
	out := map[string]bool{}
	for _, n := range m.Notes {
		if n.Kind != "fsm" {
			continue
		}
		s := n.Subject
		for m.FindNet(s) == 0 {
			i := strings.LastIndexAny(s, ".(")
			if i <= 0 {
				s = ""
				break
			}
			s = s[:i]
		}
		if s != "" {
			out[s] = true
		}
	}
	return out
}

// outputsRead returns the names of the outputs that something in m
// reads.
func outputsRead(m *rtl.Module) []string {
	r := rtl.NewResolver(m)
	read := map[rtl.NetID]bool{}
	add := func(s rtl.Sig) {
		for _, x := range s {
			read[x.Net] = true
		}
	}
	for i := range m.Cells {
		m.Cells[i].Inputs(func(_ string, s *rtl.Sig) {
			add(*s)
			add(r.Sig(*s))
		})
	}
	var out []string
	for _, p := range m.Ports {
		drives := func(x rtl.Chunk) bool { return read[x.Net] }
		if p.Dir == rtl.Out && (read[p.Net] ||
			slices.ContainsFunc(r.Sig(m.Sig(p.Net)), drives)) {
			out = append(out, plain(ID(m.Net(p.Net).Name)))
		}
	}
	slices.Sort(out)
	return out
}
