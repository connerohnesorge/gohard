package techmap

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Options selects the part and the effort.
type Options struct {
	Device Device
	// DSP uses the SB_MAC16 blocks of the UP5K for multiplications; it
	// is an error for a device without them.
	DSP bool
	// Limit bounds the nets, cells and gates of the design; 0 is 1<<22.
	Limit int
	// Rounds is how often the logic is restructured, 0 for the usual
	// number.
	Rounds int

	tune tune
}

// A tune holds the thresholds that were found by measurement. Tests set
// others to reach code that small designs would not.
type tune struct {
	ramSmall int // bits per block of a memory that is not worth one
	romSmall int // the same for all of a memory that is never written
	chain    int // the shortest adder with SB_CARRY
	enables  int // registers that must share an enable
	resets   int // registers that must share a synchronous reset
	slack    int // percent of delay to give for fewer LUTs
}

var usualTune = tune{
	ramSmall: 64, romSmall: 1024, chain: 3, enables: 1, resets: 8,
}

// A Report says what the mapped netlist contains and how fast it may be.
type Report struct {
	Device   Device
	Memories []MemoryUse
	// Cells counts the primitives by name; LUTs, Carries, FFs, BRAMs
	// and DSPs are sums of it.
	Cells                           []CellCount
	LUTs, Carries, FFs, BRAMs, DSPs int
	// LogicCells is the least number of logic cells that the LUTs,
	// carries and registers fit in; clocks and controls that cannot
	// share a tile may cost more.
	LogicCells int
	// Unsourced counts the cells without a source location.
	Unsourced int
	Timing    *Timing
	// Properties counts the PSL directives left out of the netlist.
	Properties int
	// InitLost lists the latches that have an initial value. A LUT that
	// reads itself powers up as it likes.
	InitLost []InitLost
}

// An InitLost is a latch whose initial value is not in the netlist.
type InitLost struct {
	Name string
	Srcs []rtl.Span
}

// A CellCount is how often a primitive is used.
type CellCount struct {
	Name  string
	Count int
}

// A MemoryUse is what became of one memory.
type MemoryUse struct {
	Name         string
	Depth, Width int
	As           string // "registers" or the blocks
	Why          string // it is not in blocks, "" if it is
	Small        bool   // it would hardly fill a block
	Srcs         []rtl.Span
}

// A SourceError is an error with the place in the design it is about.
type SourceError struct {
	Srcs []rtl.Span
	Err  error
}

func (e *SourceError) Error() string { return e.Err.Error() }
func (e *SourceError) Unwrap() error { return e.Err }

const usualLimit = 1 << 22

// Map returns the top module of d as a flat netlist of iCE40 primitives
// for nextpnr, and what it is made of. Wherever d gives 0 or 1 the
// netlist gives the same (docs/semantics.md, Q6), but for the start of a
// latch (Report.InitLost) and a word read in the instant another clock
// writes it. It is a pure function of its arguments and leaves d alone; d
// must be valid.
func Map(d *rtl.Design, o Options) (*rtl.Design, *Report, error) {
	m := Start(d, o)
	for m.Step() {
	}
	return m.Result()
}

// A Mapping is a Map in steps, for a caller with other work to do in
// between.
type Mapping struct {
	top   string
	steps []func() error
	n     int
	out   *rtl.Design
	rep   *Report
	err   error
}

// Start prepares a mapping of d, which must not change until it is done.
func Start(d *rtl.Design, o Options) *Mapping {
	if o.Limit <= 0 {
		o.Limit = usualLimit
	}
	if o.tune == (tune{}) {
		o.tune = usualTune
	}
	m := &Mapping{top: d.Top}
	m.plan(d, o)
	return m
}

// Step does a part of the work and reports whether there is more. The
// parts of a processor core take up to some tens of milliseconds.
func (m *Mapping) Step() bool {
	if m.err != nil || m.n == len(m.steps) {
		return false
	}
	m.err = m.steps[m.n]()
	m.n++
	return m.err == nil && m.n < len(m.steps)
}

// Result returns what Map does, once Step has returned false.
func (m *Mapping) Result() (*rtl.Design, *Report, error) {
	if m.err != nil {
		return nil, nil, fmt.Errorf("map %s: %w", m.top, m.err)
	}
	return m.out, m.rep, nil
}

// own copies what the passes change in place.
func own(m *rtl.Module) {
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg != nil {
			r := *c.Reg
			c.Reg = &r
		}
		if c.Mem != nil {
			x := *c.Mem
			x.Reads, x.Writes = slices.Clone(x.Reads), slices.Clone(x.Writes)
			c.Mem = &x
		}
		if c.Inst != nil {
			n := *c.Inst
			n.Conns = slices.Clone(n.Conns)
			c.Inst = &n
		}
	}
}

func (m *Mapping) plan(d *rtl.Design, o Options) {
	lib := &library40{used: map[string]bool{}}
	usual := o.Device.usual()
	var n *netlist
	var c *cover
	rep := &Report{Device: o.Device}
	m.steps = []func() error{
		func() (err error) {
			d, err = rtl.Flatten(d, d.Top, o.Limit)
			return err
		},
		func() (err error) {
			top := d.Module(d.Top)
			own(top)
			if err = tristate(d, top, lib); err != nil {
				return err
			}
			if d, err = memories(d, lib, rep, o.tune); err != nil {
				return err
			}
			if o.DSP {
				if o.Device != UP5K {
					return errNoDSP
				}
				multipliers(d, lib)
			}
			return nil
		},
		func() (err error) {
			if n, err = blast(d, o.Limit, o.tune.chain); err != nil {
				return err
			}
			rep.Properties = n.props
			rep.InitLost = n.initLost()
			return nil
		},
		func() error { n.controls(o.tune); return nil },
	}
	rounds, forms := o.Rounds, &library{}
	if rounds == 0 {
		rounds = 5
	}
	// improve makes the logic small, a part of a round at a time.
	improve := func(f func() (*graph, []lit)) {
		m.steps = append(m.steps, func() error {
			if !n.g.full() && n.err == nil {
				n.move(f())
			}
			return nil
		})
	}
	for i := range rounds {
		improve(func() (*graph, []lit) {
			return balance(n.g, n.rootList(), usual)
		})
		for _, zero := range []bool{false, i%2 == 1} {
			improve(func() (*graph, []lit) {
				return rewrite(n.g, n.rootList(), forms, usual, zero)
			})
		}
	}
	improve(func() (*graph, []lit) {
		return balance(n.g, n.rootList(), usual)
	})
	m.steps = append(m.steps,
		func() error {
			if n.err == nil && n.g.full() {
				n.err = errLimit
			}
			if n.err != nil {
				return n.err
			}
			c = newCover(n.g, n.rootList(), usual, nil, 9)
			return nil
		},
		func() error { c.solve(o.tune.slack, 4); return nil },
		func() error { m.out = emit(n, c, lib); return nil },
		func() error { m.rep = rep; return rep.measure(m.out) },
	)
}

// controls infers the enables and resets of the registers.
func (n *netlist) controls(t tune) {
	n.tidy()
	n.enables(t.enables)
	n.tidy()
	n.resets(t.resets)
	n.legalize()
	n.tidy()
}

// measure fills in the counts and the timing of the netlist.
func (r *Report) measure(d *rtl.Design) error {
	m := d.Module(d.Top)
	n := map[string]int{}
	loads := map[rtl.SigBit]int{}
	lut := map[rtl.SigBit]bool{}
	res := rtl.NewResolver(m)
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Inst == nil {
			continue
		}
		n[c.Inst.Of]++
		if len(c.Srcs) == 0 {
			r.Unsourced++
		}
		for _, x := range c.Inst.Conns {
			for _, b := range x.Sig.Bits() {
				if x.Dir != rtl.Out {
					loads[res.Bit(b)]++
				} else if c.Inst.Of == "SB_LUT4" {
					lut[b] = true
				}
			}
		}
	}
	for _, p := range m.Ports {
		if p.Dir != rtl.In {
			for _, b := range m.Sig(p.Net).Bits() {
				loads[res.Bit(b)]++
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(n)) {
		k := n[name]
		r.Cells = append(r.Cells, CellCount{name, k})
		switch {
		case name == "SB_LUT4":
			r.LUTs = k
		case name == "SB_CARRY":
			r.Carries = k
		case name == "SB_MAC16":
			r.DSPs = k
		case isFF(name):
			r.FFs += k
		case strings.HasPrefix(name, "SB_RAM40_4K"):
			r.BRAMs += k
		}
	}
	r.LogicCells = r.LUTs + r.FFs + r.Carries
	beside := map[[3]rtl.SigBit]bool{}
	pins := func(c *rtl.Instance, names ...string) (k [3]rtl.SigBit) {
		for i, p := range names {
			k[i] = res.Bit(conn(c, p).Bits()[0])
		}
		return k
	}
	for i := range m.Cells {
		c := m.Cells[i].Inst
		switch {
		case c == nil:
		case isFF(c.Of):
			b := res.Bit(conn(c, "D").Bits()[0])
			if lut[b] && loads[b] == 1 {
				r.LogicCells--
			}
		case c.Of == "SB_LUT4":
			beside[pins(c, "I1", "I2", "I3")] = true
		}
	}
	for i := range m.Cells {
		if c := m.Cells[i].Inst; c != nil && c.Of == "SB_CARRY" {
			k := pins(c, "I0", "I1", "CI")
			if beside[k] {
				r.LogicCells--
				beside[k] = false
			}
		}
	}
	var err error
	r.Timing, err = Estimate(d, r.Device)
	return err
}
