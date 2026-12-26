package sim

import (
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// traceSig is one recorded trace signal: a scalar or one-dimensional
// array signal, or one field of a record signal (record signals are
// recorded per field below a record scope, #36).
type traceSig struct {
	sig   SigID
	first int // leaf offset in the signal
	n     int
	tmpl  eval.Value
	logic bool // element or scalar type is std_ulogic-like
	real  bool
	// foreign says that a net may hold a value that the type has not
	// (foreignValues), so each value is checked.
	foreign bool
}

// typeTable names the trace types of one run; names are unique.
type typeTable struct {
	types []trace.Type
}

func (tt *typeTable) find(name string) (int, bool) {
	for i := range tt.types {
		if tt.types[i].Name == name {
			return i, true
		}
	}
	return 0, false
}

// add returns the name of the trace type for t (an equal definition
// reuses a name; a clash gets a numeric suffix).
func (tt *typeTable) add(t trace.Type) string {
	base := t.Name
	for n := 1; ; n++ {
		if n > 1 {
			t.Name = base + "_" + strconv.Itoa(n)
		}
		i, ok := tt.find(t.Name)
		if !ok {
			tt.types = append(tt.types, t)
			return t.Name
		}
		if sameTraceType(tt.types[i], t) {
			return t.Name
		}
	}
}

func sameTraceType(a, b trace.Type) bool {
	if a.Kind != b.Kind || a.Low != b.Low || a.High != b.High ||
		a.Elem != b.Elem || len(a.Literals) != len(b.Literals) ||
		len(a.Units) != len(b.Units) {
		return false
	}
	for i := range a.Literals {
		if a.Literals[i] != b.Literals[i] {
			return false
		}
	}
	for i := range a.Units {
		if a.Units[i] != b.Units[i] {
			return false
		}
	}
	return true
}

func typeName(t *eval.Type) string {
	n := strings.ToLower(t.Name)
	if n == "" {
		n = "anonymous"
	}
	return n
}

func isLogic(t *eval.Type) bool {
	lits := t.BaseType().Literals
	if t.Kind != eval.KindEnum || len(lits) != len(trace.LogicChars) {
		return false
	}
	for i, l := range lits {
		if l != "'"+string(trace.LogicChars[i])+"'" {
			return false
		}
	}
	return true
}

// scalarType returns the trace type of a scalar subtype.
func (tt *typeTable) scalarType(t *eval.Type) (string, bool) {
	tr := trace.Type{Name: typeName(t)}
	switch t.Kind {
	case eval.KindEnum:
		if isLogic(t) {
			tr.Kind = trace.Logic
			break
		}
		tr.Kind = trace.Enum
		tr.Literals = t.BaseType().Literals
	case eval.KindInteger:
		tr.Kind, tr.Low, tr.High = trace.Integer, t.Range.Low(),
			t.Range.High()
	case eval.KindFloating:
		tr.Kind = trace.Real
	case eval.KindPhysical:
		tr.Kind, tr.Low, tr.High = trace.Physical, t.Range.Low(),
			t.Range.High()
		for _, u := range t.BaseType().Units {
			tr.Units = append(tr.Units, trace.Unit{Name: u.Name,
				Mult: u.Factor})
		}
	default:
		return "", false
	}
	return tt.add(tr), true
}

// beginTrace declares the design to the writer.
func (k *Kernel) beginTrace() error {
	w := k.opts.Writer
	if w == nil {
		return nil
	}
	d, sigs := k.m.traceDesign()
	k.traceSigs = sigs
	for i := range sigs {
		s := &k.sigs[sigs[i].sig]
		s.traces = append(s.traces, int32(i))
	}
	return w.Begin(trace.Header{Testbench: k.m.Testbench,
		Seed: k.opts.Seed, NonReproducible: k.opts.NonReproducible,
		Source: k.opts.Source, Inputs: k.opts.Inputs}, d)
}

// TraceSignal is what a signal of a trace shows: a scalar or an array,
// or one field of a record.
type TraceSignal struct {
	Target Target
	// Shape is a value of its type.
	Shape eval.Value
}

// TraceDesign returns what a trace of m declares and, for each of its
// signals, the elements it shows.
func (m *Model) TraceDesign() (trace.Design, []TraceSignal) {
	d, sigs := m.traceDesign()
	out := make([]TraceSignal, len(sigs))
	for i, s := range sigs {
		out[i] = TraceSignal{
			Target: Target{Sig: s.sig, First: s.first, N: s.n},
			Shape:  s.tmpl}
	}
	return d, out
}

// traceDesign is what a trace of m declares; signal i of the design is
// recorded from traceSig i.
func (m *Model) traceDesign() (trace.Design, []traceSig) {
	k := declarer{m: m}
	k.d.Scopes = append(k.d.Scopes, m.Scopes...)
	for i := range m.Signals {
		s := &m.Signals[i]
		if s.Implicit != ImplicitNone || s.Hidden {
			continue
		}
		dir := s.Dir
		if dir == 0 {
			dir = trace.Internal
		}
		k.declare(SigID(i), s.Path, s.Init, 0, dir)
	}
	k.d.Types = k.tt.types
	for _, p := range m.Processes {
		k.d.Processes = append(k.d.Processes, trace.Process{Path: p.Path,
			Modeled: p.Modeled, Src: p.Src.traceSrc()})
	}
	return k.d, k.sigs
}

type declarer struct {
	m    *Model
	tt   typeTable
	d    trace.Design
	sigs []traceSig
}

// declare adds the trace signals of the value shape v at leaf offset
// first of signal s. Shapes the trace cannot hold (arrays of composites,
// multi-dimensional arrays) are not recorded.
func (k *declarer) declare(s SigID, path string, v eval.Value, first int,
	dir trace.Dir,
) {
	t, tt, d := v.T, &k.tt, &k.d
	if t == nil {
		return
	}
	switch t.Kind {
	case eval.KindRecord:
		d.Scopes = append(d.Scopes, trace.Scope{Path: path,
			Kind: trace.Record, Unit: typeName(t)})
		off := first
		for i, e := range v.E {
			name := "f" + strconv.Itoa(i)
			if i < len(t.BaseType().Fields) {
				name = t.BaseType().Fields[i].Name
			} else if i < len(t.Fields) {
				name = t.Fields[i].Name
			}
			k.declare(s, path+"."+name, e, off, dir)
			off += leaves(e)
		}
		return
	case eval.KindArray:
		if len(v.B) != 1 || t.Elem == nil || !t.Elem.Kind.IsScalar() {
			return
		}
		elem, ok := tt.scalarType(t.Elem)
		if !ok {
			return
		}
		name := tt.add(trace.Type{Name: typeName(t), Kind: trace.Array,
			Elem: elem})
		b := v.B[0]
		if ld := k.m.Signals[s].LeafDirs; first < len(ld) &&
			ld[first] != 0 {
			dir = ld[first]
		}
		d.Signals = append(d.Signals, trace.Signal{Path: path,
			Type: name, Dir: dir, Left: b.Left, Right: b.Right,
			Downto: b.Dir == eval.Downto})
		k.addTraceSig(s, first, len(v.E), v, isLogic(t.Elem),
			t.Elem.Kind == eval.KindFloating)
		return
	}
	name, ok := tt.scalarType(t)
	if !ok {
		return
	}
	if ld := k.m.Signals[s].LeafDirs; first < len(ld) && ld[first] != 0 {
		dir = ld[first]
	}
	d.Signals = append(d.Signals, trace.Signal{Path: path, Type: name,
		Dir: dir})
	k.addTraceSig(s, first, 1, v, isLogic(t), t.Kind == eval.KindFloating)
}

func (k *declarer) addTraceSig(s SigID, first, n int, tmpl eval.Value,
	logic, isReal bool,
) {
	k.sigs = append(k.sigs, traceSig{sig: s, first: first,
		n: n, tmpl: tmpl, logic: logic, real: isReal,
		foreign: !logic && k.m.foreignValues(s, first, tmpl.T)})
}

// traceValue converts the current value of trace signal ts.
func (k *Kernel) traceValue(ts *traceSig) trace.Value {
	nets := k.sigs[ts.sig].nets[ts.first : ts.first+ts.n]
	conv := func(v eval.Value) trace.Value {
		if ts.real {
			return trace.Float(v.F)
		}
		return trace.Int(v.I)
	}
	cur := func(i int) eval.Value {
		v := k.nets[nets[i]].cur
		if t := scalarOf(ts.tmpl.T); !within(v, t) {
			return k.ownValue(ts.sig, ts.first+i, t)
		}
		return v
	}
	if ts.tmpl.T != nil && ts.tmpl.T.Kind == eval.KindArray {
		e := make([]trace.Value, len(nets))
		for i, ni := range nets {
			if ts.foreign {
				e[i] = conv(cur(i))
			} else {
				e[i] = conv(k.nets[ni].cur)
			}
		}
		return trace.Value{Elems: e}
	}
	if ts.foreign {
		return conv(cur(0))
	}
	return conv(k.nets[nets[0]].cur)
}

func (k *Kernel) emitInitial() {
	w := k.opts.Writer
	if w == nil {
		return
	}
	for i := range k.traceSigs {
		ts := k.traceSigs[i]
		// The checks of the initial values come later (checkInitial).
		ts.foreign = ts.foreign || k.checked != nil && !ts.logic
		if k.opts.Cause != nil {
			k.opts.Cause(i, -1, 0)
		}
		err := w.Change(trace.Change{Signal: i, Value: k.traceValue(&ts),
			Modeled: k.m.Signals[ts.sig].Modeled || k.overridden(&ts)})
		if err != nil {
			k.fail(err)
			return
		}
	}
}

// overridden reports whether an override of a modeled process gives
// part of ts its value.
func (k *Kernel) overridden(ts *traceSig) bool {
	if len(k.forced) == 0 {
		return false
	}
	for _, ni := range k.sigs[ts.sig].nets[ts.first : ts.first+ts.n] {
		if d := k.override(&k.nets[ni]); d != nil && !d.null &&
			k.m.Processes[d.proc].Modeled {
			return true
		}
	}
	return false
}

// emitChanges writes the trace changes of the signals with an event in
// this cycle, attributed to the lowest-numbered process whose driver
// was applied (a choice independent of the seed).
func (k *Kernel) emitChanges(changed []int32) {
	w := k.opts.Writer
	if w == nil {
		return
	}
	for _, s := range changed {
		for _, ti := range k.sigs[s].traces {
			ts := &k.traceSigs[ti]
			proc, modeled := int32(-1), k.m.Signals[s].Modeled
			for _, ni := range k.sigs[s].nets[ts.first : ts.first+ts.n] {
				n := &k.nets[ni]
				if n.eventCyc != k.cyc || n.actProc < 0 {
					continue
				}
				if proc < 0 || n.actProc < proc {
					proc = n.actProc
				}
				if k.m.Processes[n.actProc].Modeled {
					modeled = true // one element is enough
				}
			}
			if k.opts.Cause != nil {
				k.cause(int(ti), ts, proc)
			}
			err := w.Change(trace.Change{Time: k.now, Delta: k.delta,
				Signal: int(ti), Value: k.traceValue(ts),
				Process: int(proc) + 1, Modeled: modeled})
			if err != nil {
				k.fail(err)
				return
			}
		}
	}
}

// cause tells Options.Cause what set trace signal ti (ts) in this
// cycle: the force or release that took effect on one of its elements
// in this cycle, or else the assignment of process proc, the one the
// change is attributed to.
func (k *Kernel) cause(ti int, ts *traceSig, proc int32) {
	site := int64(0)
	for _, ni := range k.sigs[ts.sig].nets[ts.first : ts.first+ts.n] {
		n := &k.nets[ni]
		if n.eventCyc != k.cyc {
			continue
		}
		if n.forced != 0 {
			if f := &k.forced[n.forced-1]; f.at == k.cyc {
				k.opts.Cause(ti, f.proc, f.site)
				return
			}
		}
		if site != 0 || proc < 0 || n.actProc != proc {
			continue
		}
		if d := k.findSite(n); d >= 0 {
			site = k.drivers[d].site
		}
	}
	k.opts.Cause(ti, proc, site)
}
