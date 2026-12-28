package prove

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// maxSettles is how often Confirm looks for the values at which logic
// settles. Each time gets at least one more reset right that depends on
// a register which another one resets.
const maxSettles = 8

// Confirm runs the witness of p in the simulator. o has the design and
// its generics.
//
// Until its drivers have run at time 0, a signal has the value of its
// declaration in a simulation, or the default of its type. A register may
// see it as a reset or a clock edge and lose the value that the run starts
// with. The hardware has no such moment. So if the simulation does not show
// the run, it is repeated with these signals at the values that the logic
// gives them, and if that one does w has them too.
func (r *Result) Confirm(p *Property, w *Witness, o simrun.Options,
	texts rtl.Texts,
) (*Confirmation, error) {
	first, err := r.confirm(p, w, o, texts)
	if err != nil || first.OK || p.Assumed {
		return first, err
	}
	s := settler{from: w.Trace, vals: map[string]trace.Value{}}
	c := first
	for range maxSettles {
		if c.Outcome.Trace == nil {
			break
		}
		if s.wires == nil {
			s.wires = wires(r.Model.Design)
		}
		if !s.look(c.Outcome.Trace) {
			break
		}
		next := *w
		if next.Trace, err = s.build(); err != nil {
			return nil, err
		}
		if c, err = r.confirm(p, &next, o, texts); err != nil {
			return nil, err
		}
		if c.OK {
			*w = next
			return c, nil
		}
	}
	return first, nil
}

// settler adds the first values of signals that logic drives to a witness.
type settler struct {
	from  *trace.Trace
	wires map[string][]bool
	names []string // of the signals that are added, in their order
	decls []trace.Signal
	types []trace.Type
	vals  map[string]trace.Value
}

// look reads the values at which the signals settle at time 0 of a
// simulation. It reports whether one does not start with it.
func (s *settler) look(out *trace.Trace) (more bool) {
	for i := range out.Signals {
		x := &out.Signals[i]
		wire := s.wires[x.Path]
		if !slices.Contains(wire, true) {
			continue
		}
		if _, ok := s.from.Lookup(x.Path); ok {
			continue
		}
		cs := out.ChangesOf(i)
		n := slices.IndexFunc(cs,
			func(c trace.Change) bool { return c.Time > 0 })
		if n < 0 {
			n = len(cs)
		}
		if n == 0 {
			continue
		}
		v := settle(cs[0].Value, cs[n-1].Value, wire)
		old, ok := s.vals[x.Path]
		if !ok {
			old = cs[0].Value
		}
		if old.Equal(v) {
			continue
		}
		more = true
		if s.vals[x.Path] = v; !ok {
			d := trace.Signal{Path: x.Path, Dir: trace.Internal,
				Left: x.Left, Right: x.Right,
				Downto: x.Downto, Type: s.declare(out, out.SignalType(i))}
			s.names, s.decls = append(s.names, x.Path), append(s.decls, d)
		}
	}
	return more
}

// settle returns the value to start with: that of the end where all of it,
// or of an element, is a wire.
func settle(start, end trace.Value, wire []bool) trace.Value {
	n := len(start.Elems)
	if n == 0 || len(end.Elems) != n || len(wire)%n != 0 {
		if slices.Contains(wire, false) {
			return start
		}
		return end
	}
	v, w := trace.Value{}, len(wire)/n
	for i := range n {
		v.Elems = append(v.Elems, settle(start.Elems[i], end.Elems[i],
			wire[i*w:(i+1)*w]))
	}
	return v
}

// declare returns the name of a type of out in the witness.
func (s *settler) declare(out *trace.Trace, t *trace.Type) string {
	x := *t
	if x.Kind == trace.Array {
		x.Elem = s.declare(out, out.ElemType(t))
	}
	all := slices.Concat(s.from.Types, s.types)
	for n := 2; ; n++ {
		i := slices.IndexFunc(all,
			func(y trace.Type) bool { return y.Name == x.Name })
		if i < 0 {
			s.types = append(s.types, x)
			return x.Name
		}
		y := all[i]
		if y.Kind == x.Kind && y.Low == x.Low && y.High == x.High &&
			y.Elem == x.Elem && slices.Equal(y.Literals, x.Literals) &&
			slices.Equal(y.Units, x.Units) {
			return x.Name
		}
		x.Name = t.Name + "_" + strconv.Itoa(n)
	}
}

func (s *settler) build() (*trace.Trace, error) {
	t, rec := s.from, trace.NewRecorder(nil)
	err := rec.Begin(t.Header, trace.Design{
		Types:   slices.Concat(t.Types, s.types),
		Signals: slices.Concat(t.Signals, s.decls),
	})
	if err != nil {
		return nil, err
	}
	n := slices.IndexFunc(t.Changes,
		func(c trace.Change) bool { return c.Time > 0 })
	if n < 0 {
		n = len(t.Changes)
	}
	cs := slices.Clone(t.Changes[:n])
	for i, name := range s.names {
		cs = append(cs, trace.Change{Signal: len(t.Signals) + i,
			Value: s.vals[name]})
	}
	for _, c := range append(cs, t.Changes[n:]...) {
		if err := rec.Change(c); err != nil {
			return nil, err
		}
	}
	for _, e := range t.Events {
		if err := rec.Event(e); err != nil {
			return nil, err
		}
	}
	if err := rec.End(t.Header.End); err != nil {
		return nil, err
	}
	return rec.Trace()
}

// wires tells by path which bits of a signal, or of a field of it, have no
// value of their own, from the left: they are not those of a register, a
// latch or a memory.
func wires(d *rtl.Design) map[string][]bool {
	m := d.Modules[0]
	state := map[rtl.NetID]bool{}
	for i := range m.Cells {
		c := &m.Cells[i]
		switch c.Kind {
		case rtl.Dff, rtl.Latch:
			state[c.Y] = true
		case rtl.Mem:
			for j := range c.Mem.Reads {
				state[c.Mem.Reads[j].Data] = true
			}
		}
	}
	wire := func(n rtl.NetID, bit int) bool {
		// What a signal is assigned from is one too, or else a part of
		// the first one.
		for range len(m.Nets) {
			x := m.Nets[n].Assign.Bits()
			if state[n] || len(x) == 0 || x[bit].Net == 0 {
				break
			}
			n, bit = x[bit].Net, x[bit].Bit
			if !strings.Contains(m.Nets[n].Name, "$") {
				return true
			}
		}
		return !state[n]
	}
	out := map[string][]bool{}
	top := strings.ToLower(m.Entity)
	for i := 1; i < len(m.Nets); i++ {
		n, id := &m.Nets[i], rtl.NetID(i)
		// high is the first bit of the part, from the left.
		var walk func(path string, t *rtl.Type, high, w int)
		walk = func(path string, t *rtl.Type, high, w int) {
			if t != nil && t.Kind == rtl.RecordType {
				for _, f := range t.Fields {
					ft := d.Type(f.Type)
					if ft == nil {
						return
					}
					walk(path+"."+strings.ToLower(f.Name), ft, high,
						ft.Width)
					high -= ft.Width
				}
				return
			}
			bits := make([]bool, w)
			for k := range bits {
				bits[k] = high-k >= 0 && wire(id, high-k)
			}
			out[path] = bits
		}
		walk(top+"."+strings.ToLower(n.Name), d.Type(n.Type), n.Width-1,
			n.Width)
	}
	return out
}
