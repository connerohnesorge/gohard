package rtltest

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
)

// ErrClockX is a difference after some clock of gold was x. A register
// ignores a change from x (docs/semantics.md, Q5), so a gate that chose
// a value for that x may see an edge that gold does not have: the
// agreement law holds only for designs whose clocks are known.
var ErrClockX = errors.New("a clock of the reference was x")

// unknownStart reports whether a register without a power-up value
// clocks another of the flat module: x to 1 is no edge, but it is one
// from the 0 that a netlist may start at.
func unknownStart(m *rtl.Module, clks []rtl.Sig) bool {
	res := rtl.NewResolver(m)
	x := map[rtl.SigBit]bool{}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg == nil {
			continue
		}
		for k, b := range m.Sig(c.Y).Bits() {
			if k >= len(c.Reg.Init) || c.Reg.Init.Bit(k) != rtl.Zero &&
				c.Reg.Init.Bit(k) != rtl.One {
				x[res.Bit(b)] = true
			}
		}
	}
	for _, c := range clks {
		if x[res.Bit(c.Bits()[0])] {
			return true
		}
	}
	return false
}

// clocks returns the clocks of a flat module.
func clocks(m *rtl.Module) []rtl.Sig {
	var out []rtl.Sig
	add := func(s rtl.Sig) {
		if len(s) > 0 {
			out = append(out, s)
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg != nil {
			add(c.Reg.Clock)
		}
		if c.Mem != nil {
			for j := range c.Mem.Reads {
				add(c.Mem.Reads[j].Clock)
			}
			for j := range c.Mem.Writes {
				add(c.Mem.Writes[j].Clock)
			}
		}
	}
	return out
}

// Refines runs two designs with the same ports on the same random
// inputs for a number of steps and checks the agreement law on every
// output (docs/semantics.md, Q6): where gold is 0, 1 or z, gate is the
// same. The error names the first step where gate is another value.
// It counts the bits that gold defines, and of those the ones that gate
// does not know.
func Refines(gold, gate *rtl.Design, seed uint64, steps int) (
	defined, unknown int, err error,
) {
	return refines(gold, gate, nil, steps, usual(NewRand(seed)))
}

// usual gives the inputs of Refines, which Raced runs again.
func usual(r *Rand) func(input) rtl.Const {
	return func(x input) rtl.Const {
		if x.old != "" && r.Bool(3) {
			return x.old
		}
		return r.Const(x.width, "01")
	}
}

// RefinesClocked is Refines with inputs that take a design further from
// its reset: a clock changes in most steps, another input of one bit in
// few. gate may use primitives that models has the behaviour of
// (cycle.Options.Models).
func RefinesClocked(gold, gate *rtl.Design,
	models func(*rtl.Instance) (*rtl.Module, error), seed uint64, steps int,
) (defined, unknown int, err error) {
	r := NewRand(seed)
	return refines(gold, gate, models, steps, func(x input) rtl.Const {
		switch {
		case x.old == "":
		case x.width > 1 && r.Bool(3), x.width == 1 && x.clock &&
			r.Bool(8), x.width == 1 && !x.clock && !r.Bool(8):
			return x.old
		case x.width == 1 && x.old == "0":
			return "1"
		case x.width == 1:
			return "0"
		}
		return r.Const(x.width, "01")
	})
}

// input is an input port that needs its next value.
type input struct {
	width int
	clock bool
	old   rtl.Const // "" at first
}

// refines is Refines with the inputs that next gives.
func refines(gold, gate *rtl.Design,
	models func(*rtl.Instance) (*rtl.Module, error), steps int,
	next func(input) rtl.Const,
) (defined, unknown int, err error) {
	var ms [2]*cycle.Machine
	for i, d := range []*rtl.Design{gold, gate} {
		p, err := cycle.Compile(d, d.Top,
			cycle.Options{Models: [2]func(*rtl.Instance) (*rtl.Module,
				error){nil, models}[i]})
		if err != nil {
			return 0, 0, err
		}
		ms[i] = p.New()
	}
	a, b := ms[0], ms[1]
	m := gold.Module(gold.Top)
	flat := a.Program().Module()
	clks := clocks(flat)
	lostClock := unknownStart(flat, clks)
	res, isClock := rtl.NewResolver(flat), map[string]bool{}
	for _, c := range clks {
		for _, x := range res.Sig(c) {
			isClock[flat.Net(x.Net).Name] = true
		}
	}
	old := map[string]rtl.Const{}
	for i := range steps {
		in := stimulus(m, isClock, old, next)
		for _, p := range m.Ports {
			n := m.Net(p.Net)
			c, ok := in[n.Name]
			if ok && (!a.Set(a.Program().Net(n.Name), c) ||
				!b.Set(b.Program().Net(n.Name), c)) {
				return defined, unknown, fmt.Errorf("cannot set %s", n.Name)
			}
		}
		if err := errors.Join(a.Settle(), b.Settle()); err != nil {
			return defined, unknown, err
		}
		for _, c := range clks {
			lostClock = lostClock || a.Probe(c) == "x"
		}
		for _, p := range m.Ports {
			n := m.Net(p.Net)
			if p.Dir != rtl.Out {
				continue
			}
			x := a.Get(a.Program().Net(n.Name))
			y := b.Get(b.Program().Net(n.Name))
			for k := range n.Width {
				if x.Bit(k) == rtl.X {
					continue
				}
				defined++
				switch {
				case y.Bit(k) == rtl.X:
					unknown++
				case x.Bit(k) != y.Bit(k) && lostClock:
					return defined, unknown, ErrClockX
				case x.Bit(k) != y.Bit(k):
					return defined, unknown, fmt.Errorf(
						"step %d: %s is %s, want %s", i, n.Name, y, x)
				}
			}
		}
	}
	return defined, unknown, nil
}

// stimulus returns the inputs of m that change, with the values that
// next gives, and puts them into old, which has those of all inputs.
func stimulus(m *rtl.Module, clocks map[string]bool,
	old map[string]rtl.Const, next func(input) rtl.Const,
) map[string]rtl.Const {
	in := map[string]rtl.Const{}
	for _, p := range m.Ports {
		n := m.Net(p.Net)
		if p.Dir != rtl.In {
			continue
		}
		c := next(input{n.Width, clocks[n.Name], old[n.Name]})
		if c != old[n.Name] {
			old[n.Name], in[n.Name] = c, c
		}
	}
	return in
}

// Tame removes the one thing that no netlist format can express: a read
// port that must see the data a write port with another clock writes at
// the same instant. It changes d.
func Tame(d *rtl.Design) {
	for _, m := range d.Modules {
		r := rtl.NewResolver(m)
		for i := range m.Cells {
			x := m.Cells[i].Mem
			if x == nil {
				continue
			}
			for j := range x.Reads {
				p := &x.Reads[j]
				for k, c := range p.Collide {
					w := &x.Writes[k]
					if c == rtl.ReadNew && (p.ClockNeg != w.ClockNeg ||
						!r.Sig(p.Clock).Same(r.Sig(w.Clock))) {
						p.Collide[k] = rtl.ReadX
					}
				}
			}
		}
	}
}

// OneWriteClock gives all write ports of a memory the clock of the
// first, which its translation to registers needs, and then calls Tame.
func OneWriteClock(d *rtl.Design) {
	for _, m := range d.Modules {
		for i := range m.Cells {
			x := m.Cells[i].Mem
			if x == nil {
				continue
			}
			for j := range x.Writes {
				x.Writes[j].Clock = x.Writes[0].Clock
				x.Writes[j].ClockNeg = x.Writes[0].ClockNeg
			}
		}
	}
	Tame(d)
}
