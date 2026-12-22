package rtltest

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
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
	var ms [2]*cycle.Machine
	for i, d := range []*rtl.Design{gold, gate} {
		p, err := cycle.Compile(d, d.Top, cycle.Options{})
		if err != nil {
			return 0, 0, err
		}
		ms[i] = p.New()
	}
	a, b := ms[0], ms[1]
	m := gold.Module(gold.Top)
	clks := clocks(a.Program().Module())
	lostClock := unknownStart(a.Program().Module(), clks)
	r := NewRand(seed)
	for i := range steps {
		in := stimulus(m, r, i)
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
				if y.Bit(k) == rtl.X {
					unknown++
				} else if x.Bit(k) != y.Bit(k) && lostClock {
					return defined, unknown, ErrClockX
				} else if x.Bit(k) != y.Bit(k) {
					return defined, unknown, fmt.Errorf(
						"step %d: %s is %s, want %s", i, n.Name, y, x)
				}
			}
		}
	}
	return defined, unknown, nil
}

// stimulus returns the inputs of m that change in step i.
func stimulus(m *rtl.Module, r *Rand, i int) map[string]rtl.Const {
	in := map[string]rtl.Const{}
	for _, p := range m.Ports {
		if p.Dir != rtl.In || i > 0 && r.Bool(3) {
			continue
		}
		n := m.Net(p.Net)
		in[n.Name] = r.Const(n.Width, "01")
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
