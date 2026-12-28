package prove

import (
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// period is the time between two samples of a witness, 10 ns. It is
// arbitrary.
const period trace.Time = 10_000_000

// A Witness is a run of the model as a trace of the design.
type Witness struct {
	Trace *trace.Trace
	// Samples is the number of samples of a step of the model, and
	// Steps the number of steps.
	Samples, Steps int
	// Hidden are values that the run needs and no trace can give to a
	// simulation, such as the first value of a variable.
	Hidden []string
	idle   bool // see StepOf
}

// StepOf returns the step of the model that contains a sample.
func (w *Witness) StepOf(sample uint64) int {
	if w.idle && sample > 0 {
		sample-- // the falling edge is the end of a step
	}
	return int(min(sample/uint64(w.Samples), uint64(w.Steps-1)))
}

// The parts of a step of a trace whose samples are instants.
//
// A simulation gives a register the value of an input that changes in
// the same delta cycle as the clock, and the model the one from before
// (docs/semantics.md, Q4). So the clocks change first. An asynchronous
// reset may be active between two edges only: its pulse has a sample.
const (
	partClock = iota // the clocks take their level (Cycle: the idle one)
	partPulse        // everything else changes, resets with their pulse
	partRest         // the resets take the value of the step
	partEdge         // Cycle: the edge comes
	parts
)

// Witness returns the run p.Trace of the model as a trace. job is the
// SHA-256 of what was asked.
func (r *Result) Witness(p *Property, job string, texts rtl.Texts) (
	*Witness, error,
) {
	if p.Trace == nil {
		return nil, errors.New("the property has no run")
	}
	w := &witness{r: r, m: r.Model, top: r.top(), steps: p.Trace.Steps(),
		bus: p.Bus, unknown: p.Unknown,
		types: map[string]trace.Type{}, seen: map[string]bool{}}
	w.values(p)
	w.pick()
	w.ticks = w.ticks || strings.HasSuffix(p.Name, ExampleSuffix)
	out := &Witness{Samples: 1, Steps: w.steps}
	stream := trace.Stream{Name: w.top + "." +
		strings.ToLower(w.m.Clock), Period: period}
	if w.ticks {
		out.Samples, stream.Name = parts, "tick"
	}
	for i := range w.m.Inputs {
		w.input(i)
	}
	for i := range w.m.States {
		w.state(i)
	}
	samples := w.steps * out.Samples
	if out.idle = w.ticks && w.m.Encoding == model.Cycle; out.idle {
		// The last step ends with the falling edge.
		samples++
		for i := range w.sigs {
			s := &w.sigs[i]
			if len(s.at) == 1 {
				continue
			}
			s.at = append(s.at, s.at[len(s.at)-1])
			if s.decl.Path == w.top+"."+strings.ToLower(w.m.Clock) {
				s.at[samples-1] = s.at[0]
			}
		}
	}
	h := trace.Header{Testbench: w.top, Source: trace.Formal,
		End: period * trace.Time(samples-1),
		Inputs: []trace.Input{{Kind: trace.InputJob,
			Name: w.top + "." + p.Name, SHA256: job}},
		Streams: []trace.Stream{stream},
		Property: &trace.Property{Verdict: trace.Refuted,
			Name: w.top + "." + p.Name,
			Src:  r.Model.Design.Src(p.Srcs[:min(1, len(p.Srcs))], texts)},
	}
	if p.Cover {
		h.Property.Verdict = trace.Covered
	}
	d := trace.Design{}
	for _, n := range slices.Sorted(maps.Keys(w.types)) {
		d.Types = append(d.Types, w.types[n])
	}
	for _, s := range w.sigs {
		d.Signals = append(d.Signals, s.decl)
	}
	rec := trace.NewRecorder(nil)
	if err := rec.Begin(h, d); err != nil {
		return nil, err
	}
	for k := range samples {
		for i, s := range w.sigs {
			if k > 0 && (len(s.at) == 1 || s.at[k].Equal(s.at[k-1])) {
				continue
			}
			err := rec.Change(trace.Change{Time: period * trace.Time(k),
				Signal: i, Value: s.at[k]})
			if err != nil {
				return nil, err
			}
		}
	}
	if err := w.event(rec, p, h, texts); err != nil {
		return nil, err
	}
	if err := rec.End(h.End); err != nil {
		return nil, err
	}
	out.Trace, w.err = rec.Trace()
	slices.Sort(w.hidden)
	out.Hidden = slices.Compact(w.hidden)
	return out, w.err
}

func (w *witness) event(rec *trace.Recorder, p *Property,
	h trace.Header, texts rtl.Texts,
) error {
	e := trace.Event{Time: h.End, Kind: trace.Assert,
		Severity: trace.Error, Message: p.Message}
	if p.Cover {
		e.Kind, e.Severity = trace.CoverHit, trace.NoSeverity
	}
	loc, ok := Place(w.m.Design, p.Srcs, texts)
	if !ok {
		return nil
	}
	e.File, e.Line = loc.Path, loc.Line
	return rec.Event(e)
}

// Place returns where the first span is in the source.
func Place(d *rtl.Design, srcs []rtl.Span, texts rtl.Texts) (
	rtl.SrcLoc, bool,
) {
	if len(srcs) == 0 {
		return rtl.SrcLoc{}, false
	}
	x := texts(srcs[0].File)
	if x == nil || srcs[0].End > x.Len() {
		return rtl.SrcLoc{}, false
	}
	l := rtl.SrcLoc{Path: d.FilePath(srcs[0].File)}
	l.Line, l.Col = x.LineCol(srcs[0].Start)
	l.EndLine, l.EndCol = x.LineCol(srcs[0].End)
	return l, true
}

func (r *Result) top() string {
	return strings.ToLower(r.Model.Design.Modules[0].Entity)
}

type witness struct {
	r     *Result
	m     *model.Model
	top   string
	steps int
	ticks bool
	// in are the values of the inputs by step, init of the states.
	in     [][]rtl.Const
	init   []rtl.Const
	pulse  map[string]int // input by the bit it pulses
	start  map[string]int // input by the port it is the start of
	clocks map[int]bool   // the inputs that clocks depend on
	types  map[string]trace.Type
	sigs   []signal
	seen   map[string]bool
	hidden []string
	bus    string // the net whose drivers the property is about
	// free: what is added is a net that the design does not drive, or not
	// alone. Its direction says that the outside does.
	free    bool
	unknown bool // see Property.Unknown
	err     error
}

// A signal has one value, or one for each sample.
type signal struct {
	decl trace.Signal
	at   []trace.Value
}

// values reads the run.
func (w *witness) values(p *Property) {
	word := func(vars []ts.Var, bits []ts.Bit, at func(i int) bool,
	) []rtl.Const {
		buf := make([][]byte, len(vars))
		for i, v := range vars {
			buf[i] = []byte(rtl.Uint(w.m.Width(v.Node), 0))
		}
		for i, b := range bits {
			if at(i) {
				buf[b.Var][len(buf[b.Var])-1-b.Bit] = '1'
			}
		}
		out := make([]rtl.Const, len(vars))
		for i := range buf {
			out[i] = rtl.Const(buf[i])
		}
		return out
	}
	for _, in := range p.Trace.Inputs {
		w.in = append(w.in, word(w.m.Inputs, w.r.Bits.InputBits,
			func(i int) bool { return in[i] }))
	}
	w.init = word(w.m.States, w.r.Bits.LatchBits,
		func(i int) bool { return p.Trace.Init[i] })
}

// pick decides whether the trace is sampled at the clock or at
// instants, and finds the clocks and pulses.
func (w *witness) pick() {
	w.ticks = w.m.Encoding == model.Instant
	w.pulse, w.clocks = map[string]int{}, map[int]bool{}
	w.start = map[string]int{}
	for i, v := range w.m.Inputs {
		switch v.Kind {
		case ts.Pulse:
			w.pulse[strings.TrimSuffix(v.Name, ".pulse")] = i
		case ts.Start:
			w.start[strings.TrimSuffix(v.Name, ".start")] = i
		}
	}
	for i, v := range w.m.Inputs {
		if q, ok := w.start[v.Name]; ok {
			w.ticks = w.ticks || w.in[0][q] != w.in[0][i]
		}
		width := w.m.Width(v.Node)
		for b := range width {
			q, ok := w.pulse[ts.BitName(v.Name, b, width)]
			for k := range w.in {
				w.ticks = w.ticks || ok &&
					w.in[k][q][0] != w.in[k][i][width-1-b]
			}
		}
		if v.Name == w.m.Clock {
			w.clocks[i] = true
		}
	}
	m := w.m.Design.Modules[0]
	for i := range m.Cells {
		c := &m.Cells[i]
		falls := c.Reg != nil && c.Kind == rtl.Dff && c.Reg.ClockNeg
		if c.Mem != nil {
			for _, x := range c.Mem.Writes {
				falls = falls || x.ClockNeg
			}
			for _, x := range c.Mem.Reads {
				falls = falls || x.ClockNeg
			}
		}
		w.ticks = w.ticks || falls || c.Kind == rtl.Latch
	}
	for _, i := range w.m.ClockInputs {
		w.clocks[i] = true
	}
}

// input adds the input port, or other source of values, i.
func (w *witness) input(i int) {
	v := &w.m.Inputs[i]
	if v.Kind == ts.Pulse || v.Kind == ts.Start {
		return
	}
	net := w.m.InputNet[i]
	if v.Name == w.m.Clock && !w.ticks {
		return // the stream
	}
	n := w.net(net)
	if v.Kind == ts.Unknown && n != nil && n.Name == w.bus {
		n = nil // its drivers have to show that they differ
	}
	if n == nil || n.Width != w.m.Width(v.Node) {
		w.hide("an unknown value at "+v.Name, i,
			v.Kind != ts.Unknown || w.unknown)
		return
	}
	var at []rtl.Const
	for k := range w.steps {
		x := w.in[k][i]
		if !w.ticks {
			at = append(at, x)
			continue
		}
		at = append(at, w.phases(k, i, x)...)
	}
	w.free = v.Kind == ts.Unknown
	w.add(n, at)
	w.free = false
}

// phases returns the values of input i in the samples of step k.
func (w *witness) phases(k, i int, x rtl.Const) []rtl.Const {
	v := &w.m.Inputs[i]
	if w.m.Encoding == model.Cycle && v.Name == w.m.Clock {
		return []rtl.Const{"0", "0", "0", "1"}
	}
	old := x
	if k > 0 && !w.clocks[i] {
		old = w.in[k-1][i]
	}
	pulse := []byte(x)
	for b := range pulse {
		q, ok := w.pulse[ts.BitName(v.Name, b, len(pulse))]
		if ok {
			pulse[len(pulse)-1-b] = w.in[k][q][0]
		}
	}
	if k == 0 {
		old = rtl.Const(pulse)
		if q, ok := w.start[v.Name]; ok {
			old = w.in[0][q]
		}
	}
	return []rtl.Const{old, rtl.Const(pulse), x, x}
}

// state adds the first value of state i if the run chose it.
func (w *witness) state(i int) {
	v := &w.m.States[i]
	if v.Init.Defined() {
		return
	}
	n := w.net(w.m.StateNet[i])
	if n != nil {
		if _, ok := n.Attr(rtl.AttrSample); ok {
			return // the model never reads it: see rtl.AttrSample
		}
		w.add(n, []rtl.Const{w.init[i]})
		return
	}
	w.hidden = append(w.hidden, "the first value of "+v.Name)
}

// hide records a value that only the model has. One that the run does not
// need counts too if it is not always 0.
func (w *witness) hide(what string, i int, needed bool) {
	for k := range w.in {
		if needed || strings.Contains(string(w.in[k][i]), "1") {
			w.hidden = append(w.hidden, what)
			return
		}
	}
}

func (w *witness) net(id rtl.NetID) *rtl.Net {
	if id == 0 {
		return nil
	}
	return w.m.Design.Modules[0].Net(id)
}

// add declares the signal of net n, or those of its record fields.
func (w *witness) add(n *rtl.Net, at []rtl.Const) {
	dir := trace.Internal
	if w.free {
		dir = trace.Inout
	}
	for _, p := range w.m.Design.Modules[0].Ports {
		if w.net(p.Net) == n && p.Dir == rtl.In {
			dir = trace.In
		} else if w.net(p.Net) == n && p.Dir == rtl.InOut {
			dir = trace.Inout
		}
	}
	path := w.top + "." + strings.ToLower(n.Name)
	if !w.part(path, dir, w.m.Design.Type(n.Type), at) {
		w.hidden = append(w.hidden, "the value of "+n.Name)
	}
}

func (w *witness) part(path string, dir trace.Dir, t *rtl.Type,
	at []rtl.Const,
) bool {
	if t == nil || t.Width != len(at[0]) || w.seen[path] {
		return false
	}
	if t.Kind == rtl.RecordType {
		ok, from := true, 0
		for _, f := range t.Fields {
			ft := w.m.Design.Type(f.Type)
			if ft == nil {
				return false
			}
			sub := make([]rtl.Const, len(at))
			for i, x := range at {
				sub[i] = x[from : from+ft.Width]
			}
			from += ft.Width
			ok = w.part(path+"."+strings.ToLower(f.Name), dir, ft,
				sub) && ok
		}
		return ok
	}
	s := signal{decl: trace.Signal{Path: path, Dir: dir}}
	elem := t
	if t.Kind == rtl.ArrayType {
		if elem = w.m.Design.Type(t.Elem); elem == nil ||
			elem.Kind == rtl.ArrayType || elem.Kind == rtl.RecordType ||
			t.Elems() == 0 || elem.Width == 0 {
			return false
		}
		s.decl.Left, s.decl.Right = t.Left, t.Right
		s.decl.Downto = t.Downto
	}
	s.decl.Type = w.declare(elem)
	if t.Kind == rtl.ArrayType {
		name := base(t.Name)
		if name == s.decl.Type {
			name += "_array"
		}
		if x, ok := w.types[name]; ok && x.Elem != s.decl.Type {
			name += "_of_" + s.decl.Type
		}
		w.types[name] = trace.Type{Name: name, Kind: trace.Array,
			Elem: s.decl.Type}
		s.decl.Type = name
	}
	for _, x := range at {
		v, ok := value(t, elem, x)
		if !ok {
			return false
		}
		s.at = append(s.at, v)
	}
	w.seen[path] = true
	w.sigs = append(w.sigs, s)
	return true
}

// base is the simple name of a type.
func base(name string) string {
	name, _, _ = strings.Cut(name, "$")
	return name[strings.LastIndexByte(name, '.')+1:]
}

// declare returns the name of the trace type of a scalar.
func (w *witness) declare(t *rtl.Type) string {
	x := trace.Type{Name: base(t.Name)}
	switch t.Kind {
	case rtl.LogicType:
		x = trace.Type{Name: "std_ulogic", Kind: trace.Logic}
	case rtl.BitType:
		x = trace.Type{Name: "bit", Kind: trace.Enum,
			Literals: []string{"'0'", "'1'"}}
	case rtl.EnumType:
		x.Kind = trace.Enum
		for _, l := range t.Literals {
			x.Literals = append(x.Literals, l.Name)
		}
	default:
		x.Kind, x.Low, x.High = trace.Integer, t.Low, t.High
	}
	for n := 2; ; n++ {
		y, ok := w.types[x.Name]
		if !ok {
			break
		}
		if y.Kind == x.Kind && y.Low == x.Low && y.High == x.High &&
			slices.Equal(y.Literals, x.Literals) {
			return x.Name
		}
		x.Name = base(t.Name) + "_" + strconv.Itoa(n)
	}
	w.types[x.Name] = x
	return x.Name
}

func value(t, elem *rtl.Type, c rtl.Const) (trace.Value, bool) {
	if t.Kind == rtl.ArrayType {
		var v trace.Value
		for i := 0; i < len(c); i += elem.Width {
			x, ok := value(elem, elem, c[i:i+elem.Width])
			if !ok {
				return v, false
			}
			v.Elems = append(v.Elems, x)
		}
		return v, true
	}
	switch t.Kind {
	case rtl.LogicType:
		return trace.LogicValue(c[0]), true
	case rtl.BitType:
		return trace.Int(int64(c[0] - '0')), true
	case rtl.EnumType:
		for i, l := range t.Literals {
			if l.Code == c {
				return trace.Int(int64(i)), true
			}
		}
		return trace.Value{}, false
	}
	if len(c) > 64 {
		return trace.Value{}, false
	}
	u, err := strconv.ParseUint(string(c), 2, 64)
	if err != nil {
		return trace.Value{}, len(c) == 0
	}
	n := int64(u)
	if t.Low < 0 && len(c) < 64 && c[0] == '1' {
		n -= 1 << len(c)
	}
	return trace.Int(n), n >= t.Low && n <= t.High
}
