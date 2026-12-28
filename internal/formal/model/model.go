package model

import (
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
)

// Reset says how the reset inputs behave.
type Reset uint8

const (
	// ResetFirst is active first, then free like every other input.
	ResetFirst Reset = iota
	// ResetOnce is active first, for as long as it has to be or longer,
	// then never again.
	ResetOnce
	// ResetFree is free from the start; nothing is inferred.
	ResetFree
)

// Clocking is the encoding of time.
type Clocking uint8

// The encodings; see the package documentation. Auto is Cycle where
// that loses nothing.
const (
	Auto Clocking = iota
	Cycle
	Instant
)

// Options says what a proof may take for granted. The zero value takes
// nothing for granted that docs/semantics.md does not.
type Options struct {
	// Models gives the behaviour of units without a body, as for
	// cycle.Options. The outputs of one without a model are free.
	Models func(*rtl.Instance) (*rtl.Module, error)
	// KeepInit starts registers and memories at their declared values:
	// the target loads them. FreeLatches leaves those of latches free
	// all the same, for a target whose latches cannot be loaded, and
	// FreeImplied those that no declaration writes but only the type
	// gives (rtl.AttrImplied), which some synthesizers drop.
	KeepInit, FreeLatches, FreeImplied bool

	// Still leaves out the runs in which an input of an asynchronous
	// reset changes at the same moment as a clock edge, and those in which
	// one is only active until the signals have their values at time 0.
	// They matter if Model.Still or Model.Begin is not empty.
	Still bool

	Reset    Reset
	Clocking Clocking
	// Watch are nets that become outputs of the system: their values in
	// the state the properties are read in.
	Watch []string
	// Limit bounds the nodes of the system and the objects of the flat
	// design, MemBits the bits of memory; a memory beyond it is not
	// modelled, and reading it gives any value. 0 is the default.
	Limit, MemBits int
}

// The defaults of Options.
const (
	DefaultLimit   = 1 << 22
	DefaultMemBits = 1 << 16
)

// Prop describes the property of System.Props with the same index.
type Prop struct {
	Name string
	Kind rtl.Kind // Assert or Cover
	Srcs []rtl.Span
	// Edge: the property is about the clock edge of the step it is
	// reached in. Else it is about the settled state of that step.
	Edge bool
	// Assumed: it is an assumption of an instance, which the design
	// around it has to meet.
	Assumed bool
	// Bus is the net of a property that no source has: no two enabled
	// drivers of the net differ.
	Bus string
	// Settles: it says that registers which clock or reset each other
	// in a loop come to rest. Unless it is proved no other property is.
	Settles bool
	// Live is the index in System.Justice of the infinite violations of
	// an assertion, -1 if it has none. Unless both are proved it is not.
	Live int
	Meta rtl.Meta // of the cell
}

// ResetInput is a reset that was found.
type ResetInput struct {
	Net string // the port
	// Name is the bit in the source, such as "ctl.rst", and Named says
	// that it is called a reset.
	Name  string
	Named bool
	Bit   int
	Low   bool // active low
}

// Model is a design as a transition system.
type Model struct {
	*ts.System
	Design *rtl.Design // flat
	// Encoding is Cycle or Instant, and Clock the clock of a Cycle one.
	Encoding Clocking
	Clock    string
	// Early: a latch reads an input, or a register that another register
	// clocks samples one.
	// If that changes together with the first clock it is seen at once,
	// which the samples of a trace cannot say.
	Early bool
	// ClockInputs are the inputs that clocks depend on.
	ClockInputs []int
	// Props has an entry for each property. The last property of the
	// system has none: it is Alive.
	PropInfo []Prop
	// Alive is the index of a cover target that is hit once the reset
	// is over. If nothing reaches it the assumptions contradict each
	// other or the reset, and no other result means anything.
	Alive int
	// Assumes is the number of assumptions of the source, and Ticks are
	// the clock edges that a run without an end has again and again.
	Assumes int
	Ticks   []ts.Named
	// Resets are the inputs that are active first, for ResetSteps clock
	// edges.
	Resets []ResetInput
	// Clears are inputs that clear registers at a clock edge but are not
	// called a reset: they are like any other input.
	Clears     []ResetInput
	ResetSteps int
	// Still are the asynchronous reset inputs for which it matters if
	// they change at the very moment of a clock edge or next to it. If
	// a register samples one it sees the old value then, and what the
	// input resets the new one. An assumption may tie one to others.
	Still []string
	// Begin are the registers and latches that may change at time 0 while
	// the signals do not have their values yet: see builder.starts.
	Begin []string
	// Flickers are the registers whose asynchronous reset may be active for
	// a moment in a simulation only: see builder.flickers.
	Flickers []string
	// Free are the memories that are not modelled.
	Free []string
	// InputNet and StateNet give the net behind an input and a state,
	// 0 if there is none; WordOf the memory cell and address.
	InputNet, StateNet []rtl.NetID
	WordOf             map[int]Word
}

// Word is a word of a memory.
type Word struct {
	Cell rtl.CellID
	Addr int
}

// ErrPad is returned for a design with an inout port that it drives and
// that also clocks or resets a register or feeds a latch. Such a pad can
// change while the design settles, and a model has one value per step.
var ErrPad = errors.New("an inout port that the design drives clocks " +
	"or resets a register or feeds a latch")

// errCycle says that the Cycle encoding would lose behaviour.
var errCycle = errors.New("the design needs the Instant encoding")

// Build returns the model of the module top of d, which must be valid.
func Build(d *rtl.Design, top string, o Options) (*Model, error) {
	if o.Limit <= 0 {
		o.Limit = DefaultLimit
	}
	if o.MemBits <= 0 {
		o.MemBits = DefaultMemBits
	}
	p, err := cycle.Compile(d, top, cycle.Options{
		Models: o.Models, Limit: o.Limit,
	})
	if err != nil {
		return nil, err
	}
	flat := p.Design().Modules[0]
	if id := flat.LostWatcher(); id != 0 {
		return nil, fmt.Errorf("internal error: a register that watches "+
			"%s was lost", flat.Cell(id).Name)
	}
	outer := map[string]bool{}
	for _, c := range d.Module(top).Cells {
		outer[c.Name] = true
	}
	var m *Model
	err = ts.Guard(func() error {
		// The first builder is only asked what the design reads.
		b := newBuilder(p.Design(), o, outer)
		pl := b.plan()
		if pl.pad {
			return ErrPad
		}
		if o.Clocking != Instant && pl.cycle {
			var err error
			x := newBuilder(p.Design(), o, outer)
			x.never()
			x.capped = pl.capped
			m, err = x.cycle(pl)
			if err == nil || !errors.Is(err, errCycle) {
				return err
			}
		}
		if o.Clocking == Cycle {
			return errCycle
		}
		x := newBuilder(p.Design(), o, outer)
		x.never()
		x.capped = pl.capped
		m = x.instant(pl)
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, x := range m.PropInfo {
		_, strong := x.Meta.Attr(rtl.AttrStrong)
		if strong && x.Kind == rtl.Assert && x.Live < 0 {
			return nil, fmt.Errorf("the net %s%s is missing", x.Name,
				rtl.AliveSuffix)
		}
	}
	return m, nil
}

// element is a register or the output register of a read port.
type element struct {
	cell    rtl.CellID
	read    int // the read port, -1 for a register
	net     rtl.NetID
	dom     int
	init    rtl.Const // with x where it is free
	restart bool
	sample  bool // rtl.AttrSample
}

// domain is one edge of one clock bit; -1 is a constant clock.
type domain struct {
	sig  rtl.Sig
	neg  bool
	cell rtl.CellID // the first cell it clocks
}

type builder struct {
	s     *ts.System
	o     Options
	d     *rtl.Design
	m     *rtl.Module
	outer map[string]bool // the cells of the top itself
	out   *Model

	drv      []driver
	assign   [][]rtl.SigBit
	assigned int // bits of all assignments
	tris     map[rtl.NetID][]triDriver
	groups   [][]rtl.NetID // nets that depend on each other
	forms    [][][]ts.Node // by group: see frame.group
	elems    []element
	latches  []rtl.CellID
	mems     []rtl.CellID
	memOf    map[rtl.CellID]int
	props    []rtl.CellID
	doms     []domain
	domOf    map[domKey]int
	frees    map[freeKey]ts.Node
	released map[bit]ts.Node  // ResetOnce: see reset
	own      map[int]ownReset // by element: see choose
	mixers   map[string]*mixer
	names    map[string]int
	looped   map[int]bool // the inputs that are values of loops

	capped    bool // see plan
	unsettled []ts.Node
	// samples: there are elements with sample. first is 1 in the first
	// step, if the encoding has a use for it.
	samples bool
	first   ts.Node

	// in, regs, hold and words are the inputs and states. begin is regs
	// except that a sample has its first value in the first step.
	in, regs, hold []ts.Node
	begin          []ts.Node
	words          [][]ts.Node
}

type domKey struct {
	r   ref
	neg bool
}

func newBuilder(d *rtl.Design, o Options,
	outer map[string]bool,
) *builder {
	m := d.Modules[0]
	b := &builder{
		s: ts.New(o.Limit), o: o, d: d, m: m, outer: outer,
		drv:    make([]driver, len(m.Nets)),
		assign: make([][]rtl.SigBit, len(m.Nets)),
		tris:   map[rtl.NetID][]triDriver{},
		memOf:  map[rtl.CellID]int{}, domOf: map[domKey]int{},
		frees: map[freeKey]ts.Node{}, released: map[bit]ts.Node{},
		own:    map[int]ownReset{},
		mixers: map[string]*mixer{},
		names:  map[string]int{},
		looped: map[int]bool{},
		in:     make([]ts.Node, len(m.Nets)),
	}
	b.out = &Model{System: b.s, Design: d, WordOf: map[int]Word{}}
	b.drivers()
	b.loops()
	b.forms = make([][][]ts.Node, len(b.groups))
	b.variables()
	return b
}

// name returns a name no input or state has yet.
func (b *builder) name(s string) string {
	b.names[s]++
	if n := b.names[s]; n > 1 {
		return b.name(fmt.Sprintf("%s$%d", s, n))
	}
	return s
}

func (b *builder) input(name string, w int, k ts.InputKind,
	srcs []rtl.Span, net rtl.NetID,
) ts.Node {
	b.out.InputNet = append(b.out.InputNet, net)
	return b.s.AddInput(b.name(name), w, k, srcs)
}

func (b *builder) state(name string, init rtl.Const, srcs []rtl.Span,
	net rtl.NetID,
) ts.Node {
	b.out.StateNet = append(b.out.StateNet, net)
	return b.s.AddState(b.name(name), init, srcs)
}

// drivers finds what drives each net.
func (b *builder) drivers() {
	m := b.m
	for i := range m.Nets {
		b.drv[i].loop = -1
		if n := &m.Nets[i]; len(n.Assign) > 0 {
			b.drv[i].kind = byAssign
			b.assigned += n.Width
		} else if n.Tri {
			b.drv[i].kind = byTri
		}
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.In {
			b.drv[p.Net].kind = byInput
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		c, id := &m.Cells[i], rtl.CellID(i)
		at := 0
		c.Buses(func(_ string, bus *rtl.Sig) {
			at = 0
			for _, x := range *bus {
				b.tris[x.Net] = append(b.tris[x.Net], triDriver{
					cell: id, at: x.Lo, from: at, width: x.Width,
					box: c.Inst != nil,
				})
				at += x.Width
			}
		})
		switch {
		case c.Kind == rtl.Dff:
			b.element(element{
				cell: id, read: -1, net: c.Y,
				init: b.power(c.Reg.Init, c.Reg.InitFrom,
					m.Nets[c.Y].Width, m.Nets[c.Y].Meta),
			})
		case c.Kind == rtl.Latch:
			b.drv[c.Y] = driver{
				kind: byLatch, cell: id, idx: len(b.latches), loop: -1,
			}
			b.latches = append(b.latches, id)
		case c.Kind == rtl.Mem:
			b.memOf[id] = len(b.mems)
			b.mems = append(b.mems, id)
			for j := range c.Mem.Reads {
				r := &c.Mem.Reads[j]
				if len(r.Clock) == 0 {
					b.drv[r.Data] = driver{
						kind: byRead, cell: id, idx: j, loop: -1,
					}
					continue
				}
				b.element(element{
					cell: id, read: j, net: r.Data,
					init: b.power(r.Init, r.InitFrom(), c.Mem.Width,
						m.Nets[r.Data].Meta),
				})
			}
		case c.Kind.Property():
			b.props = append(b.props, id)
		case c.Kind.Comb():
			b.drv[c.Y] = driver{kind: byCell, cell: id, loop: -1}
		default:
			c.Outputs(func(_ string, n rtl.NetID) {
				b.drv[n].kind = byInput
			})
		}
	}
	// Clocks are resolved once every driver is known.
	for i := range b.elems {
		e := &b.elems[i]
		c := m.Cell(e.cell)
		if e.read < 0 {
			e.dom = b.domain(c.Reg.Clock, c.Reg.ClockNeg, e.cell)
			continue
		}
		r := &c.Mem.Reads[e.read]
		e.dom = b.domain(r.Clock, r.ClockNeg, e.cell)
	}
	for i, id := range b.mems {
		for j := range m.Cell(id).Mem.Writes {
			b.writeDom(i, j)
		}
	}
}

func (b *builder) element(e element) {
	_, e.restart = b.m.Nets[e.net].Attr(rtl.AttrMonitor)
	if _, ok := b.m.Nets[e.net].Attr(rtl.AttrSample); ok && e.read < 0 {
		e.sample, b.samples = true, true
	}
	b.drv[e.net] = driver{kind: byElem, idx: len(b.elems), loop: -1}
	b.elems = append(b.elems, e)
}

// power returns the first value of a state of w bits: x where a proof
// must not rely on one.
// The value of a reset is a declared one until never.
func (b *builder) power(c rtl.Const, from rtl.InitFrom, w int,
	at rtl.Meta,
) rtl.Const {
	if from == rtl.InitNone || c == "" ||
		from == rtl.InitDecl && !b.loads(at) {
		return rtl.Fill(w, rtl.X)
	}
	return known(c)
}

// loads reports whether hardware starts at the declared value of the
// net or cell with the attributes at.
func (b *builder) loads(at rtl.Meta) bool {
	_, implied := at.Attr(rtl.AttrImplied)
	return b.o.KeepInit && !(implied && b.o.FreeImplied)
}

// never takes the reset value away from the registers, unless the
// target loads it. The reset sequence brings them there itself, but only
// those that it reaches: not one whose enable gates the reset, or whose
// clock stands still meanwhile.
func (b *builder) never() {
	for i := range b.elems {
		e := &b.elems[i]
		n := b.m.Net(e.net)
		_, exact := n.Attr(rtl.AttrExact)
		if exact || e.restart || b.loads(n.Meta) {
			continue
		}
		e.init = rtl.Fill(len(e.init), rtl.X)
		b.s.SetInit(b.regs[i], e.init)
	}
	for i, id := range b.latches {
		n := b.m.Net(b.m.Cell(id).Y)
		if b.o.FreeLatches || !b.loads(n.Meta) {
			b.s.SetInit(b.hold[i], rtl.Fill(n.Width, rtl.X))
		}
	}
}

// powerLatch is power for the latch behind r.
func (b *builder) powerLatch(r *rtl.Reg, w int, m rtl.Meta) rtl.Const {
	if r.InitFrom == rtl.InitDecl && b.o.FreeLatches {
		return rtl.Fill(w, rtl.X)
	}
	return b.power(r.Init, r.InitFrom, w, m)
}

// known returns c with z and - as x.
func known(c rtl.Const) rtl.Const {
	out := []byte(c)
	for i := range out {
		if out[i] != '0' && out[i] != '1' {
			out[i] = 'x'
		}
	}
	return rtl.Const(out)
}

// domain returns the index of a clock edge, -1 if the clock is a
// constant.
func (b *builder) domain(s rtl.Sig, neg bool, cell rtl.CellID) int {
	x := s.Bits()[0]
	var r ref
	if x.Net != 0 {
		r = b.resolve(x.Net, x.Bit)
	}
	if r.net == 0 {
		return -1
	}
	k := domKey{r, neg}
	i, ok := b.domOf[k]
	if !ok {
		i = len(b.doms)
		b.doms = append(b.doms, domain{sig: s, neg: neg, cell: cell})
		b.domOf[k] = i
	}
	return i
}

// loops finds the nets that depend on each other.
func (b *builder) loops() {
	for _, g := range b.m.Order(rtl.NewResolver(b.m)) {
		if !g.Cyclic {
			continue
		}
		var nets []rtl.NetID
		add := func(n rtl.NetID) {
			if !slices.Contains(nets, n) {
				b.drv[n].loop = len(b.groups)
				nets = append(nets, n)
			}
		}
		for _, id := range g.Cells {
			c := b.m.Cell(id)
			switch {
			case c.Mem != nil:
				for _, r := range c.Mem.Reads {
					if len(r.Clock) == 0 {
						add(r.Data)
					}
				}
			case c.Inst != nil:
			default:
				if c.Y != 0 {
					add(c.Y)
				}
			}
			c.Buses(func(_ string, s *rtl.Sig) {
				for _, x := range *s {
					add(x.Net)
				}
			})
		}
		b.groups = append(b.groups, nets)
	}
}

// variables adds the inputs and states of the design.
func (b *builder) variables() {
	m := b.m
	port := map[rtl.NetID]bool{}
	for _, p := range m.Ports {
		if p.Dir != rtl.Out {
			port[p.Net] = true
			n := m.Net(p.Net)
			b.in[p.Net] = b.input(n.Name, n.Width, ts.Port, n.Srcs, p.Net)
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		id, n := rtl.NetID(i), m.Net(rtl.NetID(i))
		if b.drv[i].kind == byInput && !port[id] {
			b.in[id] = b.input(n.Name, n.Width, ts.Box, n.Srcs, id)
		}
	}
	for _, e := range b.elems {
		n := m.Net(e.net)
		b.regs = append(b.regs, b.state(n.Name, e.init, n.Srcs, e.net))
	}
	b.begin = b.regs
	for _, id := range b.latches {
		r, n := m.Cell(id).Reg, m.Net(m.Cell(id).Y)
		b.hold = append(b.hold, b.state(n.Name,
			b.powerLatch(r, n.Width, n.Meta), n.Srcs, m.Cell(id).Y))
	}
	left := b.o.MemBits
	for _, id := range b.mems {
		b.words = append(b.words, b.memory(id, &left))
	}
}

// memory returns the words of a memory: states, or constants if nothing
// writes it, or nil if it has more than the bits that are left.
func (b *builder) memory(id rtl.CellID, left *int) []ts.Node {
	c := b.m.Cell(id)
	x := c.Mem
	if len(x.Writes) > 0 {
		if x.Depth > *left/x.Width {
			b.out.Free = append(b.out.Free, c.Name)
			return nil
		}
		*left -= x.Depth * x.Width
	}
	init := map[int]rtl.Const{}
	for _, w := range x.Init {
		init[w.Addr] = known(w.Data)
	}
	words := make([]ts.Node, x.Depth)
	for a := range words {
		v, ok := init[a]
		if !ok {
			v = rtl.Fill(x.Width, rtl.X)
		}
		name := fmt.Sprintf("%s(%d)", c.Name, a)
		if len(x.Writes) == 0 {
			words[a] = b.constant(v, id, fmt.Sprintf("word%d", a))
			continue
		}
		if !b.loads(c.Meta) {
			v = rtl.Fill(x.Width, rtl.X)
		}
		b.out.WordOf[len(b.s.States)] = Word{id, a}
		words[a] = b.state(name, v, c.Srcs, 0)
	}
	return words
}

// constant returns c, with an unknown value for its x bits.
func (b *builder) constant(c rtl.Const, id rtl.CellID,
	part string,
) ts.Node {
	if c.Defined() {
		return b.s.Const(c)
	}
	ones, unknown := []byte(c), []byte(c)
	for i := range ones {
		if ones[i], unknown[i] = c[i], '0'; c[i] == 'x' {
			ones[i], unknown[i] = '0', '1'
		}
	}
	x := b.free(freeKey{cell: id, part: part}, len(c))
	return b.s.Or(b.s.Const(rtl.Const(ones)),
		b.s.And(x, b.s.Const(rtl.Const(unknown))))
}

// start returns the frame of the present states with inputs in.
func (b *builder) start(in []ts.Node) *frame {
	return b.frame(in, b.begin, b.hold, b.words)
}
