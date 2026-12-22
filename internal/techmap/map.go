package techmap

import (
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Options selects the part and the effort.
type Options struct {
	Device Device
	// DSP uses the SB_MAC16 blocks of the UP5K for multiplications.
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
	// Properties counts the PSL directives left out of the netlist.
	Properties int
}

// A MemoryUse is what became of one memory.
type MemoryUse struct {
	Name         string
	Depth, Width int
	As           string // "registers" or the blocks
	Why          string // it is not in blocks, "" if it is
	Srcs         []rtl.Span
}

const usualLimit = 1 << 22

// Map returns the top module of d as a flat netlist of iCE40 primitives
// for nextpnr, and what it is made of. Wherever d gives 0 or 1 the
// netlist gives the same (docs/semantics.md, Q6). It is a pure function
// of its arguments and leaves d alone; d must be valid.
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
	n, err := blast(d, o.Limit, o.tune.chain)
	if err != nil {
		return nil, nil, err
	}
	rep.Properties = n.props
	n.optimize(o.Rounds, o.tune)
	if n.err == nil && n.g.full() {
		n.err = errLimit
	}
	if n.err != nil {
		return nil, nil, n.err
	}
	c := newCover(n.g, n.rootList(), usualDelays, nil, 9)
	c.solve(o.tune.slack, 4)
	return emit(n, c, lib), rep, nil
}

var usualDelays = delays{lut: 1200, carryIn: 700, carry: 280, carryOut: 600}

// optimize infers the controls of the registers and makes the logic
// small.
func (n *netlist) optimize(rounds int, t tune) {
	n.tidy()
	n.enables(t.enables)
	n.tidy()
	n.resets(t.resets)
	n.legalize()
	n.tidy()
	if rounds == 0 {
		rounds = 3
	}
	lib := &library{}
	for i := range rounds {
		if n.g.full() || n.err != nil {
			return
		}
		n.move(balance(n.g, n.rootList()))
		n.move(rewrite(n.g, n.rootList(), lib, false))
		n.move(rewrite(n.g, n.rootList(), lib, i%2 == 1))
	}
	n.move(balance(n.g, n.rootList()))
}

// A Device is a part the mapper knows.
type Device uint8

// The devices of decision #71.
const (
	UP5K Device = iota
	HX1K
)
