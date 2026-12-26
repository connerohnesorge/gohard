// Package nettrace runs the RTL IR, or a netlist mapped from it, with
// the inputs of a recorded simulation and writes what it does as a
// native trace (#75), so that `gohard trace diff` compares the two.
//
// The trace has source netlist-sim. Its signals have the paths of the
// VHDL simulation. They are std_logic or std_logic_vector whatever they
// were in VHDL, as a bit of a netlist may be unknown; name records have
// the codes of enumerations. The process of a signal has the source of
// the cells that drive it.
//
// If each clock has edges at equal distances the trace is sampled: a
// stream for each clock, with the values just before its edges, which
// are what a register loads and what `trace diff --clock` compares. A
// design without such clocks gets a trace in event time, with the
// settled values of each time step.
package nettrace

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Options says how Record runs a design.
type Options struct {
	// DUT is the path of the instance in the stimulus whose inputs
	// drive the design; the signals of the new trace are below it.
	DUT string
	// Models is cycle.Options.Models, for a mapped netlist.
	Models func(*rtl.Instance) (*rtl.Module, error)
	// Inputs are the files the design was made from. Record sorts them.
	Inputs []trace.Input
	// Texts gives the texts of the files for the places of the drivers;
	// nil leaves them out.
	Texts rtl.Texts
}

// A Report says what a trace could not have.
type Report struct {
	// Event says why the trace is in event time, "" if it is sampled.
	Event string
	// Skipped are the signals that no std_logic_vector can show as the
	// trace of a simulation has them, such as arrays of integers.
	Skipped []string
	// Quiet is when the last signal of the stimulus changes, if it takes
	// longer from there to its end than ever between two changes, else 0:
	// a text trace that was cut off between two lines looks so.
	Quiet trace.Time
	// Together are the inputs that change in the same delta cycle as a
	// clock edge or before it, but at the same time. The registers of
	// the VHDL load the new value and those of the netlist the old one
	// (docs/semantics.md, Q4).
	Together []string
}

const (
	logicType  = "std_logic"
	vectorType = "std_logic_vector"
)

// signal is one signal of the new trace.
type signal struct {
	path  string
	sig   rtl.Sig
	as    *rtl.Type
	dir   trace.Dir
	clock rtl.NetID // of its stream
	srcs  []rtl.Span
	in    bool // set by the stimulus
}

// A clock is a net that registers use.
type clock struct {
	net     rtl.NetID
	path    string
	falling bool // no register uses the rising edge
	edges   []edge
}

type edge struct {
	step int
	at   trace.Time
}

type recorder struct {
	o       Options
	t       *trace.Trace
	d       *rtl.Design
	m       *rtl.Module
	res     *rtl.Resolver
	placed  map[string][]rtl.Span // of the instances with a model
	signals []signal
	clocks  []*clock
	rep     Report
}

// Record returns the trace of the top of d under the stimulus t.
func Record(t *trace.Trace, d *rtl.Design, o Options) (*trace.Trace,
	*Report, error,
) {
	if t.Header.Sampled() {
		// Its clocks are streams, not signals.
		return nil, nil, errors.New("the stimulus is a sampled trace; " +
			"it takes one of a simulation")
	}
	p, err := cycle.Compile(d, d.Top, cycle.Options{Models: o.Models})
	if err != nil {
		return nil, nil, err
	}
	r := &recorder{o: o, t: t, d: p.Design(), m: p.Module()}
	r.res = rtl.NewResolver(r.m)
	if o.Models != nil && o.Texts != nil {
		if err := r.instances(d); err != nil {
			return nil, nil, err
		}
	}
	r.findSignals()
	if len(r.signals) == 0 {
		return nil, nil, errors.New("the design has no signal that a " +
			"trace can show")
	}
	r.findClocks()
	if err := r.findEdges(p); err != nil {
		return nil, nil, err
	}
	out, err := r.record(p)
	if err != nil {
		return nil, nil, err
	}
	var last, longest trace.Time
	for i := range t.Changes {
		at := t.Changes[i].Time
		longest, last = max(longest, at-last), at
	}
	if t.Header.End-last > longest {
		r.rep.Quiet = last
	}
	return out, &r.rep, nil
}

// findSignals lists the named nets and aliases, records by field.
func (r *recorder) findSignals() {
	dirs := map[rtl.NetID]trace.Dir{}
	for _, x := range r.m.Ports {
		dirs[x.Net] = map[rtl.Dir]trace.Dir{rtl.In: trace.In,
			rtl.Out: trace.Out, rtl.InOut: trace.Inout}[x.Dir]
	}
	drivers := r.drivers()
	taken := map[string]bool{}
	add := func(name string, s rtl.Sig, typ string, dir trace.Dir) {
		for _, seg := range trace.SplitPath(name) {
			// Synthesis makes names with a $, which VHDL has only in
			// extended identifiers.
			if !strings.HasPrefix(seg, `\`) &&
				strings.Contains(seg, "$") {
				return
			}
		}
		r.split(r.o.DUT+"."+strings.ToLower(name), s, r.d.Type(typ),
			func(x signal) {
				if taken[x.path] {
					return
				}
				taken[x.path] = true
				x.dir, x.in = dir, dir == trace.In
				x.srcs = r.sources(x.sig, drivers)
				r.signals = append(r.signals, x)
			})
	}
	for i := range r.m.Nets {
		if n := &r.m.Nets[i]; n.Name != "" {
			id := rtl.NetID(i)
			add(n.Name, r.m.Sig(id), n.Type,
				cmp.Or(dirs[id], trace.Internal))
		}
	}
	for _, a := range r.m.Aliases {
		add(a.Path, a.Sig, a.Type, trace.Internal)
	}
	slices.SortFunc(r.signals, func(a, b signal) int {
		return cmp.Compare(a.path, b.path)
	})
	slices.Sort(r.rep.Skipped)
}

// split calls f for s or, if it is a record, for each of its fields.
func (r *recorder) split(path string, s rtl.Sig, as *rtl.Type,
	f func(signal),
) {
	w := s.Width()
	switch {
	case w == 0:
		return
	case as == nil:
	case as.Kind == rtl.RecordType:
		hi := w
		for _, x := range as.Fields {
			t := r.d.Type(x.Type)
			if t == nil {
				return
			}
			hi -= t.Width
			r.split(path+"."+strings.ToLower(x.Name),
				s.Slice(hi, t.Width), t, f)
		}
		return
	case as.Kind == rtl.ArrayType:
		if e := r.d.Type(as.Elem); e != nil && e.Width != 1 ||
			e != nil && e.Kind == rtl.IntType {
			r.rep.Skipped = append(r.rep.Skipped, path)
			return
		}
	}
	f(signal{path: path, sig: s, as: as})
}

// drivers maps each net to the cell that drives it.
func (r *recorder) drivers() map[rtl.NetID]*rtl.Cell {
	out := map[rtl.NetID]*rtl.Cell{}
	for i := 1; i < len(r.m.Cells); i++ {
		c := &r.m.Cells[i]
		if c.Kind != rtl.NoKind {
			c.Outputs(func(_ string, id rtl.NetID) { out[id] = c })
		}
	}
	return out
}

// instances notes the places of the instances of primitives: the cells
// of their models have none.
func (r *recorder) instances(d *rtl.Design) error {
	flat, err := rtl.Flatten(d, d.Top, 1<<24)
	if err != nil {
		return err
	}
	r.placed = map[string][]rtl.Span{}
	for _, c := range flat.Module(flat.Top).Cells {
		if c.Inst != nil {
			r.placed[c.Name] = c.Srcs
		}
	}
	return nil
}

// place returns where a cell comes from.
func (r *recorder) place(c *rtl.Cell) []rtl.Span {
	for n := c.Name; len(c.Srcs) == 0 && n != ""; {
		if s, ok := r.placed[n]; ok {
			return s
		}
		n = n[:max(0, strings.LastIndexByte(n, '.'))]
	}
	return c.Srcs
}

func (r *recorder) sources(s rtl.Sig,
	drivers map[rtl.NetID]*rtl.Cell,
) []rtl.Span {
	var out []rtl.Span
	for _, x := range r.res.Sig(s) {
		if c := drivers[x.Net]; c != nil {
			for _, src := range r.place(c) {
				if !slices.Contains(out, src) {
					out = append(out, src)
				}
			}
		}
	}
	return out
}

// findClocks lists the clocks and gives each signal the one of the
// registers it comes from; a signal that comes from none has the first.
func (r *recorder) findClocks() {
	named := map[rtl.SigBit]string{}
	for i := range r.signals {
		if x := &r.signals[i]; x.sig.Width() == 1 {
			b := r.res.Bit(x.sig.Bits()[0])
			// The port of the design, whose path is the shortest.
			if old, ok := named[b]; !ok || len(x.path) < len(old) {
				named[b] = x.path
			}
		}
	}
	found := map[rtl.NetID]*clock{}
	of := map[rtl.NetID]rtl.NetID{} // the clock of what drives a net
	use := func(s rtl.Sig, neg bool, y rtl.NetID) {
		if s.Width() != 1 {
			return
		}
		b := r.res.Bit(s.Bits()[0])
		if b.Net == 0 || r.m.Nets[b.Net].Width != 1 {
			return
		}
		c := found[b.Net]
		if c == nil {
			c = &clock{net: b.Net, path: named[b], falling: true}
			if c.path == "" {
				c.path = r.o.DUT + "." + r.m.Nets[b.Net].Name
			}
			found[b.Net] = c
		}
		c.falling = c.falling && neg
		if _, ok := of[y]; !ok {
			of[y] = b.Net
		}
	}
	cells := r.drivers()
	for i := 1; i < len(r.m.Cells); i++ {
		c := &r.m.Cells[i]
		if c.Kind == rtl.Dff {
			use(c.Reg.Clock, c.Reg.ClockNeg, c.Y)
		}
		if c.Mem == nil {
			continue
		}
		for _, x := range c.Mem.Reads {
			use(x.Clock, x.ClockNeg, x.Data)
		}
		for _, x := range c.Mem.Writes {
			for _, y := range c.Mem.Reads {
				use(x.Clock, x.ClockNeg, y.Data)
			}
		}
	}
	for _, n := range slices.Sorted(maps.Keys(found)) {
		r.clocks = append(r.clocks, found[n])
	}
	slices.SortStableFunc(r.clocks, func(a, b *clock) int {
		return cmp.Compare(a.path, b.path)
	})
	if len(r.clocks) < 2 {
		return
	}
	// The logic behind a register has its clock: the nearest one.
	for i := range r.signals {
		x := &r.signals[i]
		seen := map[rtl.NetID]bool{}
		var next []rtl.NetID
		visit := func(s rtl.Sig) {
			for _, y := range r.res.Sig(s) {
				if y.Net != 0 && !seen[y.Net] {
					seen[y.Net] = true
					next = append(next, y.Net)
				}
			}
		}
		visit(x.sig)
		for len(next) > 0 && x.clock == 0 {
			n := next[0]
			next = next[1:]
			if c, ok := of[n]; ok {
				x.clock = c
			} else if c := cells[n]; c != nil {
				c.Inputs(func(_ string, s *rtl.Sig) { visit(*s) })
			}
		}
	}
}

// findEdges runs the design once to know when its clocks have edges, and
// drops the clocks if a stream cannot show them.
func (r *recorder) findEdges(p *cycle.Program) error {
	if len(r.clocks) == 0 {
		r.rep.Event = "the design has no clock"
		return nil
	}
	s, err := Bind(r.t, r.o.DUT, p)
	if err != nil {
		return err
	}
	m := p.New()
	r.rep.Together = s.together(r.clocks)
	last := make([]rtl.Const, len(r.clocks))
	err = s.Run(m, false, func(n int, at trace.Time) error {
		for i, c := range r.clocks {
			from, to := rtl.Const("0"), rtl.Const("1")
			if c.falling {
				from, to = to, from
			}
			v := m.Get(c.net)
			if last[i] == from && v == to {
				c.edges = append(c.edges, edge{n, at})
			}
			last[i] = v
		}
		return nil
	})
	if err != nil {
		return err
	}
	r.clocks = slices.DeleteFunc(r.clocks, func(c *clock) bool {
		return len(c.edges) == 0
	})
	if len(r.clocks) == 0 {
		r.rep.Event = "no clock has an edge"
	}
	for _, c := range r.clocks {
		st := c.stream()
		for i, e := range c.edges {
			if st.At(uint64(i)) != e.at {
				r.rep.Event = fmt.Sprintf("the edges of %s are not at "+
					"equal distances", c.path)
				r.clocks = nil
				return nil
			}
		}
	}
	return nil
}

func (c *clock) stream() trace.Stream {
	s := trace.Stream{Name: c.path, Offset: c.edges[0].at, Period: 1}
	if len(c.edges) > 1 {
		s.Period = c.edges[1].at - s.Offset
	} else if s.Offset > 0 {
		s.Period = s.Offset
	}
	return s
}

// record runs the design again and writes the trace.
func (r *recorder) record(p *cycle.Program) (*trace.Trace, error) {
	h := trace.Header{Testbench: r.t.Header.Testbench,
		Seed: r.t.Header.Seed, Source: trace.NetlistSim,
		NonReproducible: r.t.Header.NonReproducible,
		Inputs:          slices.Clone(r.o.Inputs)}
	slices.SortFunc(h.Inputs, func(a, b trace.Input) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Name, b.Name))
	})
	of := map[int][]int{} // the signals of each stream
	for i, c := range r.clocks {
		h.Streams = append(h.Streams, c.stream())
		of[i] = nil
	}
	for i := range r.signals {
		k := max(0, slices.IndexFunc(r.clocks, func(c *clock) bool {
			return c.net == r.signals[i].clock
		}))
		of[k] = append(of[k], i)
	}
	rec := trace.NewRecorder(nil)
	if err := rec.Begin(h, r.declare(of)); err != nil {
		return nil, err
	}
	m := p.New()
	last := make([]rtl.Const, len(r.signals))
	write := func(at trace.Time, signals []int) error {
		for _, i := range signals {
			x := &r.signals[i]
			v := m.Probe(x.sig)
			if v == last[i] {
				continue
			}
			last[i] = v
			c := trace.Change{Time: at, Signal: i, Value: value(v),
				Process: i + 1, Modeled: x.in}
			if err := rec.Change(c); err != nil {
				return err
			}
		}
		return nil
	}
	s, err := Bind(r.t, r.o.DUT, p)
	if err != nil {
		return nil, err
	}
	done := make([]int, len(r.clocks))
	err = s.Run(m, false, func(n int, at trace.Time) error {
		if len(r.clocks) == 0 {
			return write(at, of[0])
		}
		// The values now are those before an edge in the next step.
		for i, c := range r.clocks {
			if k := done[i]; k < len(c.edges) && c.edges[k].step == n+1 {
				done[i]++
				if err := write(c.edges[k].at, of[i]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := rec.End(r.t.Header.End); err != nil {
		return nil, err
	}
	return rec.Trace()
}

// value is an IR value as the trace has it.
func value(v rtl.Const) trace.Value {
	s := strings.ToUpper(string(v))
	if len(s) == 1 {
		return trace.LogicValue(s[0])
	}
	return trace.Vector(s)
}

// declare returns the declarations of the trace, of[i] being the signals
// of stream i.
func (r *recorder) declare(of map[int][]int) trace.Design {
	d := trace.Design{Types: []trace.Type{
		{Name: logicType, Kind: trace.Logic},
		{Name: vectorType, Kind: trace.Array, Elem: logicType},
	}}
	stream := make([]int, len(r.signals))
	for _, k := range slices.Sorted(maps.Keys(of)) {
		for _, i := range of[k] {
			stream[i] = k
		}
	}
	// The scopes above and in the design that the stimulus knows.
	for _, s := range r.t.Scopes {
		if s.Path == r.o.DUT || trace.InScope(s.Path, []string{r.o.DUT}) ||
			trace.InScope(r.o.DUT, []string{s.Path}) {
			d.Scopes = append(d.Scopes, s)
		}
	}
	for i := range r.signals {
		x := &r.signals[i]
		s := trace.Signal{Path: x.path, Type: logicType, Dir: x.dir,
			Stream: stream[i]}
		if w := x.sig.Width(); w > 1 {
			s.Type, s.Left, s.Downto = vectorType, int64(w-1), true
			if x.as != nil && x.as.Kind == rtl.ArrayType {
				s.Left, s.Right = x.as.Left, x.as.Right
				s.Downto = x.as.Downto
			}
		}
		d.Signals = append(d.Signals, s)
		p := trace.Process{Path: x.path, Modeled: x.in}
		if r.o.Texts != nil && !x.in {
			p.Src = r.d.Src(x.srcs, r.o.Texts)
		}
		d.Processes = append(d.Processes, p)
		if x.as != nil && x.as.Kind == rtl.EnumType {
			d.Names = append(d.Names, codes(x))
		}
	}
	return d
}

// codes is the name record of a signal of an enumeration type.
func codes(x *signal) trace.NameMap {
	n := trace.NameMap{Signal: x.path, RTL: x.path}
	for _, l := range x.as.Literals {
		n.Codes = append(n.Codes, trace.Code{
			Value: strings.ToUpper(string(l.Code)), RTL: l.Name})
	}
	slices.SortFunc(n.Codes, func(a, b trace.Code) int {
		return cmp.Compare(a.Value, b.Value)
	})
	return n
}
