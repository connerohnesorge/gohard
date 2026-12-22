package techmap

import (
	"errors"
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
	ramSmall int  // bits per block of a memory that is not worth one
	romSmall int  // the same for all of a memory that is never written
	chain    int  // the shortest adder with SB_CARRY
	enables  int  // registers that must share an enable
	resets   int  // registers that must share a synchronous reset
	slack    int  // percent of delay to give for fewer LUTs
	cuts     int  // LUTs to choose from at each node
	fold     bool // no register gets a clock enable
	keep     bool // every register keeps its clock enable
}

var usualTune = tune{
	ramSmall: 64, romSmall: 1024, chain: 3, enables: 1, resets: 8,
	cuts: 20,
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
	if o.Limit <= 0 {
		o.Limit = usualLimit
	}
	if o.tune == (tune{}) {
		o.tune = usualTune
	}
	flat, err := rtl.Flatten(d, d.Top, o.Limit)
	if err != nil {
		return nil, nil, fmt.Errorf("map %s: %w", d.Top, err)
	}
	out, rep, err := mapFlat(flat, o)
	if err != nil {
		return nil, nil, fmt.Errorf("map %s: %w", d.Top, err)
	}
	return out, rep, nil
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

func mapFlat(d *rtl.Design, o Options) (*rtl.Design, *Report, error) {
	rep := &Report{Device: o.Device}
	lib := &library40{used: map[string]bool{}}
	m := d.Module(d.Top)
	own(m)
	if err := tristate(d, m, lib); err != nil {
		return nil, nil, err
	}
	d, err := memories(d, lib, rep, o.tune)
	if err != nil {
		return nil, nil, err
	}
	if o.DSP {
		if o.Device != UP5K {
			return nil, nil, errNoDSP
		}
		multipliers(d, lib)
	}
	best, err := try(d, o, lib, rep, nil)
	if err != nil {
		return nil, nil, err
	}
	if !o.tune.keep {
		if best, err = best.unfold(d, o, lib, rep); err != nil {
			return nil, nil, err
		}
	}
	return best.out, &best.rep, nil
}

// A trial is the netlist for one choice of registers without an enable.
type trial struct {
	out  *rtl.Design
	rep  Report
	fold map[regBit]bool
	late [][]regBit // registers with the latest enables, by enable
}

// try maps the logic and the registers of d, those of fold without a
// clock enable. rep has what is known of the rest.
func try(d *rtl.Design, o Options, lib *library40, rep *Report,
	fold map[regBit]bool,
) (*trial, error) {
	n, err := blast(d, o.Limit, o.tune.chain)
	if err != nil {
		return nil, err
	}
	t := &trial{rep: *rep, fold: fold}
	t.rep.Properties = n.props
	t.rep.InitLost = n.initLost()
	n.optimize(o.Rounds, o.tune, o.Device.usual(), fold)
	if n.err == nil && n.g.full() {
		n.err = errLimit
	}
	if n.err != nil {
		return nil, n.err
	}
	c := newCover(n.g, n.rootList(), o.Device.usual(), nil,
		max(o.tune.cuts, 9))
	c.solve(o.tune.slack, 4)
	t.late = n.late(c)
	t.out = emit(n, c, lib)
	return t, t.rep.measure(t.out)
}

// maxTrials bounds the netlists that unfold makes.
const maxTrials = 8

// unfold looks for a faster netlist among those where the registers
// with the latest enables choose between the new and the old value in
// the logic of their data. An enable is one more LUT behind the
// condition, and that LUT cannot be merged with the one for the data. It
// takes such a netlist only if the estimate is faster and it is no
// larger.
func (t *trial) unfold(d *rtl.Design, o Options, lib *library40,
	rep *Report,
) (*trial, error) {
	for left := maxTrials; ; {
		sets := t.late
		if len(sets) > 1 {
			// All of them first: one alone may not be the longest path.
			sets = append([][]regBit{slices.Concat(sets...)}, sets...)
		}
		better := false
		for _, set := range sets {
			if left--; left < 0 {
				return t, nil
			}
			fold := maps.Clone(t.fold)
			if fold == nil {
				fold = map[regBit]bool{}
			}
			for _, b := range set {
				fold[b] = true
			}
			x, err := try(d, o, lib, rep, fold)
			if errors.Is(err, errLimit) {
				return t, nil // t itself is within the limit
			}
			if err != nil {
				return nil, err
			}
			better = x.rep.Timing.Period < t.rep.Timing.Period &&
				x.rep.LUTs <= t.rep.LUTs &&
				x.rep.LogicCells <= t.rep.LogicCells
			if better {
				t = x
				break
			}
		}
		if !better {
			return t, nil
		}
	}
}

// optimize infers the controls of the registers and makes the logic
// small.
func (n *netlist) optimize(rounds int, t tune, d delays,
	fold map[regBit]bool,
) {
	n.tidy()
	n.enables(t.enables)
	n.tidy()
	n.resets(t.resets)
	n.legalize()
	n.fold(fold, t.fold)
	n.tidy()
	if rounds == 0 {
		rounds = 5
	}
	lib := &library{}
	for i := range rounds {
		if n.g.full() || n.err != nil {
			return
		}
		n.move(balance(n.g, n.rootList(), d))
		n.move(rewrite(n.g, n.rootList(), lib, d, false))
		n.move(rewrite(n.g, n.rootList(), lib, d, i%2 == 1))
	}
	n.move(balance(n.g, n.rootList(), d))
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
