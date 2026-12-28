package replay

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
)

// Plan is a trace bound to a model.
type Plan struct {
	src    *Source
	header trace.Header
	drives []drive
	bySig  [][]int // signal of the trace -> drives
	clocks []clock
	steps  uint64 // of the run
	// The run stops after delta cycle stopDelta of stop.
	stop      trace.Time
	stopDelta uint32
	init      [][]eval.Value // of each drive
	pathOf    []string       // the net of each drive
}

// drive plays signal sig of the trace on a net.
type drive struct {
	sig    int
	conv   *tracemap.Conv
	target sim.Target
	types  []*eval.Type // of the elements of target
	bits   string       // tracemap.BitsOf its type
	array  bool
	deposit,
	edge bool
}

// clock is a generated sample clock.
type clock struct {
	stream  int
	target  sim.Target
	on, off eval.Value
	setup   trace.Time
	last    uint64 // sample
	path    string
}

// Steps is the number of steps of a sampled replay, the most of any
// stream; 0 for an event-time trace.
func (p *Plan) Steps() uint64 { return p.steps }

// Stop is the time the run stops at, if the design does not stop it.
func (p *Plan) Stop() trace.Time { return p.stop }

// Step returns the step of the sampled replay that the time at of the
// run is in, counted in samples of stream: what happens at the clock
// edge of sample k happens in step k. ok is false for an event-time
// trace and before the first sample.
func (p *Plan) Step(stream int, at trace.Time) (k uint64, ok bool) {
	if stream < 0 || stream >= len(p.header.Streams) {
		return 0, false
	}
	st := &p.header.Streams[stream]
	if at < st.Offset {
		return 0, false
	}
	return uint64((at - st.Offset) / st.Period), true
}

// Driven returns the paths of the nets the replay drives, the generated
// clocks included, sorted.
func (p *Plan) Driven() []string {
	out := slices.Clone(p.pathOf)
	for _, c := range p.clocks {
		out = append(out, c.path)
	}
	slices.Sort(out)
	return out
}

// ProcessName is the last part of the path of the process Bind adds. It
// is no VHDL identifier, so no process of a design has it.
const ProcessName = "_replay"

// Bind adds the process that replays s to m, which must be elaborated
// and not yet run. A diagnostic means that nothing can run.
func (s *Source) Bind(m *sim.Model) (*Plan, []diag.Diagnostic) {
	b := binder{src: s, m: m, r: s.Trace.Decls(),
		p: &Plan{src: s, header: s.Trace.Header()}}
	err := b.bind()
	if err == nil {
		err = b.p.prepare()
	}
	if err != nil {
		if g, ok := errors.AsType[*gapError](err); ok {
			return nil, []diag.Diagnostic{diag.New(diag.SimReplayGap,
				s.Name, g.what, g.path, timeText(g.at))}
		}
		return nil, []diag.Diagnostic{diag.New(diag.SimReplayInvalid,
			s.Name, err.Error())}
	}
	p := b.p
	proc := sim.Process{Path: b.top + "." + ProcessName, Modeled: true}
	for i := range p.drives {
		d := &p.drives[i]
		proc.Overrides = append(proc.Overrides, sim.Override{
			Target: d.target, Init: p.init[i], UntilDriven: d.deposit})
	}
	for _, c := range p.clocks {
		proc.Overrides = append(proc.Overrides, sim.Override{
			Target: c.target, Init: []eval.Value{c.off}})
	}
	if s.Gaps == DriveX {
		proc.Overrides = append(proc.Overrides, b.missing...)
	}
	proc.Code = newPlayer(p)
	m.Processes = append(m.Processes, proc)
	return p, nil
}

type binder struct {
	src *Source
	m   *sim.Model
	r   *trace.Trace // declarations of the replayed trace
	p   *Plan
	// t declares what a trace of the model will; shows gives the
	// elements of its signals by path.
	t     *trace.Trace
	shows map[string]sim.TraceSignal
	top   string
	paths *tracemap.Map // the scopes in effect
	// nets are the nets of the elements of each signal of m: a port has
	// those of the signal it is associated with.
	nets    [][]int32
	taken   map[int32]driver // by net
	auto    bool             // binding the defaults
	missing []sim.Override
}

// driver is the signal or clock that drives a net; auto says that no
// record of the map asked for it.
type driver struct {
	by   string
	auto bool
}

func (b *binder) bind() error {
	if len(b.m.Scopes) == 0 {
		return errors.New("the design has no top")
	}
	b.top = b.m.Scopes[0].Path
	d, shows := b.m.TraceDesign()
	var err error
	if b.t, err = trace.Declare(trace.Header{Testbench: b.top},
		d); err != nil {
		return err
	}
	b.shows = make(map[string]sim.TraceSignal, len(shows))
	for i := range d.Signals {
		b.shows[d.Signals[i].Path] = shows[i]
	}
	if b.nets, err = b.m.Nets(); err != nil {
		return err
	}
	b.taken = map[int32]driver{}
	if b.paths, err = b.scopes(); err != nil {
		return err
	}
	if err := b.bindClocks(); err != nil {
		return err
	}
	mapped := make([]bool, len(b.r.Signals))
	if b.src.Map != nil {
		for i := range b.src.Map.Names {
			n := &b.src.Map.Names[i]
			sig, ok := b.r.Lookup(n.Signal)
			if !ok {
				return fmt.Errorf("the map names %s, which the trace "+
					"does not have", n.Signal)
			}
			k, ok := b.t.Lookup(n.RTL)
			if !ok {
				return fmt.Errorf("the map names %s, which the design "+
					"does not have", n.RTL)
			}
			mapped[sig] = true
			if err := b.add(sig, k, &n.NameMap, n.Init); err != nil {
				return err
			}
		}
	}
	if b.src.Map == nil || !b.src.Map.Only {
		b.auto = true
		if err := b.defaults(mapped); err != nil {
			return err
		}
		if err := b.uncovered(); err != nil {
			return err
		}
	}
	if len(b.p.drives)+len(b.p.clocks) == 0 && b.hasInputs() {
		return errors.New("it has no signal of the design")
	}
	return b.edges()
}

// scopes returns the scopes of the map, or, when it has none, the one
// that takes the only instance of the top's entity to the top.
func (b *binder) scopes() (*tracemap.Map, error) {
	if b.src.Map != nil && len(b.src.Map.Scopes) > 0 {
		return b.src.Map, nil
	}
	entity := func(s *trace.Scope) string {
		if s.Kind != trace.Instance {
			return ""
		}
		e, _, _ := strings.Cut(s.Unit, "(")
		return e
	}
	want := entity(&b.m.Scopes[0])
	var found []string
	for i := range b.r.Scopes {
		s := &b.r.Scopes[i]
		if s.Path == b.top {
			return nil, nil // the trace is one of the unit itself
		}
		if want != "" && entity(s) == want {
			found = append(found, s.Path)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return &tracemap.Map{Scopes: []tracemap.Scope{
			{From: found[0], To: b.top}}}, nil
	}
	return nil, fmt.Errorf("it has several instances of %s (%s): pick "+
		"one with a scope record in a map file", want,
		strings.Join(found, ", "))
}

// isInput reports whether signal k of the design is a port of the top,
// or a field of one, that the outside drives.
func (b *binder) isInput(k int) bool {
	s := &b.t.Signals[k]
	if s.Dir != trace.In && s.Dir != trace.Inout {
		return false
	}
	return b.isPort(&b.m.Signals[b.shows[s.Path].Target.Sig])
}

func (b *binder) isPort(s *sim.Signal) bool {
	name, ok := strings.CutPrefix(s.Path, b.top+".")
	return ok && s.Implicit == sim.ImplicitNone && s.Dir != 0 &&
		s.Dir != trace.Internal && len(trace.SplitPath(name)) == 1
}

func (b *binder) hasInputs() bool {
	return slices.ContainsFunc(b.m.Signals, func(s sim.Signal) bool {
		return b.isPort(&s) && s.Dir == trace.In
	})
}

// defaults binds the signals the map does not name.
func (b *binder) defaults(mapped []bool) error {
	formal := b.p.header.Source == trace.Formal
	var single []bool
	if formal {
		var err error
		if single, err = singles(b.src.Trace); err != nil {
			return err
		}
	}
	names := map[string]*trace.NameMap{}
	for i := range b.r.Names {
		n := &b.r.Names[i]
		if names[n.Signal] == nil {
			names[n.Signal] = n
		}
	}
	for i := range b.r.Signals {
		if mapped[i] {
			continue
		}
		path := b.r.Signals[i].Path
		nm := names[path]
		if nm != nil {
			path = nm.RTL
		}
		k, ok := b.t.Lookup(b.paths.Path(path))
		if !ok {
			continue
		}
		input := b.isInput(k)
		if !input && !formal || b.isTaken(k) {
			continue
		}
		// A net that something outside the design drives has the value all
		// the time, also if it is one only.
		deposit := !input && single[i] &&
			b.r.Signals[i].Dir != trace.Inout
		if err := b.add(i, k, nm, deposit); err != nil {
			return err
		}
	}
	return nil
}

// singles tells which signals of r have one value only.
func singles(r *trace.Reader) ([]bool, error) {
	n := make([]int, len(r.Decls().Signals))
	for e, err := range r.Entries() {
		if err != nil {
			return nil, err
		}
		if !e.IsEvent {
			n[e.Change.Signal]++
		}
	}
	out := make([]bool, len(n))
	for i := range n {
		out[i] = n[i] <= 1
	}
	return out, nil
}

// isTaken reports whether a clock or a record of the map drives every
// element of signal k of the design, which the default gives way to.
func (b *binder) isTaken(k int) bool {
	ns := b.netsOf(b.shows[b.t.Signals[k].Path].Target)
	return len(ns) > 0 && !slices.ContainsFunc(ns, func(n int32) bool {
		by, ok := b.taken[n]
		return !ok || by.auto
	})
}

func (b *binder) netsOf(t sim.Target) []int32 {
	return b.nets[t.Sig][t.First : t.First+t.N]
}

// add drives signal k of the design with signal sig of the trace.
func (b *binder) add(sig, k int, m *trace.NameMap, deposit bool) error {
	from, to := b.r.Signals[sig].Path, b.t.Signals[k].Path
	conv, err := tracemap.NewConv(b.r, sig, b.t, k, m)
	if err != nil {
		return fmt.Errorf("%s cannot drive %s: %w", from, to, err)
	}
	show := b.shows[to]
	ty := b.t.SignalType(k)
	d := drive{sig: sig, conv: conv, deposit: deposit,
		array: ty.Kind == trace.Array,
		bits:  tracemap.BitsOf(ty, b.t.ElemType(ty))}
	lo, n := conv.Range()
	d.target = sim.Target{Sig: show.Target.Sig,
		First: show.Target.First + lo, N: n}
	for i := range n {
		t := show.Shape.T
		if d.array {
			t = show.Shape.E[lo+i].T
		}
		d.types = append(d.types, t)
	}
	if err := b.take(d.target, to, from); err != nil {
		return err
	}
	b.p.drives = append(b.p.drives, d)
	b.p.pathOf = append(b.p.pathOf, to)
	return nil
}

// take claims the elements of t for a driver, once.
func (b *binder) take(t sim.Target, path, by string) error {
	for _, n := range b.netsOf(t) {
		if other, ok := b.taken[n]; ok {
			return fmt.Errorf("both %s and %s drive %s", other.by, by,
				path)
		}
		b.taken[n] = driver{by, b.auto}
	}
	return nil
}

// uncovered finds the elements of the input ports that nothing drives.
func (b *binder) uncovered() error {
	for i := range b.m.Signals {
		s := &b.m.Signals[i]
		if !b.isPort(s) || s.Dir != trace.In && s.LeafDirs == nil {
			continue
		}
		for first, v := range sim.Leaves(s.Init) {
			if len(s.LeafDirs) > 0 && s.LeafDirs[first] != trace.In {
				continue
			}
			if _, ok := b.taken[b.nets[i][first]]; ok {
				continue
			}
			switch b.src.Gaps {
			case Fail:
				return &gapError{what: "no signal for the input port",
					path: s.Path}
			case DriveX:
				x, ok := unknown(v.T)
				if !ok {
					return fmt.Errorf("the input port %s is not in it, "+
						"and its type has no X", s.Path)
				}
				b.missing = append(b.missing, sim.Override{
					Target: sim.Target{Sig: sim.SigID(i), First: first,
						N: 1}, Init: []eval.Value{x}})
			}
		}
	}
	return nil
}

// unknown is the X of a std_ulogic-like type.
func unknown(t *eval.Type) (eval.Value, bool) {
	for i, l := range t.BaseType().Literals {
		if l == "'X'" {
			return eval.Enum(t, int64(i)), true
		}
	}
	return eval.Value{}, false
}

func (b *binder) bindClocks() error {
	h := &b.p.header
	if !h.Sampled() && b.src.Map != nil &&
		len(b.src.Map.Clocks)+len(b.src.Map.Edges) > 0 {
		return errors.New("the map has clock or edge records, but the " +
			"trace is not sampled")
	}
	named := map[string]tracemap.Clock{}
	if b.src.Map != nil {
		for _, c := range b.src.Map.Clocks {
			if _, dup := named[c.Stream]; dup {
				return fmt.Errorf("two clock records for the stream %s",
					c.Stream)
			}
			named[c.Stream] = c
		}
	}
	for i := range h.Streams {
		st := &h.Streams[i]
		setup := b.src.setup(st)
		if setup < 1 || setup >= st.Period {
			return fmt.Errorf("the setup time %s is not between 0 and the "+
				"period %s of the stream %s", timeText(setup),
				timeText(st.Period), st.Name)
		}
		c, ok := named[tracemap.Canon(st.Name)]
		delete(named, tracemap.Canon(st.Name))
		net := c.Net
		if !ok {
			net = b.paths.Path(tracemap.Canon(st.Name))
		}
		k, found := b.t.Lookup(net)
		if !found {
			if ok {
				return fmt.Errorf("the map names %s, which the design "+
					"does not have", net)
			}
			if strings.Contains(net, ".") {
				return fmt.Errorf("the design has no net %s for the "+
					"sample clock %s: name one with a clock record in a "+
					"map file", net, st.Name)
			}
			continue // instants
		}
		ty := b.t.SignalType(k)
		bits := tracemap.BitsOf(ty, b.t.ElemType(ty))
		zero, one := strings.IndexByte(bits, '0'),
			strings.IndexByte(bits, '1')
		if ty.Kind == trace.Array || zero < 0 || one < 0 {
			return fmt.Errorf("%s is no clock: its type is %s", net,
				ty.Name)
		}
		show := b.shows[net]
		x := clock{stream: i, target: show.Target, setup: setup,
			on:  eval.Enum(show.Shape.T, int64(one)),
			off: eval.Enum(show.Shape.T, int64(zero)), path: net}
		if c.Falling {
			x.on, x.off = x.off, x.on
		}
		if err := b.take(x.target, net, "the sample clock "+
			st.Name); err != nil {
			return err
		}
		b.p.clocks = append(b.p.clocks, x)
	}
	for _, name := range sorted(named) {
		return fmt.Errorf("the map names the stream %s, which the trace "+
			"does not have", name)
	}
	return nil
}

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// edges marks the drives of the map's edge records.
func (b *binder) edges() error {
	if b.src.Map == nil {
		return nil
	}
	for _, e := range b.src.Map.Edges {
		found := false
		for i := range b.p.drives {
			d := &b.p.drives[i]
			if b.r.Signals[d.sig].Path != e {
				continue
			}
			st := b.r.Signals[d.sig].Stream
			if slices.ContainsFunc(b.p.clocks, func(c clock) bool {
				return c.stream == st
			}) {
				return fmt.Errorf("an edge record for %s, whose sample "+
					"clock the replay generates", e)
			}
			d.edge, found = true, true
		}
		if !found {
			return fmt.Errorf("the edge record names %s, which drives "+
				"nothing", e)
		}
	}
	return nil
}
