package export

import (
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// The ports that Step adds for the state in a cut.
const (
	statePort = ".state" // what the registers hold
	nowPort   = ".now"   // the bits of the cut
	nextPort  = ".next"  // what they are after the clock edge
)

// Step returns the RTLIL of one step of an induction over the clock:
// the modules gold and gate without their registers, and a miter that
// has no state left, which any prover of plain logic can take.
//
// Its two sides are modules that Yosys has made flat, with registers of
// the cells $dff and $adff alone and the wires of cuts. The hypothesis
// is that gate refines gold in every cut that holds a register, and the
// claim that it still does after the clock edge, and that it does at
// every output.
// Gold gets the state of gate where it holds one: what is 0 or 1 for an
// unknown state is the same for every state.
//
// So nothing is proven of the first state; that is for a bounded check
// (SBY with Cuts).
func Step(d *rtl.Design, gold, gate *Module, cuts []Cut) ([]byte, error) {
	flat, err := rtl.Flatten(d, d.Top, flattenLimit)
	if err != nil {
		return nil, err
	}
	top := flat.Module(flat.Top)
	ports, err := miterPorts(flat, top)
	if err != nil {
		return nil, err
	}
	for _, x := range []struct {
		name string
		m    *Module
	}{{"gold", gold}, {"gate", gate}} {
		if err := samePorts(x.m, topPorts(top), cuts); err != nil {
			return nil, fmt.Errorf("%s: %w", x.name, err)
		}
	}
	clock := oneClock(top)
	if clock == "" {
		return nil, errors.New("a step needs one clock and no latches")
	}
	a, err := newStep(gold, clock)
	if err != nil {
		return nil, fmt.Errorf("gold: %w", err)
	}
	b, err := newStep(gate, clock)
	if err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	if len(a.next) > 0 && len(b.next) > 0 && a.neg != b.neg {
		return nil, errors.New("the two change at different edges")
	}
	for _, c := range cuts {
		x, err := a.cut(c)
		if err != nil {
			return nil, fmt.Errorf("gold: %w", err)
		}
		y, err := b.cut(c)
		if err != nil {
			return nil, fmt.Errorf("gate: %w", err)
		}
		var bits []int
		for i := range c.Width {
			if a.next[x[i]] != nil || b.next[y[i]] != nil {
				bits = append(bits, i)
			}
		}
		if len(bits) == 0 {
			continue
		}
		// A register that nothing reads may be gone from gold. Its wire
		// is x then, which allows everything.
		for _, i := range bits {
			if x[i].Net != 0 && !a.driven[x[i]] {
				x[i] = rtl.SigBit{Const: rtl.X}
			}
		}
		if err := a.expose(c.Name, x, bits); err != nil {
			return nil, fmt.Errorf("gold: %w", err)
		}
		if err := b.expose(c.Name, y, bits); err != nil {
			return nil, fmt.Errorf("gate: %w", err)
		}
		ports = append(ports,
			miterPort{`\` + c.Name + nowPort,
				Cut{c.Name + nowPort, len(bits)}, miterAssume, nil},
			miterPort{`\` + c.Name + nextPort,
				Cut{c.Name + nextPort, len(bits)}, miterSame, nil})
	}
	if err := a.finish(`\gold`); err != nil {
		return nil, fmt.Errorf("gold: %w", err)
	}
	if err := b.finish(`\gate`); err != nil {
		return nil, fmt.Errorf("gate: %w", err)
	}
	miter, err := miterOf(ports)
	if err != nil {
		return nil, err
	}
	two := &Netlist{Modules: []*Module{a.m, b.m}}
	// Yosys numbers its new names from autoidx on; those it has made
	// already are below.
	return slices.Concat([]byte("autoidx 100000000\n"), two.RTLIL(),
		miter), nil
}

// samePorts checks that m has these ports and no other, but for the cuts,
// which Yosys may have exposed.
func samePorts(m *Module, ports []PortShape, cuts []Cut) error {
	left := map[string]PortShape{}
	for _, p := range ports {
		left[p.Name] = p
	}
	for _, w := range m.Wires {
		if w.Port == 0 {
			continue
		}
		id := plain(w.ID)
		p, ok := left[id]
		delete(left, id)
		switch {
		case ok && (p.Width != w.Width || p.Dir != w.Dir):
			return fmt.Errorf("port %s is an %v of %d bits, not an %v of %d",
				id, w.Dir, w.Width, p.Dir, p.Width)
		case !ok && !slices.ContainsFunc(cuts, func(c Cut) bool {
			return c.Name == id
		}):
			return fmt.Errorf("port %s is not in the design", id)
		}
	}
	for _, p := range ports {
		if _, ok := left[p.Name]; ok {
			return fmt.Errorf("there is no port %s", p.Name)
		}
	}
	return nil
}

// stepSide takes the registers out of a module.
type stepSide struct {
	m *Module
	// drives has the driver of each bit that a connection drives.
	drives map[rtl.SigBit]rtl.SigBit
	next   map[rtl.SigBit]*stepBit // by the output of the register
	driven map[rtl.SigBit]bool     // by a cell or as an input
	neg    bool                    // the registers change at falling edges
	port   int
}

// stepBit is a register bit: what it holds, which an asynchronous reset
// may keep from its output, and what it holds next.
type stepBit struct {
	holds, next rtl.SigBit
	seen        bool // a cut gives holds
}

func newStep(m *Module, clock string) (*stepSide, error) {
	c := *m
	s := &stepSide{m: &c, drives: map[rtl.SigBit]rtl.SigBit{},
		next: map[rtl.SigBit]*stepBit{}, driven: map[rtl.SigBit]bool{}}
	c.Wires = slices.Clone(m.Wires)
	c.Conns = slices.Clone(m.Conns)
	var clk rtl.SigBit
	for i, w := range c.Wires {
		// The state is any state. An init that a register left on its
		// wire would make a prover take only those that start with it.
		c.Wires[i].Attrs = slices.DeleteFunc(slices.Clone(w.Attrs),
			func(p Prop) bool { return plain(p.ID) == "init" })
		s.port = max(s.port, w.Port)
		if w.Port == 0 || w.Dir != rtl.In {
			continue
		}
		if plain(w.ID) == clock {
			clk.Net = rtl.NetID(i)
		}
		for k := range w.Width {
			s.driven[rtl.SigBit{Net: rtl.NetID(i), Bit: k}] = true
		}
	}
	for _, k := range c.Conns {
		l, r := k.L.Bits(), k.R.Bits()
		if len(l) != len(r) {
			return nil, fmt.Errorf("a connection of %d and %d bits",
				len(l), len(r))
		}
		for i := range l {
			s.drives[l[i]] = r[i]
		}
	}
	c.Cells = nil
	for _, x := range m.Cells {
		for _, p := range x.Ports {
			if p.Dir == rtl.Out {
				for _, b := range p.Sig.Bits() {
					s.driven[b] = true
				}
			}
		}
		if x.Type != "$dff" && x.Type != "$adff" {
			c.Cells = append(c.Cells, x)
			continue
		}
		q, d := x.Port("Q"), x.Port("D")
		w := q.Width()
		if w != d.Width() {
			return nil, fmt.Errorf("%s: %d bits from %d", x.ID, w,
				d.Width())
		}
		k := x.Port("CLK").Bits()
		pol, _ := x.Param("CLK_POLARITY")
		neg := pol.int(1) == 0
		if len(k) != 1 || len(s.next) > 0 && neg != s.neg {
			return nil, fmt.Errorf("%s has another clock edge", x.ID)
		}
		if b, err := s.root(k[0]); err != nil || b != clk {
			return nil, fmt.Errorf("the clock of %s is not %s", x.ID,
				clock)
		}
		s.neg = neg
		wire := func(what string) rtl.Sig {
			c.Wires = append(c.Wires, Wire{ID: "$" + what + x.ID,
				Width: w})
			return rtl.Sig{{Net: rtl.NetID(len(c.Wires) - 1), Width: w}}
		}
		holds := wire("holds")
		if x.Type == "$dff" {
			c.Conns = append(c.Conns, Connect{q, holds})
		} else {
			to := wire("next")
			c.Cells = append(c.Cells, resetMux(&x, "shows", holds, q),
				resetMux(&x, "load", d, to))
			d = to
		}
		hb, db := holds.Bits(), d.Bits()
		for i, b := range q.Bits() {
			if b, err := s.root(b); err != nil {
				return nil, err
			} else {
				s.next[b] = &stepBit{holds: hb[i], next: db[i]}
			}
		}
	}
	return s, nil
}

// resetMux gives to the reset value of an $adff while its reset is on and
// from otherwise.
func resetMux(x *Cell, what string, from, to rtl.Sig) Cell {
	v, _ := x.Param("ARST_VALUE")
	pol, _ := x.Param("ARST_POLARITY")
	a, b := from, rtl.C(v.Bits)
	if pol.int(1) == 0 {
		a, b = b, a
	}
	return Cell{ID: "$" + what + x.ID, Type: "$mux",
		Params: []Prop{{`\WIDTH`, num(from.Width())}},
		Ports: []PortConn{{ID: `\A`, Sig: a}, {ID: `\B`, Sig: b},
			{ID: `\S`, Sig: x.Port("ARST")}, {ID: `\Y`, Sig: to}}}
}

// root follows the connections to what drives a bit.
func (s *stepSide) root(b rtl.SigBit) (rtl.SigBit, error) {
	for range len(s.drives) + 1 {
		n, ok := s.drives[b]
		if !ok {
			return b, nil
		}
		b = n
	}
	return b, fmt.Errorf("%s drives itself", s.m.Wires[b.Net].ID)
}

// cut returns what drives each bit of a cut.
func (s *stepSide) cut(c Cut) ([]rtl.SigBit, error) {
	i := slices.IndexFunc(s.m.Wires, func(w Wire) bool {
		return w.ID == `\`+c.Name
	})
	if i < 1 || s.m.Wires[i].Width != c.Width {
		return nil, fmt.Errorf("no wire %s of %d bits", c.Name, c.Width)
	}
	s.m.Wires[i].Port = 0 // expose may have made it one
	out := make([]rtl.SigBit, c.Width)
	for k := range out {
		b, err := s.root(rtl.SigBit{Net: rtl.NetID(i), Bit: k})
		if err != nil {
			return nil, err
		}
		out[k] = b
	}
	return out, nil
}

func (s *stepSide) wire(id string, width int, dir rtl.Dir) rtl.NetID {
	s.port++
	s.m.Wires = append(s.m.Wires, Wire{ID: id, Width: width, Port: s.port,
		Dir: dir})
	return rtl.NetID(len(s.m.Wires) - 1)
}

// expose adds the ports for the given bits of a cut, whose drivers are
// all.
func (s *stepSide) expose(name string, all []rtl.SigBit, bits []int) error {
	state := s.wire(`\`+name+statePort, len(bits), rtl.In)
	now := s.wire(`\`+name+nowPort, len(bits), rtl.Out)
	next := s.wire(`\`+name+nextPort, len(bits), rtl.Out)
	for k, i := range bits {
		b := all[i]
		to := b
		if r := s.next[b]; r != nil {
			b, to = r.holds, r.next
			if !r.seen {
				r.seen = true
				s.connect(b, rtl.SigBit{Net: state, Bit: k})
			}
		} else if b.Net != 0 {
			return fmt.Errorf("bit %d of %s is a register only on the "+
				"other side", i, name)
		}
		s.connect(rtl.SigBit{Net: now, Bit: k}, b)
		s.connect(rtl.SigBit{Net: next, Bit: k}, to)
	}
	return nil
}

func (s *stepSide) connect(l, r rtl.SigBit) {
	s.m.Conns = append(s.m.Conns, Connect{oneBit(l), oneBit(r)})
}

func oneBit(b rtl.SigBit) rtl.Sig {
	if b.Net == 0 {
		return rtl.C(rtl.Fill(1, b.Const))
	}
	return rtl.Sig{{Net: b.Net, Lo: b.Bit, Width: 1}}
}

// finish names the module and requires every register to be in a cut.
func (s *stepSide) finish(id string) error {
	s.m.ID = id
	var left []string
	for b, r := range s.next {
		if !r.seen {
			w := s.m.Wires[b.Net]
			left = append(left, fmt.Sprintf("%s[%d]", w.ID, b.Bit))
		}
	}
	slices.Sort(left)
	if len(left) > 0 {
		return fmt.Errorf("%d register bits are in no cut: %s ...",
			len(left), left[:min(len(left), 40)])
	}
	return nil
}
