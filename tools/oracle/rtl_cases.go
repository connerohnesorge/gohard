package main

import (
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// rtlCase is a small design and the seed of its inputs.
type rtlCase struct {
	name string
	d    *rtl.Design
	seed uint64
	// noVerilog says why simlib.v cannot show what the case does.
	noVerilog string
	// noBLIF says why the case has no BLIF.
	noBLIF string
	// undriven: some bits of a bus have no driver, which Yosys's check
	// reports.
	undriven bool
}

// rtlSteps is the number of instants of every run.
const rtlSteps = 150

// rtlGroups are the targets of the rtl section, each with its cases.
var rtlGroups = []struct {
	name  string
	cases func() []rtlCase
}{
	{"operators", rtlOperators},
	{"registers", rtlRegisters},
	{"latches", rtlLatches},
	{"clocks", rtlClocks},
	{"memories", rtlMemories},
	{"tristate", rtlTristate},
	{"random", rtlRandom},
}

func rtlOperators() []rtlCase {
	var out []rtlCase
	for _, k := range rtl.Kinds() {
		if !k.Comb() {
			continue
		}
		for seed := range uint64(12) {
			out = append(out, rtlCase{
				name: fmt.Sprintf("%s.%d", k, seed),
				d:    rtltest.Single(seed, k), seed: seed,
			})
		}
	}
	return settling(out)
}

// rtlTop starts a design with one module.
func rtlTop() (*rtl.Design, *rtl.Builder, func(string, int) rtl.Sig) {
	m := rtl.NewModule("top")
	m.Entity = "top"
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	return d, b, func(name string, w int) rtl.Sig {
		return m.Sig(b.Port(name, rtl.In, w))
	}
}

// rtlRegister is a register or latch q with its inputs as ports.
func rtlRegister(seed uint64, latch bool, w int, r rtl.Reg,
	enable, init bool) *rtl.Design {
	d, b, in := rtlTop()
	x := rtltest.NewRand(seed)
	if !latch {
		r.Clock = in("clk", 1)
	}
	r.D = in("d", w)
	if enable {
		r.En = in("en", 1)
	}
	if r.Reset != rtl.ResetNone {
		r.Rst = in("rst", 1)
	}
	switch r.Reset {
	case rtl.ResetAsync, rtl.ResetSync:
		r.Value = x.Const(w, "01")
	case rtl.ResetLoad:
		r.Load = in("load", w)
	}
	if init {
		r.Init, r.InitFrom = x.Const(w, "01"), rtl.InitDecl
	}
	q := b.Port("q", rtl.Out, w)
	if latch {
		b.Latch(q, r)
	} else {
		b.Dff(q, r)
	}
	return d
}

func word(b bool, s string) string {
	if b {
		return s
	}
	return ""
}

var rtlResets = []struct {
	name string
	kind rtl.ResetKind
	gate bool
}{
	{"plain", rtl.ResetNone, false}, {"arst", rtl.ResetAsync, false},
	{"srst", rtl.ResetSync, false}, {"gated", rtl.ResetSync, true},
	{"load", rtl.ResetLoad, false},
}

func rtlRegisters() []rtlCase {
	var out []rtlCase
	for i := range 5 * 32 {
		reset := rtlResets[i/32]
		neg, en, low := i&1 != 0, i&2 != 0, i&4 != 0
		init, wide := i&8 != 0, i&16 != 0
		if low && reset.kind == rtl.ResetNone || reset.gate && !en {
			continue
		}
		w := 1
		if wide {
			w = 5
		}
		c := rtlCase{
			name: reset.name + word(low, "n") + word(en, ".en") +
				word(neg, ".neg") + word(init, ".init") +
				word(wide, ".wide"),
			seed: uint64(i),
			d: rtlRegister(uint64(i), false, w, rtl.Reg{
				ClockNeg: neg, Reset: reset.kind, RstLow: low,
				EnGatesReset: reset.gate,
			}, en, init),
		}
		out = append(out, c)
	}
	return out
}

func rtlLatches() []rtlCase {
	var out []rtlCase
	for i := range 2 * 8 {
		reset := rtlResets[i/8]
		low, init, wide := i&1 != 0, i&2 != 0, i&4 != 0
		if low && reset.kind == rtl.ResetNone {
			continue
		}
		w := 1
		if wide {
			w = 5
		}
		out = append(out, rtlCase{
			name: reset.name + word(low, "n") + word(init, ".init") +
				word(wide, ".wide"),
			seed: uint64(i),
			d: rtlRegister(uint64(i), true, w, rtl.Reg{
				Reset: reset.kind, RstLow: low,
			}, true, init),
		})
	}
	return out
}

// rtlClocks are registers on clocks that logic or a register makes, and
// on two clocks. Their order against each other is a race in Verilog.
func rtlClocks() []rtlCase {
	var out []rtlCase
	add := func(name string, f func(b *rtl.Builder,
		in func(string, int) rtl.Sig, clk, d rtl.Sig, q rtl.NetID)) {
		for seed := range uint64(2) {
			d, b, in := rtlTop()
			f(b, in, in("clk", 1), in("d", 3), b.Port("q", rtl.Out, 3))
			c := rtlCase{
				name: fmt.Sprintf("%s.%d", name, seed), d: d, seed: seed,
				noVerilog: "derived clocks race in Verilog",
			}
			out = append(out, c)
		}
	}
	dff := func(b *rtl.Builder, q rtl.NetID, r rtl.Reg) {
		r.Init = rtl.Fill(r.D.Width(), rtl.Zero)
		r.InitFrom = rtl.InitDecl
		b.Dff(q, r)
	}
	add("gated", func(b *rtl.Builder, in func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		dff(b, q, rtl.Reg{Clock: b.And(clk, in("en", 1)), D: d})
	})
	add("latch_gate", func(b *rtl.Builder, in func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		en := b.Net("en_q", 1)
		b.Latch(en, rtl.Reg{D: in("en", 1), En: b.Not(clk)})
		dff(b, q, rtl.Reg{Clock: b.And(clk, b.M.Sig(en)), D: d})
	})
	add("divided", func(b *rtl.Builder, _ func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		half, s := b.Net("half", 1), b.Net("s", 3)
		dff(b, half, rtl.Reg{Clock: clk, D: b.Not(b.M.Sig(half))})
		dff(b, s, rtl.Reg{Clock: clk, D: d})
		dff(b, q, rtl.Reg{Clock: b.M.Sig(half), D: b.M.Sig(s)})
	})
	add("both_edges", func(b *rtl.Builder, _ func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		s := b.Net("s", 3)
		dff(b, s, rtl.Reg{Clock: clk, D: d})
		dff(b, q, rtl.Reg{Clock: clk, ClockNeg: true, D: b.M.Sig(s)})
	})
	add("two", func(b *rtl.Builder, in func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		s := b.Net("s", 3)
		dff(b, s, rtl.Reg{Clock: clk, D: d})
		dff(b, q, rtl.Reg{Clock: in("clk2", 1), D: b.M.Sig(s)})
	})
	add("copy", func(b *rtl.Builder, _ func(string, int) rtl.Sig,
		clk, d rtl.Sig, q rtl.NetID) {
		s, c := b.Net("s", 3), b.Net("clk_copy", 1)
		b.Assign(c, clk)
		dff(b, s, rtl.Reg{Clock: clk, D: d})
		dff(b, q, rtl.Reg{Clock: b.M.Sig(c), D: b.M.Sig(s)})
	})
	return out
}

// rtlMemories goes through the shapes of a memory: one or two write
// ports on one or two clocks, and read ports without a clock, or with
// each collision rule, enable, reset and power-up value.
func rtlMemories() []rtlCase {
	var out []rtlCase
	collide := []rtl.Collision{rtl.ReadOld, rtl.ReadNew, rtl.ReadX}
	for i := range 192 {
		var (
			writes = i & 3 // 3: two ports, the second on clk2
			async  = i>>2&3 == 3
			rule   = collide[i>>2&3%3]
			en     = i>>4&1 != 0
			rst    = i>>5&1 != 0
			neg    = i>>6&1 != 0
		)
		if async && (en || rst || neg) || neg && en != rst {
			continue
		}
		x := rtltest.NewRand(uint64(i))
		d, b, in := rtlTop()
		clk := in("clk", 1)
		depth := []int{1, 2, 3, 5, 8}[x.Intn(5)]
		w := 1 + x.Intn(4)
		addr := rtl.IntWidth(0, int64(depth-1))
		m := rtl.Memory{Depth: depth, Width: w}
		clk2 := clk
		if writes == 3 {
			clk2 = in("clk2", 1)
		}
		for k := range min(writes, 2) {
			n := string(rune('0' + k))
			p := rtl.WritePort{
				Addr: in("wa"+n, addr), Data: in("wd"+n, w), Clock: clk,
				ClockNeg: neg,
			}
			if k == 1 {
				p.Clock = clk2
			}
			if x.Bool(2) {
				p.En = in("we"+n, w)
			} else {
				p.En = rtl.Repeat(in("we"+n, 1), w)
			}
			m.Writes = append(m.Writes, p)
		}
		for a := range depth {
			if writes == 0 || x.Bool(2) {
				m.Init = append(m.Init, rtl.Word{
					Addr: a, Data: x.Const(w, "01"),
				})
				m.InitFrom = rtl.InitDecl
			}
		}
		p := rtl.ReadPort{Addr: in("ra", addr), Data: b.Port("q", rtl.Out, w)}
		if !async {
			p.Clock, p.ClockNeg = clk, neg
			if en {
				p.En = in("re", 1)
			}
			if rst {
				p.Rst, p.Value = in("rst", 1), x.Const(w, "01")
			}
			if x.Bool(2) {
				p.Init = x.Const(w, "01")
			}
			for k := range m.Writes {
				c := rule
				if c == rtl.ReadNew && k == 1 && writes == 3 {
					c = rtl.ReadOld // no format has it across clocks
				}
				p.Collide = append(p.Collide, c)
			}
		}
		m.Reads = append(m.Reads, p)
		if x.Bool(2) {
			m.Reads = append(m.Reads, rtl.ReadPort{
				Addr: in("rb", addr), Data: b.Port("qb", rtl.Out, w),
			})
		}
		b.Memory("mem", m)
		c := rtlCase{
			name: fmt.Sprintf("w%d.%s%s%s%s", writes,
				[]string{"old", "new", "x", "async"}[i>>2&3],
				word(en, ".en"), word(rst, ".rst"), word(neg, ".neg")),
			d: d, seed: uint64(i),
		}
		if i>>7 != 0 {
			c.name += ".b" // the same shape, other sizes
		}
		if writes == 3 {
			c.noBLIF = "words with two clocks"
		}
		out = append(out, busy(c))
	}
	return out
}

// busy gives c inputs with which its outputs are known at times: a
// memory without power-up values has to be written first.
func busy(c rtlCase) rtlCase {
	for range 20 {
		if r, err := runRTL(c, c.d, false); err == nil {
			if n, _ := compareRTL(r, r.res, false); n.bits > 40 {
				break
			}
		}
		c.seed += 1000
	}
	return c
}

// settling leaves out designs with registers that clock or reset each
// other in a loop, and those of which the reference knows nothing.
func settling(cases []rtlCase) []rtlCase {
	return slices.DeleteFunc(cases, func(c rtlCase) bool {
		r, err := runRTL(c, c.d, false)
		if err != nil {
			return errors.Is(err, cycle.ErrUnsettled)
		}
		n, _ := compareRTL(r, r.res, false)
		return n.bits == 0
	})
}

// resetFromPort drives every asynchronous reset from the port rst, takes
// load values from in0, and reports whether there are any. Instances
// get the clk, rst and in0 of their parent. Latches are open while clk
// is 1. Without that a random design may have a reset that depends on
// its own register, which oscillates for ever in a simulator without x,
// or a latch whose data changes in the instant it closes, where
// simulators differ.
func resetFromPort(d *rtl.Design) (loads bool) {
	fit := func(s rtl.Sig, w int) rtl.Sig {
		return rtl.Repeat(s, (w+s.Width()-1)/s.Width()).Slice(0, w)
	}
	for _, m := range d.Modules {
		for i := range m.Cells {
			if n := m.Cells[i].Inst; n != nil {
				for k, c := range n.Conns {
					switch c.Port {
					case "clk", "rst", "in0":
						n.Conns[k].Sig = fit(m.Sig(m.FindNet(c.Port)),
							c.Sig.Width())
					}
				}
			}
			r := m.Cells[i].Reg
			if m.Cells[i].Kind == rtl.Latch {
				r.En = m.Sig(m.FindNet("clk"))
			}
			if r != nil && (r.Reset == rtl.ResetAsync ||
				r.Reset == rtl.ResetLoad) {
				r.Rst = m.Sig(m.FindNet("rst"))
			}
			if r != nil && r.Reset == rtl.ResetLoad {
				r.Load = fit(m.Sig(m.FindNet("in0")), r.D.Width())
				loads = true
			}
		}
	}
	return loads
}

// noLoads turns asynchronous loads into asynchronous resets.
func noLoads(d *rtl.Design) {
	for _, m := range d.Modules {
		for i := range m.Cells {
			r := m.Cells[i].Reg
			if r != nil && r.Reset == rtl.ResetLoad {
				r.Reset, r.Load = rtl.ResetAsync, nil
				r.Value = rtl.Fill(r.D.Width(), rtl.One)
			}
		}
	}
}

// verilogRace says why a random design has no Verilog route.
func verilogRace(latches, loads bool) string {
	switch {
	case latches:
		return "a register reads a latch that opens at its edge"
	case loads:
		return "simlib loads only at the edge of the reset"
	}
	return ""
}

func rtlTristate() []rtlCase {
	var out []rtlCase
	for i := range 6 {
		x := rtltest.NewRand(uint64(i))
		d, b, in := rtlTop()
		w := 1 + 3*(i&1)
		bus := b.Net("bus", w)
		b.M.Nets[bus].Tri = true
		for k := range 1 + i/2 {
			n := string(rune('0' + k))
			b.Tribuf(b.M.Sig(bus), in("a"+n, w), in("en"+n, 1))
		}
		b.Assign(b.Port("y", rtl.Out, w), b.M.Sig(bus))
		out = append(out, rtlCase{
			name: fmt.Sprintf("drivers%d.%d", 1+i/2, w), d: d,
			seed: x.Uint64(),
		})
	}
	for seed := range uint64(20) {
		d := rtltest.Random(seed, rtltest.Config{
			Mems: true, Latches: seed%2 == 0, Tri: true, Defined: true,
		})
		rtltest.OneWriteClock(d)
		if seed%4 != 0 {
			noLoads(d)
		}
		c := rtlCase{
			name: fmt.Sprintf("random.%d", seed), d: d, seed: seed,
			undriven: true,
		}
		c.noVerilog = verilogRace(seed%2 == 0, resetFromPort(d))
		out = append(out, c)
	}
	return settling(out)
}

func rtlRandom() []rtlCase {
	var out []rtlCase
	for seed := range uint64(120) {
		c := rtltest.Config{
			Hier: seed%3 != 0, Mems: true, Latches: seed%2 == 0,
			Defined: seed%5 != 0,
		}
		d := rtltest.Random(seed, c)
		rtltest.OneWriteClock(d)
		if seed%4 != 1 {
			noLoads(d)
		}
		loads := resetFromPort(d)
		x := rtlCase{name: fmt.Sprintf("random.%d", seed), d: d, seed: seed}
		x.noVerilog = verilogRace(c.Latches, loads)
		out = append(out, x)
	}
	return settling(out)
}

// rtlRun is what the reference does: the values of the inputs and
// outputs of the top module at each step.
type rtlRun struct {
	in, out  []rtl.Net
	ins, res [][]rtl.Const // by step and port
	start    *cycle.Machine
}

// runRTL runs c on inputs of 0 and 1. A step changes either clocks or
// other inputs. If there are only synchronous registers, both may change at
// once: that is the case in which every register must see the old data.
// A load value stays while the reset that loads it may be on.
// If single, one step changes only one clock.
func runRTL(c rtlCase, d *rtl.Design, single bool) (*rtlRun, error) {
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		return nil, err
	}
	m := p.New()
	top := d.Module(d.Top)
	r := &rtlRun{}
	for _, x := range top.Ports {
		switch n := *top.Net(x.Net); x.Dir {
		case rtl.In:
			r.in = append(r.in, n)
		case rtl.Out:
			r.out = append(r.out, n)
		}
	}
	flat, async := p.Module(), false
	for i := range flat.Cells {
		if g := flat.Cells[i].Reg; g != nil {
			async = async || flat.Cells[i].Kind == rtl.Latch ||
				g.Reset == rtl.ResetAsync ||
				g.Reset == rtl.ResetLoad
		}
	}
	rnd := rtltest.NewRand(c.seed + 1)
	last := make([]rtl.Const, len(r.in))
	for step := range rtlSteps {
		clocks := step > 0 && rnd.Bool(2) &&
			(step%3 != 0 || rtlLoads(flat) == 0)
		which := []string{"clk", "clk2"}[rnd.Intn(2)]
		for i, n := range r.in {
			clock := n.Name == "clk" || n.Name == "clk2"
			copied := n.Name == "clk_data" || n.Name == "clk2_data"
			switch {
			case step == 0:
				last[i] = rnd.Const(n.Width, "01")
			case clock:
				if clocks && !rnd.Bool(4) && (!single || n.Name == which) {
					last[i] = rnd.Const(1, "01")
				}
			case copied:
			case n.Name == "load" && step%3 != 0:
			case clocks && async:
			case !clocks || rnd.Bool(2):
				if n.Width > 1 || rnd.Bool(2) {
					last[i] = rnd.Const(n.Width, "01")
				}
			}
		}
		if step%3 == 0 {
			// The load value may change here, so the reset is off.
			for i, n := range r.in {
				if n.Name == "rst" && rtlLoads(flat) != 0 {
					last[i] = rtl.Const("01"[2-rtlLoads(flat):][:1])
				}
			}
		}
		for i, n := range r.in {
			for k, o := range r.in {
				if n.Name == o.Name+"_data" {
					last[i] = last[k]
				}
			}
			if !m.Set(p.Net(n.Name), last[i]) {
				return nil, fmt.Errorf("cannot set %s", n.Name)
			}
		}
		if err := m.Settle(); err != nil {
			return nil, err
		}
		if step == 0 {
			r.start = m.Clone()
		}
		var in, out []rtl.Const
		in = append(in, last...)
		for _, n := range r.out {
			out = append(out, m.Get(p.Net(n.Name)))
		}
		r.ins, r.res = append(r.ins, in), append(r.res, out)
	}
	return r, nil
}

// rtlLoads returns 0 if no register has a load, 1 if its reset is off
// at 1, and 2 if it is off at 0.
func rtlLoads(m *rtl.Module) int {
	for i := range m.Cells {
		if g := m.Cells[i].Reg; g != nil && g.Reset == rtl.ResetLoad {
			if g.RstLow {
				return 1
			}
			return 2
		}
	}
	return 0
}

// splitClocks returns c's design flat, with a second input clk_data for
// each clock input wherever its value is used as data. A Verilog
// simulation can then change that copy after the clock, as the IR does:
// with one net, what a register samples there is a race.
func splitClocks(d *rtl.Design) (*rtl.Design, error) {
	flat, err := rtl.Flatten(d, d.Top, 1<<20)
	if err != nil {
		return nil, err
	}
	m := flat.Module(flat.Top)
	r := rtl.NewResolver(m)
	b := rtl.NewBuilder(flat, m)
	twin := map[rtl.NetID]rtl.NetID{}
	for _, p := range m.Ports {
		n := m.Net(p.Net)
		if p.Dir == rtl.In && (n.Name == "clk" || n.Name == "clk2") {
			twin[p.Net] = b.Port(n.Name+"_data", rtl.In, 1)
		}
	}
	data := func(s *rtl.Sig) {
		bits := s.Bits()
		for i, x := range bits {
			if t := twin[x.Net]; t != 0 {
				bits[i].Net = t
			}
		}
		*s = rtl.FromBits(bits)
	}
	clocks := map[*rtl.Sig]bool{}
	clock := func(s *rtl.Sig) {
		if len(*s) > 0 {
			*s = r.Sig(*s)
			clocks[s] = true
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg != nil {
			clock(&c.Reg.Clock)
			if c.Kind == rtl.Latch {
				clock(&c.Reg.En) // it closes before registers change
			}
		}
		if c.Mem != nil {
			for k := range c.Mem.Reads {
				clock(&c.Mem.Reads[k].Clock)
			}
			for k := range c.Mem.Writes {
				clock(&c.Mem.Writes[k].Clock)
			}
		}
		c.Inputs(func(_ string, s *rtl.Sig) {
			if !clocks[s] {
				data(s)
			}
		})
	}
	for i := range m.Nets {
		if len(m.Nets[i].Assign) > 0 {
			data(&m.Nets[i].Assign)
		}
	}
	return flat, rtl.Validate(flat)
}
