package rtltest

import (
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
)

// Raced looks for the reason why Refines reports a mismatch. The
// simulator takes changes of one instant in one order. If a register has
// an asynchronous load or reset that logic drives, another order, which
// is as right, can end in another state: logic of another shape, as a
// mapper makes it, then rightly ends there.
//
// Raced reports true only if it finds a run of gold itself that has what
// gate gives, bit by bit, in every step, and at least one race in it. In
// this run the wires to the asynchronous inputs are slow in some steps,
// in a random order, and the clock comes before or after some of them.
// Data still goes to a register as it was before the edge. What gold
// knows without a race it has to know with one: an unknown bit explains
// nothing. If a later step makes one unknown, the run ends there. It is
// no race if the search finds nothing: the caller then has a mismatch to
// explain.
func Raced(gold, gate *rtl.Design, seed uint64, steps int) (bool, error) {
	w, err := newWitness(gold)
	if err != nil {
		return false, err
	}
	g, err := cycle.Compile(gate, gate.Top, cycle.Options{})
	if err != nil {
		return false, err
	}
	// a is the usual run of gold, e the one that explains gate's.
	a, e, b := w.p.New(), w.p.New(), g.New()
	w.set(a, w.hold, true)
	w.set(e, w.hold, true)
	r, old := NewRand(seed), map[string]rtl.Const{}
	next, raced := usual(r), false
	var run []raceStep
	for range steps {
		s := raceStep{in: stimulus(w.m, nil, old, next), before: e.Clone()}
		w.apply(a, s.in, nil)
		w.apply(e, s.in, nil)
		for _, n := range slices.Sorted(maps.Keys(s.in)) {
			b.Set(g.Net(n), s.in[n])
		}
		if a.Settle() != nil || e.Settle() != nil || b.Settle() != nil {
			return false, nil //nolint:nilerr // another check reports it
		}
		for _, n := range w.outs {
			s.out = append(s.out, b.Get(g.Net(n)))
			s.known = append(s.known, a.Get(w.p.Net(n)))
		}
		run = append(run, s)
		if w.differs(e, &s) {
			if e = w.search(run, r); e == nil {
				return false, nil
			}
			raced = true
		} else if !w.agrees(e, &s) {
			break
		}
	}
	return raced, nil
}

// raceStep is one step of the run: the inputs that change, what gate
// gives, what gold gives without a race, and the run with races before
// the step.
type raceStep struct {
	in         map[string]rtl.Const
	out, known []rtl.Const
	before     *cycle.Machine
}

// orders is how many orders search tries for each step.
const orders = 60

// A witness is gold with a latch in every wire that takes part in an
// asynchronous load or reset, and in those to the data of registers.
// While all are open it is gold.
type witness struct {
	m    *rtl.Module // gold's top
	p    *cycle.Program
	outs []string
	hold string // the input that opens the latches
	n    int    // how many there are
	data int    // the first of those to data
	// clocks are the inputs that are clocks, if they may come after other
	// changes: not if logic or a memory, which has no latches, uses them.
	clocks map[string]bool
}

func newWitness(gold *rtl.Design) (*witness, error) {
	d, err := rtl.Flatten(gold, gold.Top, 1<<20)
	if err != nil {
		return nil, err
	}
	w := &witness{m: gold.Module(gold.Top), hold: "race$hold"}
	for _, p := range w.m.Ports {
		if p.Dir == rtl.Out {
			w.outs = append(w.outs, w.m.Net(p.Net).Name)
		}
	}
	w.slow(d, d.Module(d.Top))
	if w.p, err = cycle.Compile(d, d.Top, cycle.Options{}); err != nil {
		return nil, err
	}
	return w, nil
}

// slow gives the asynchronous inputs of m their own copy of the logic
// before them, with a latch behind every register, memory and port that
// it starts from and one before every input it ends at.
func (w *witness) slow(d *rtl.Design, m *rtl.Module) {
	nets, cells := len(m.Nets), len(m.Cells)
	b := rtl.NewBuilder(d, m)
	hold := b.Port(w.hold, rtl.In, 1)
	delay := func(s rtl.Sig) rtl.Sig {
		var out rtl.Sig
		for k := range s.Width() {
			if _, ok := s.Slice(k, 1).Const(); ok {
				out = rtl.Cat(s.Slice(k, 1), out)
				continue
			}
			q := b.Net(b.Name(w.hold+"$q"), 1)
			m.AddCell(rtl.Cell{Name: b.Name(w.hold), Kind: rtl.Latch,
				Y: q, Reg: &rtl.Reg{D: s.Slice(k, 1),
					En: rtl.Sig{{Net: hold, Lo: w.n, Width: 1}}}})
			w.n++
			out = rtl.Cat(m.Sig(q), out)
		}
		return out
	}
	copied := map[rtl.NetID]rtl.CellID{}
	for i := 1; i < cells; i++ {
		if m.Cells[i].Name != "" && m.Cells[i].Kind.Comb() {
			copied[m.Cells[i].Y] = rtl.CellID(i)
		}
	}
	own := make([]rtl.Sig, nets)
	for i := 1; i < nets; i++ {
		n := m.Nets[i]
		_, comb := copied[rtl.NetID(i)]
		switch {
		case n.Name == "":
		case comb || n.Assign != nil:
			own[i] = m.Sig(b.Net(b.Name(n.Name+"$slow"), n.Width))
		case n.Tri:
			own[i] = m.Sig(rtl.NetID(i))
		default:
			own[i] = delay(m.Sig(rtl.NetID(i)))
		}
	}
	slow := func(s rtl.Sig) rtl.Sig {
		var out rtl.Sig
		for k := range s.Width() {
			x := s.Slice(k, 1)
			if _, ok := x.Const(); !ok {
				x = own[x[0].Net].Slice(x[0].Lo, 1)
			}
			out = rtl.Cat(x, out)
		}
		return out
	}
	for i := 1; i < nets; i++ {
		if s := m.Nets[i].Assign; s != nil && !m.Nets[i].Tri {
			m.Nets[own[i][0].Net].Assign = slow(s)
		}
	}
	for i := 1; i < cells; i++ {
		c := m.Cells[i]
		if copied[c.Y] == rtl.CellID(i) && c.Name != "" &&
			c.Kind.Comb() {
			c.Name = b.Name(c.Name + "$slow")
			c.Y = own[c.Y][0].Net
			for _, s := range []*rtl.Sig{&c.A, &c.B, &c.C, &c.S} {
				if *s != nil {
					*s = slow(*s)
				}
			}
			m.AddCell(c)
		}
	}
	for i := 1; i < cells; i++ {
		r := m.Cells[i].Reg
		if r == nil {
			continue
		}
		x := *r
		wires := []*rtl.Sig{&x.Load}
		if x.Reset == rtl.ResetAsync || x.Reset == rtl.ResetLoad {
			wires = append(wires, &x.Rst)
		}
		for _, s := range wires {
			if *s != nil {
				*s = delay(slow(*s))
			}
		}
		m.Cells[i].Reg = &x
	}
	w.data, w.clocks = w.n, map[string]bool{}
	direct, res := true, rtl.NewResolver(m)
	inputs := map[rtl.NetID]bool{}
	for _, p := range m.Ports {
		inputs[p.Net] = p.Dir == rtl.In
	}
	for i := 1; i < cells; i++ {
		c := &m.Cells[i]
		direct = direct && c.Mem == nil
		if c.Kind != rtl.Dff {
			continue
		}
		x := *c.Reg
		x.D = delay(x.D)
		if x.En != nil {
			x.En = delay(x.En)
		}
		if x.Reset == rtl.ResetSync {
			x.Rst = delay(x.Rst)
		}
		c.Reg = &x
		k := res.Bit(x.Clock.Bits()[0]).Net
		if inputs[k] {
			w.clocks[m.Nets[k].Name] = true
		} else if _, comb := copied[k]; comb {
			direct = false
		}
	}
	if !direct {
		w.clocks = nil
	}
	m.Nets[hold].Width = max(w.n, 1)
}

func (w *witness) set(a *cycle.Machine, name string, open bool) {
	c := "0"
	if open {
		c = "1"
	}
	a.Set(w.p.Net(name), rtl.Const(strings.Repeat(c, max(w.n, 1))))
}

// apply sets the inputs of x, but not those of but.
func (w *witness) apply(a *cycle.Machine, x map[string]rtl.Const,
	but map[string]bool,
) {
	for _, p := range w.m.Ports {
		n := w.m.Net(p.Net).Name
		if c, ok := x[n]; ok && !but[n] {
			a.Set(w.p.Net(n), c)
		}
	}
}

// differs reports whether a has another output than gate in the step s.
func (w *witness) differs(a *cycle.Machine, s *raceStep) bool {
	for i, y := range s.out {
		x := a.Get(w.p.Net(w.outs[i]))
		for k := range y {
			if x.Bit(k) != rtl.X && y.Bit(k) != rtl.X &&
				x.Bit(k) != y.Bit(k) {
				return true
			}
		}
	}
	return false
}

// agrees reports whether a has the outputs of gate in the step s and
// knows what gold knows.
func (w *witness) agrees(a *cycle.Machine, s *raceStep) bool {
	for i, y := range s.known {
		x := a.Get(w.p.Net(w.outs[i]))
		for k := range y {
			if x.Bit(k) == rtl.X && y.Bit(k) != rtl.X {
				return false
			}
		}
	}
	return !w.differs(a, s)
}

// search looks for a race in one step of run, the latest first, after
// which gold gives what gate does up to the last. It returns the machine
// after that and puts it into run, or returns nil.
func (w *witness) search(run []raceStep, r *Rand) *cycle.Machine {
	for i := len(run) - 1; i > 0; i-- {
		for range orders {
			b := run[i].before.Clone()
			if !w.slowly(b, run[i].in, r) || !w.agrees(b, &run[i]) {
				continue
			}
			var later []*cycle.Machine
			ok := true
			for k := i + 1; ok && k < len(run); k++ {
				later = append(later, b.Clone())
				w.apply(b, run[k].in, nil)
				ok = b.Settle() == nil && w.agrees(b, &run[k])
			}
			if ok {
				for k, x := range later {
					run[i+1+k].before = x
				}
				return b
			}
		}
	}
	return nil
}

// slowly is a step in which the latches open one after the other, those
// to data last, with the clocks before one of them.
func (w *witness) slowly(a *cycle.Machine, x map[string]rtl.Const,
	r *Rand,
) bool {
	w.set(a, w.hold, false)
	if a.Settle() != nil {
		return false
	}
	late := w.clocks
	if r.Bool(2) {
		late = nil
	}
	w.apply(a, x, late)
	if a.Settle() != nil {
		return false
	}
	open := []byte(strings.Repeat("0", max(w.n, 1)))
	order := make([]int, w.n)
	for i := range order {
		k := i
		if i < w.data {
			k = r.Intn(i + 1)
		}
		order[i], order[k] = order[k], i
	}
	clock := r.Intn(w.data + 1)
	for at, i := range order {
		if at == clock {
			w.apply(a, x, nil)
			if a.Settle() != nil {
				return false
			}
		}
		open[len(open)-1-i] = '1'
		a.Set(w.p.Net(w.hold), rtl.Const(open))
		if a.Settle() != nil {
			return false
		}
	}
	w.apply(a, x, nil)
	return a.Settle() == nil
}
