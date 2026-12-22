package techmap

import (
	"errors"
	"math/bits"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

// A Device is a part the mapper knows.
type Device uint8

// The devices of decision #71.
const (
	UP5K Device = iota // iCE40UP5K-SG48
	HX1K               // iCE40HX1K-TQ144
	HX8K               // iCE40HX8K
)

func (d Device) String() string {
	switch d {
	case HX1K:
		return "hx1k"
	case HX8K:
		return "hx8k"
	}
	return "up5k"
}

// timed is the name of the device whose delays d has. The database has
// the same for both HX parts, but for the pads, which are no part of
// the estimate.
func (d Device) timed() string {
	if d == HX8K {
		return HX1K.String()
	}
	return d.String()
}

// registers is how many registers the device has, one per logic cell.
func (d Device) registers() int {
	switch d {
	case HX1K:
		return 1280
	case HX8K:
		return 7680
	}
	return 5280
}

// A Timing is an estimate of the longest path of a mapped design between
// two clock edges, before placement. The delays of the cells are those
// of the device database. What the wires take is only known after
// routing: Wire is a guess from the number of loads, and Routed is
// always false. Every path gets a whole period, also one between the
// two edges of a clock or between two clocks. A path ends at a latch,
// and none starts there.
type Timing struct {
	// Depth is the largest number of LUTs on a path, those of a carry
	// chain not counted.
	Depth int
	// Period is the time of the longest path in picoseconds, 0 if no
	// path starts and ends at a clock.
	Period int
	// Wire is the part of Period that is guessed.
	Wire   int
	Routed bool
	// Path is the longest path from its start to its end.
	Path []Step
	// Ends has the arrival at every input of a clocked cell.
	Ends []End
}

// MHz returns the highest clock frequency, 0 if nothing limits it.
func (t *Timing) MHz() float64 {
	if t.Period == 0 {
		return 0
	}
	return 1e6 / float64(t.Period)
}

// A Step is one cell on a path.
type Step struct {
	Cell, Of string
	In, Out  string // the pins the path takes, "" at its ends
	Net      string // what the cell drives
	Scope    string
	Srcs     []rtl.Span
	Wire     int // guessed time to In
	Logic    int // time from In to Out, or the setup time
	At       int // time at Out
}

// An End is where a path arrives.
type End struct {
	Cell, Pin string
	At        int // with the setup time
	Depth     int
}

var errLoop = errors.New("a combinational loop in the netlist")

// wireModel guesses the time of a connection in picoseconds from the
// number of loads of the net, beyond the least that any connection
// takes.
type wireModel func(dev Device, loads int) int

// load is one input that a net reaches.
type load struct {
	cell int32
	conn int32
	bit  int32
}

type timer struct {
	m     *rtl.Module
	dev   Device
	res   *rtl.Resolver
	id    map[rtl.SigBit]int32
	bit   []rtl.SigBit
	drive []load // of each net; cell 0 if none
	loads []int32
	only  []load // the only load, if there is one
	at    []int32
	wire  []int32
	lev   []int32
	from  []load // the input the longest path takes
	guess wireModel
	packs map[int32]int32 // the LUT in the logic cell of a register
}

const idle = -1 << 30 // no path from a clock

// Estimate finds the longest path of a design of iCE40 primitives, from
// Map or any other source.
func Estimate(d *rtl.Design, dev Device) (*Timing, error) {
	return estimate(d, dev, fanoutWire)
}

func (t *timer) delay(cell, from, to string) int32 {
	v, _ := ice40.Delay(t.dev.timed(), cell, from, to)
	return int32(v)
}

func (t *timer) setup(cell, pin, clock string) int32 {
	v, _ := ice40.Setup(t.dev.timed(), cell, pin, clock)
	return int32(v)
}

func (t *timer) net(b rtl.SigBit) int32 {
	b = t.res.Bit(b)
	if b.Net == 0 {
		return 0
	}
	i, ok := t.id[b]
	if !ok {
		i = int32(len(t.bit))
		t.id[b], t.bit = i, append(t.bit, b)
		t.drive = append(t.drive, load{})
		t.only = append(t.only, load{})
		t.loads = append(t.loads, 0)
	}
	return i
}

func estimate(d *rtl.Design, dev Device, w wireModel) (*Timing, error) {
	t, err := newTimer(d, dev, w)
	if err != nil {
		return nil, err
	}
	if err := t.run(); err != nil {
		return nil, err
	}
	return t.ends(), nil
}

func newTimer(d *rtl.Design, dev Device, w wireModel) (*timer, error) {
	m := d.Module(d.Top)
	if m == nil {
		return nil, errors.New("no top module")
	}
	t := &timer{
		m: m, dev: dev, res: rtl.NewResolver(m), guess: w,
		id:  map[rtl.SigBit]int32{},
		bit: make([]rtl.SigBit, 1), drive: make([]load, 1),
		loads: make([]int32, 1), only: make([]load, 1),
	}
	for i := range m.Cells {
		n := m.Cells[i].Inst
		if n == nil {
			continue
		}
		for k, c := range n.Conns {
			for j, b := range c.Sig.Bits() {
				x := load{int32(i), int32(k), int32(j)}
				id := t.net(b)
				if id == 0 {
					continue
				}
				if c.Dir == rtl.Out {
					t.drive[id] = x
				} else {
					t.loads[id]++
					t.only[id] = x
				}
			}
		}
	}
	for _, p := range m.Ports {
		if p.Dir != rtl.In {
			for _, b := range m.Sig(p.Net).Bits() {
				if id := t.net(b); id != 0 {
					t.loads[id]++
					t.only[id] = load{}
				}
			}
		}
	}
	return t, nil
}

func isFF(of string) bool { return strings.HasPrefix(of, "SB_DFF") }

func (t *timer) inst(x load) *rtl.Instance {
	return t.m.Cells[x.cell].Inst
}

// packed reports whether the net goes from a LUT only to the data of a
// register, which then shares the logic cell of the LUT.
func (t *timer) packed(id int32) bool {
	x, y := t.drive[id], t.only[id]
	if t.loads[id] != 1 || x.cell == 0 || y.cell == 0 {
		return false
	}
	n := t.inst(y)
	return t.inst(x).Of == "SB_LUT4" && isFF(n.Of) &&
		n.Conns[y.conn].Port == "D"
}

// hop returns the time of a connection to an input and the part of it
// that is guessed.
func (t *timer) hop(id int32, to load) (ps, guess int32) {
	x := t.drive[id]
	n := t.inst(to)
	port := n.Conns[to.conn].Port
	if x.cell != 0 && t.inst(x).Of == "SB_CARRY" {
		mux := t.delay("ICE_CARRY_IN_MUX", "carryinitin", "carryinitout")
		switch {
		case n.Of == "SB_CARRY" && port == "CI":
			// One in eight crosses to the next tile.
			return mux / 8, 0
		case n.Of == "SB_LUT4" && port == "I3":
			return mux + t.delay("InMux", "I", "O"), 0
		}
	}
	mux := "InMux"
	if isFF(n.Of) {
		switch port {
		case "D":
			if t.packed(id) {
				return 0, 0
			}
		case "E":
			mux = "CEMux"
		default:
			mux = "SRMux"
		}
	}
	guess = t.delay("LocalMux", "I", "O") + t.delay(mux, "I", "O") +
		int32(t.guess(t.dev, int(t.loads[id])))
	return guess, guess
}

// arcs calls f for the inputs that the output x of a cell depends on
// without a clock, and returns the time from the clock to x if there is
// one, else -1.
func (t *timer) arcs(x load, f func(in load, ps int32)) int32 {
	if x.cell == 0 {
		return -1
	}
	n := t.inst(x)
	each := func(delay func(port string) int32) {
		for k, c := range n.Conns {
			if c.Dir != rtl.In {
				continue
			}
			ps := delay(c.Port)
			if ps < 0 {
				continue
			}
			for j := range c.Sig.Width() {
				f(load{x.cell, int32(k), int32(j)}, ps)
			}
		}
	}
	switch {
	case n.Of == "SB_LUT4" && t.latch(n):
	case n.Of == "SB_LUT4":
		each(func(p string) int32 {
			return t.delay("LogicCell40", "in"+p[1:], "lcout")
		})
	case n.Of == "SB_CARRY":
		each(func(p string) int32 {
			return t.delay("LogicCell40", map[string]string{
				"I0": "in1", "I1": "in2", "CI": "carryin",
			}[p], "carryout")
		})
	case isFF(n.Of):
		return t.delay("LogicCell40", "posedge:clk", "lcout")
	case strings.HasPrefix(n.Of, "SB_RAM40_4K"):
		return t.delay("SB_RAM40_4K", "posedge:RCLK", "RDATA")
	case n.Of == "SB_MAC16":
		flag := func(name string) bool {
			p, _ := n.Param(name)
			return p.Kind == rtl.ParamBits &&
				strings.ContainsRune(string(p.Bits), '1')
		}
		if s, _ := n.Param("TOPOUTPUT_SELECT"); s.Bits.Width() == 2 &&
			s.Bits.Slice(0, 1) == "1" && s.Bits != "11" ||
			flag("A_REG") || flag("PIPELINE_16x16_MULT_REG2") {
			return t.delay("SB_MAC16_MAC_U_16X16_BYPASS", "posedge:CLK",
				"O")
		}
		each(func(p string) int32 {
			if p != "A" && p != "B" {
				return -1
			}
			return t.delay("SB_MAC16_MUL_S_16X16_BYPASS", p, "O")
		})
	}
	return -1
}

// latch reports whether a LUT holds its own output.
func (t *timer) latch(n *rtl.Instance) bool {
	out := t.res.Sig(conn(n, "O"))
	return slices.ContainsFunc(n.Conns, func(c rtl.Conn) bool {
		return c.Dir == rtl.In && t.res.Sig(c.Sig).Same(out)
	})
}

// end returns the setup time at an input of a clocked cell.
func (t *timer) end(x load) (ps int32, ok bool) {
	n := t.inst(x)
	port := n.Conns[x.conn].Port
	switch {
	case isFF(n.Of):
		switch port {
		case "C":
			return 0, false
		case "D":
			return t.setup("LogicCell40", "in0", "posedge:clk"), true
		case "E":
			return t.setup("LogicCell40", "ce", "posedge:clk"), true
		}
		return t.setup("LogicCell40", "sr", "posedge:clk"), true
	case strings.HasPrefix(n.Of, "SB_RAM40_4K"):
		if strings.Contains(port, "CLK") && !strings.HasSuffix(port, "E") {
			return 0, false
		}
		if strings.HasPrefix(port, "R") {
			return t.setup("SB_RAM40_4K", port, "posedge:RCLK"), true
		}
		return t.setup("SB_RAM40_4K", port, "posedge:WCLK"), true
	case n.Of == "SB_MAC16":
		if port == "CLK" {
			return 0, false
		}
		if v, ok := ice40.Setup(t.dev.timed(),
			"SB_MAC16_MAC_U_16X16_BYPASS", port, "posedge:CLK"); ok {
			for _, c := range n.Conns {
				if c.Port == "CLK" {
					_, idle := c.Sig.Const()
					return int32(v), !idle
				}
			}
		}
	}
	return 0, false
}

// run finds the latest arrival at every net.
func (t *timer) run() error {
	n := len(t.bit)
	t.at, t.lev = make([]int32, n), make([]int32, n)
	t.wire, t.from = make([]int32, n), make([]load, n)
	state := make([]uint8, n)
	t.at[0] = idle
	state[0] = 2
	var stack []int32
	for root := range t.bit {
		stack = append(stack[:0], int32(root))
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			if state[i] == 2 {
				stack = stack[:len(stack)-1]
				continue
			}
			ready, loop := true, false
			at, lev, wire, from := int32(idle), int32(0), int32(0), load{}
			own := int32(0)
			if d := t.drive[i]; d.cell != 0 && t.inst(d).Of == "SB_LUT4" {
				own = 1
			}
			start := t.arcs(t.drive[i], func(in load, ps int32) {
				s := t.net(t.inst(in).Conns[in.conn].Sig.Bits()[in.bit])
				if state[s] != 2 {
					loop = loop || state[s] == 1
					ready = false
					stack = append(stack, s)
					return
				}
				lev = max(lev, t.lev[s])
				if t.at[s] == idle {
					return
				}
				h, g := t.hop(s, in)
				if x := t.at[s] + h + ps; x > at {
					at, wire, from = x, t.wire[s]+g, in
				}
			})
			if loop {
				return errLoop
			}
			state[i] = 1
			if !ready {
				continue
			}
			if start >= 0 {
				at = start
			}
			t.at[i], t.lev[i], t.wire[i] = at, lev+own, wire
			t.from[i] = from
			state[i] = 2
			stack = stack[:len(stack)-1]
		}
	}
	return nil
}

func (t *timer) ends() *Timing {
	out := &Timing{}
	var last load
	var lastNet int32
	for i := range t.m.Cells {
		n := t.m.Cells[i].Inst
		if n == nil {
			continue
		}
		for k, c := range n.Conns {
			if c.Dir != rtl.In {
				continue
			}
			for j, b := range c.Sig.Bits() {
				x := load{int32(i), int32(k), int32(j)}
				s, ok := t.end(x)
				id := t.net(b)
				if !ok || id == 0 {
					continue
				}
				out.Depth = max(out.Depth, int(t.lev[id]))
				if t.at[id] == idle {
					continue
				}
				h, g := t.hop(id, x)
				at := int(t.at[id] + h + s)
				if c.Port == "D" && isFF(n.Of) && t.packed(id) {
					// The setup time counts from the input of the LUT.
					at -= int(s)
				}
				pin := c.Port
				if c.Sig.Width() > 1 {
					pin = bitName(&rtl.Net{Name: pin, Width: 2}, j)
				}
				out.Ends = append(out.Ends, End{
					Cell: t.m.Cells[i].Name, Pin: pin, At: at,
					Depth: int(t.lev[id]),
				})
				if at > out.Period {
					out.Period, last, lastNet = at, x, id
					out.Wire = int(t.wire[id] + g)
				}
			}
		}
	}
	for _, p := range t.m.Ports {
		if p.Dir == rtl.Out {
			for _, b := range t.m.Sig(p.Net).Bits() {
				out.Depth = max(out.Depth, int(t.lev[t.net(b)]))
			}
		}
	}
	if last.cell != 0 {
		out.Path = t.path(last, lastNet, out.Period)
	}
	return out
}

func (t *timer) path(end load, id int32, period int) []Step {
	step := func(x load, out string) Step {
		c := &t.m.Cells[x.cell]
		return Step{
			Cell: c.Name, Of: c.Inst.Of, Scope: c.Scope, Srcs: c.Srcs,
			Out: out,
		}
	}
	last := step(end, "")
	last.In, last.At = t.inst(end).Conns[end.conn].Port, period
	h, _ := t.hop(id, end)
	last.Wire = int(h)
	last.Logic = period - int(t.at[id]) - last.Wire
	steps := []Step{last}
	for {
		d := t.drive[id]
		s := step(d, t.inst(d).Conns[d.conn].Port)
		b := t.bit[id]
		s.Net, s.At = bitName(&t.m.Nets[b.Net], b.Bit), int(t.at[id])
		in := t.from[id]
		if in.cell == 0 {
			s.Logic = s.At
			steps = append(steps, s)
			break
		}
		c := t.inst(in).Conns[in.conn]
		s.In = c.Port
		prev := t.net(c.Sig.Bits()[in.bit])
		h, _ := t.hop(prev, in)
		s.Wire = int(h)
		s.Logic = s.At - int(t.at[prev]) - s.Wire
		steps = append(steps, s)
		id = prev
	}
	slices.Reverse(steps)
	return steps
}

// fanoutWire adds one or more segments of the general routing for every
// doubling of the loads.
func fanoutWire(dev Device, loads int) int {
	seg, _ := ice40.Delay(dev.timed(), "Odrv4", "I", "O")
	return seg * bits.Len(uint(loads)) / 2
}

// usual returns the delays for the cover.
func (d Device) usual() delays {
	t := timer{dev: d}
	wire := t.delay("LocalMux", "I", "O") + t.delay("InMux", "I", "O") +
		int32(fanoutWire(d, 2))
	mux := t.delay("ICE_CARRY_IN_MUX", "carryinitin", "carryinitout")
	return delays{
		lut:     wire + t.delay("LogicCell40", "in2", "lcout"),
		carryIn: wire + t.delay("LogicCell40", "in1", "carryout"),
		carry: mux/8 +
			t.delay("LogicCell40", "carryin", "carryout"),
		carryOut: mux + t.delay("InMux", "I", "O") +
			t.delay("LogicCell40", "in3", "lcout"),
	}
}
