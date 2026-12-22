package model_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// pair runs a design in the evaluator and in its bit model, 64 runs of
// the model at once: they have the same ports and choose every unknown
// value and every free first state for themselves.
type pair struct {
	r   *rtltest.Rand
	m   *model.Model
	g   *ts.BitModel
	sim *aig.Sim
	p   *cycle.Program
	ref *cycle.Machine
	out []rtl.NetID // the nets behind the outputs of the model
	val map[string]rtl.Const
	// seen has, per output bit, whether some x of it was the same in all
	// runs. unknown counts the x bits, and defined the others.
	same             map[string]bool
	defined, unknown int
	// lost are the runs that did not settle in the rounds of the model.
	lost uint64
	// clockX: some clock was x, see errClockX.
	clockX bool
}

// newPair compares gold, in the evaluator, with the model of gate.
func newPair(gold, gate *rtl.Design, seed uint64,
	o model.Options,
) (*pair, error) {
	o.Reset = model.ResetFree
	o.Limit = 1 << 17
	for _, n := range gold.Module(gold.Top).Nets {
		if n.Name != "" && (n.Tri || len(n.Assign) == 0) {
			o.Watch = append(o.Watch, n.Name)
		}
	}
	p := &pair{
		r: rtltest.NewRand(seed ^ 0xabcdef), val: map[string]rtl.Const{},
		same: map[string]bool{},
	}
	var err error
	if p.m, err = model.Build(gate, gate.Top, o); err != nil {
		return nil, err
	}
	if p.g, err = p.m.Blast(1 << 18); err != nil {
		return nil, err
	}
	p.p, err = cycle.Compile(gold, gold.Top, cycle.Options{
		FreeInit: !o.KeepInit, FreeReset: !o.KeepInit,
	})
	if err != nil {
		return nil, err
	}
	p.ref, p.sim = p.p.New(), aig.NewSim(p.g.Graph)
	for _, x := range p.m.Outputs {
		p.out = append(p.out, p.p.Net(x.Name))
	}
	for i, l := range p.g.Latches {
		w := p.r.Uint64()
		switch l.Init {
		case aig.Init0:
			w = 0
		case aig.Init1:
			w = ^uint64(0)
		}
		p.sim.SetLatch(i, w)
	}
	return p, nil
}

// port changes a port of the design. The model of a pad reads whatever
// the pad has at the end, so a pad is given to it later.
func (p *pair) port(name string, c rtl.Const) error {
	if !p.ref.Set(p.p.Net(name), c) {
		return fmt.Errorf("cannot set %s", name)
	}
	p.val[name] = c
	return nil
}

// inputs gives the model the values of the ports in val and random ones
// for everything unknown.
func (p *pair) inputs(val map[string]rtl.Const) {
	for i, b := range p.g.InputBits {
		v := p.m.Inputs[b.Var]
		w := p.r.Uint64()
		if v.Kind == ts.Port || v.Kind == ts.Pulse {
			switch val[v.Name].Bit(b.Bit) {
			case rtl.Zero:
				w = 0
			case rtl.One:
				w = ^uint64(0)
			}
		}
		if strings.HasSuffix(v.Name, ".own") {
			w = 0 // the reference has the old value of the reset
		}
		p.sim.SetInput(i, w)
	}
}

// pads reads the pads of the settled evaluator.
func (p *pair) pads() {
	m := p.p.Module()
	for _, x := range m.Ports {
		if x.Dir == rtl.InOut {
			p.val[m.Net(x.Net).Name] = p.ref.Get(x.Net)
		}
	}
}

// compare checks the outputs of the model and the property cells.
func (p *pair) compare() error {
	at := 0
	for i, x := range p.m.Outputs {
		want := p.ref.Get(p.out[i])
		for b := range len(want) {
			got := p.sim.Value(p.g.Outputs[at].Lit)
			name := p.g.Outputs[at].Name
			at++
			switch want.Bit(b) {
			case rtl.Zero, rtl.One:
				p.defined++
				if got&^p.lost != 0 && want.Bit(b) == rtl.Zero ||
					got|p.lost != ^uint64(0) &&
						want.Bit(b) == rtl.One {
					return fmt.Errorf("%s: bit %d is %#x, want %s",
						x.Name, b, got, want)
				}
			default:
				p.unknown++
				if got == 0 || got == ^uint64(0) {
					p.same[name] = true
				}
			}
		}
	}
	return nil
}

// checkProps compares the properties with the cells of the evaluator.
func (p *pair) checkProps() error {
	for i, x := range p.m.PropInfo {
		id := p.p.Module().FindCell(x.Name)
		if id == 0 {
			continue // a bus conflict
		}
		en, a := p.ref.Property(id)
		fails, holds := en == rtl.One && a == rtl.Zero,
			en == rtl.Zero || a == rtl.One
		if x.Kind == rtl.Cover {
			fails, holds = en == rtl.One && a == rtl.One,
				en == rtl.Zero || a == rtl.Zero
		}
		got := p.sim.Value(p.g.Props[i].Lit)
		if fails && got|p.lost != ^uint64(0) ||
			holds && got&^p.lost != 0 {
			return fmt.Errorf("property %s is %#x with enable %s and "+
				"value %s", x.Name, got, en, a)
		}
	}
	return nil
}

func (p *pair) clocksKnown() bool {
	m := p.p.Module()
	known := func(s rtl.Sig) bool {
		return len(s) == 0 || p.ref.Probe(s).Defined()
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Reg != nil && !known(c.Reg.Clock) {
			return false
		}
		if c.Mem != nil {
			for _, r := range c.Mem.Reads {
				if !known(r.Clock) {
					return false
				}
			}
			for _, w := range c.Mem.Writes {
				if !known(w.Clock) {
					return false
				}
			}
		}
	}
	return true
}

// errClockX: after an edge of an unknown clock the evaluator keeps the
// old state, which not every run of the model does (Q6's precondition).
var errClockX = errors.New("a clock is x")

// errLost ends a comparison in which no run settled.
var errLost = errors.New("the model does not settle")

// run compares steps steps of the encoding of the model.
func (p *pair) run(steps int) error {
	ports := p.p.Module().Ports
	name := func(x rtl.Port) string { return p.p.Module().Net(x.Net).Name }
	change := func(i int, skip string, digits string) error {
		for _, x := range ports {
			w := p.p.Module().Net(x.Net).Width
			if x.Dir == rtl.Out || name(x) == skip ||
				i > 0 && p.r.Bool(3) {
				continue
			}
			d := digits
			if x.Dir == rtl.InOut {
				d = "01zz"
			}
			if err := p.port(name(x), p.r.Const(w, d)); err != nil {
				return err
			}
		}
		return nil
	}
	settle := func() error {
		if err := p.ref.Settle(); err != nil {
			return err
		}
		p.clockX = p.clockX || !p.clocksKnown()
		return nil
	}
	for i := range steps {
		edge := map[string]rtl.Const{} // what changes with the clock
		if p.m.Encoding == model.Instant {
			if err := change(i, "", "01"); err != nil {
				return err
			}
			if err := settle(); err != nil {
				return err
			}
			p.pads()
			p.inputs(p.val)
		} else {
			if err := p.port(p.m.Clock, "0"); err != nil {
				return err
			}
			// The pulse, with the inputs of the step.
			if err := change(i, p.m.Clock, "01"); err != nil {
				return err
			}
			val := map[string]rtl.Const{}
			after := map[string]rtl.Const{}
			for k, v := range p.val {
				after[k] = v
			}
			for _, v := range p.m.Inputs {
				if strings.HasSuffix(v.Name, ".own") {
					continue // see inputs
				}
				if n, ok := strings.CutSuffix(v.Name, ".edge"); ok {
					edge[n] = p.r.Const(1, "01")
					val[v.Name] = edge[n]
				} else if v.Kind == ts.Pulse {
					n := strings.TrimSuffix(v.Name, ".pulse")
					c := p.r.Const(1, "01")
					val[v.Name] = c
					if err := p.port(n, c); err != nil {
						return err
					}
				}
			}
			if err := settle(); err != nil {
				return err
			}
			for k, v := range after {
				if err := p.port(k, v); err != nil {
					return err
				}
			}
			if err := settle(); err != nil {
				return err
			}
			p.pads()
			for k, v := range p.val {
				val[k] = v
			}
			p.inputs(val)
		}
		p.sim.Eval()
		for i, x := range p.m.PropInfo {
			if x.Settles {
				p.lost |= p.sim.Value(p.g.Props[i].Lit)
			}
		}
		if p.lost == ^uint64(0) {
			return errLost
		}
		err := errors.Join(p.compare(), p.checkProps())
		if err != nil && p.clockX {
			return errClockX
		}
		if err != nil {
			return fmt.Errorf("step %d: %w", i, err)
		}
		p.sim.Step()
		if p.m.Encoding == model.Cycle {
			for _, c := range []rtl.Const{"1", "0"} {
				if err := p.port(p.m.Clock, c); err != nil {
					return err
				}
				for n, v := range edge {
					if err := p.port(n, v); err != nil {
						return err
					}
				}
				if err := settle(); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// ignorable reports errors that are no difference.
func ignorable(err error) bool {
	return errors.Is(err, errClockX) || errors.Is(err,
		cycle.ErrUnsettled) || errors.Is(err, errLost) ||
		errors.Is(err, model.ErrPad) ||
		errors.Is(err, ts.ErrLimit)
}

// TestOperators checks every operator both ways: where the evaluator
// has a value every run of the model has it, and where it has an x the
// runs have both values.
func TestOperators(t *testing.T) {
	for _, k := range rtl.Kinds() {
		if !k.Comb() {
			continue
		}
		unknown := 0
		for seed := range uint64(40) {
			d := rtltest.Single(seed, k)
			p, err := newPair(d, d, seed, model.Options{})
			if err == nil {
				err = p.run(12)
			}
			if err != nil {
				t.Fatalf("%v, seed %d: %v", k, seed, err)
			}
			if len(p.same) > 0 {
				t.Fatalf("%v, seed %d: x is one value for %v", k, seed,
					p.same)
			}
			unknown += p.unknown
		}
		switch k {
		case rtl.Div, rtl.Mod, rtl.ModFloor, rtl.Pmux, rtl.Shiftx:
			if unknown == 0 {
				t.Errorf("%v: no x was tried", k)
			}
		default:
			if unknown > 0 {
				t.Errorf("%v: %d x bits from defined inputs", k, unknown)
			}
		}
	}
}

// TestRandomDesigns checks the agreement law, with the evaluator as the
// reference, on designs with everything in them.
func TestRandomDesigns(t *testing.T) {
	gen := map[string]func(uint64) *rtl.Design{"memories": memories}
	gen["period"] = func(seed uint64) *rtl.Design {
		return period(seed, rtltest.Config{
			Mems: true, Tri: seed%2 == 0, Hier: seed%3 == 0,
			Defined: seed%4 < 2,
		})
	}
	for name, c := range map[string]rtltest.Config{
		// All but Tri: most pads there clock or reset something, which
		// is ErrPad. The others have them.
		"all": {
			Cells: 8, MaxWidth: 4, Hier: true, Loops: true, Mems: true,
			Latches: true, Clocks: true,
		},
		"instant": {
			Cells: 8, Mems: true, Clocks: true, Latches: true,
			Defined: true,
		},
		"cycle":  {Hier: true, Mems: true, Tri: true, Defined: true},
		"cycleX": {Hier: true, Mems: true, Loops: true},
		"loops":  {Loops: true, Latches: true, Defined: true},
	} {
		gen[name] = func(seed uint64) *rtl.Design {
			return rtltest.Random(seed, c)
		}
	}
	seeds := uint64(100)
	if testing.Short() {
		seeds = 40
	}
	for name, random := range gen {
		t.Run(name, func(t *testing.T) {
			count := map[model.Clocking]int{}
			skipped, defined, unknown := 0, 0, 0
			for seed := range seeds {
				d := random(seed)
				p, err := newPair(d, d, seed, model.Options{
					KeepInit: seed%2 == 0,
				})
				if err == nil {
					err = p.run(24)
				}
				if ignorable(err) {
					skipped++
				} else if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				if p != nil {
					count[p.m.Encoding]++
					defined += p.defined
					unknown += p.unknown
				}
			}
			t.Logf("%d Cycle, %d Instant, %d cut short, %d defined "+
				"and %d unknown bits", count[model.Cycle],
				count[model.Instant], skipped, defined, unknown)
			if defined == 0 || skipped*2 > int(seeds) {
				t.Error("too little was compared")
			}
			if name == "period" && count[model.Cycle] < int(seeds)/2 {
				t.Error("too few designs have the Cycle encoding")
			}
		})
	}
}

// period returns a random design that the Cycle encoding is for: one
// edge of the clock, and asynchronous resets that are the port or come
// from registers.
func period(seed uint64, c rtltest.Config) *rtl.Design {
	d := rtltest.Random(seed, c)
	r := rtltest.NewRand(seed)
	for _, m := range d.Modules {
		rst := m.Sig(m.FindNet("rst"))
		for i := range m.Cells {
			if x := m.Cells[i].Reg; x != nil {
				x.ClockNeg = false
				if x.Reset == rtl.ResetAsync && !r.Bool(8) {
					x.Rst = rst
				} else if x.Reset == rtl.ResetLoad {
					x.Reset, x.Rst, x.Load = rtl.ResetNone, nil, nil
					x.RstLow = false
				}
			}
			if x := m.Cells[i].Mem; x != nil {
				for j := range x.Reads {
					x.Reads[j].ClockNeg = false
				}
				for j := range x.Writes {
					x.Writes[j].ClockNeg = false
				}
			}
		}
	}
	return d
}

// memories returns a design with one small memory whose ports often meet
// at one word, on edges of one or two clocks.
func memories(seed uint64) *rtl.Design {
	r := rtltest.NewRand(seed)
	x := newDesign()
	clocks := []rtl.Sig{x.clk}
	if r.Bool(2) {
		clocks = append(clocks, x.in("clk2", 1))
	}
	clock := func() (rtl.Sig, bool) {
		return clocks[r.Intn(len(clocks))], r.Bool(4)
	}
	m := rtl.Memory{
		Width: 2, Depth: 2 + r.Intn(3), InitFrom: rtl.InitDecl,
	}
	for a := range m.Depth {
		m.Init = append(m.Init, rtl.Word{Addr: a, Data: r.Const(2, "01")})
	}
	addr := x.in("addr", 2)
	where := func(name string) rtl.Sig {
		if r.Bool(2) {
			return addr
		}
		return x.in(name, 2)
	}
	for i := range 1 + r.Intn(2) {
		w := rtl.WritePort{
			Addr: where(fmt.Sprintf("wa%d", i)),
			Data: x.in(fmt.Sprintf("wd%d", i), 2),
			En:   x.in(fmt.Sprintf("we%d", i), 2),
		}
		w.Clock, w.ClockNeg = clock()
		m.Writes = append(m.Writes, w)
	}
	for i := range 1 + r.Intn(2) {
		p := rtl.ReadPort{
			Addr: where(fmt.Sprintf("ra%d", i)),
			Data: x.Net(fmt.Sprintf("q%d", i), 2),
			Init: r.Const(2, "01"),
		}
		p.Clock, p.ClockNeg = clock()
		for _, w := range m.Writes {
			c := rtl.Collision(r.Intn(3))
			if c == rtl.ReadNew && (p.ClockNeg != w.ClockNeg ||
				!p.Clock.Same(w.Clock)) {
				c = rtl.ReadOld
			}
			p.Collide = append(p.Collide, c)
		}
		if r.Bool(2) {
			p.En = x.in(fmt.Sprintf("re%d", i), 1)
		}
		if r.Bool(3) {
			p.Rst = x.in(fmt.Sprintf("rr%d", i), 1)
			p.Value = r.Const(2, "01")
		}
		m.Reads = append(m.Reads, p)
	}
	x.Memory("ram", m)
	return x.d
}
