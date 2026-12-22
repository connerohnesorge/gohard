package nettrace

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// A Stimulus drives a program with the values that a trace gives the
// input ports of an instance.
type Stimulus struct {
	t     *trace.Trace
	p     *cycle.Program
	parts map[int]part // by trace signal
	input map[rtl.NetID]rtl.Const
	now   map[int]rtl.Const
}

// Bind relates the signals that t has of the instance at path dut to the
// nets of p with the same name, a record field by field, as a trace has
// it. It fails when t has no signal for an input port.
func Bind(t *trace.Trace, dut string, p *cycle.Program) (*Stimulus,
	error,
) {
	f, d := p.Module(), p.Design()
	s := &Stimulus{t: t, p: p, parts: map[int]part{},
		input: map[rtl.NetID]rtl.Const{}, now: map[int]rtl.Const{}}
	for i := range f.Nets {
		if n := &f.Nets[i]; n.Name != "" {
			find(t, d, dut+"."+strings.ToLower(n.Name),
				part{net: rtl.NetID(i), width: n.Width,
					as: d.Type(n.Type)}, s.parts)
		}
	}
	bits := map[rtl.NetID]int{}
	for _, x := range s.parts {
		bits[x.net] += x.width
	}
	for _, x := range f.Ports {
		if x.Dir != rtl.In {
			continue
		}
		n := f.Net(x.Net)
		if bits[x.Net] < n.Width {
			return nil, fmt.Errorf("the trace has no signal %s.%s", dut,
				strings.ToLower(n.Name))
		}
		s.input[x.Net] = rtl.Const(strings.Repeat("x", n.Width))
	}
	return s, nil
}

// Missing returns the first output or inout port of the program that the
// trace has no signal of, though it could have one, or "".
func (s *Stimulus) Missing() string {
	bound := map[rtl.NetID]bool{}
	for _, x := range s.parts {
		bound[x.net] = true
	}
	f := s.p.Module()
	for _, x := range f.Ports {
		n := f.Net(x.Net)
		if !bound[x.Net] && recorded(s.p.Design(), n.Type) {
			return strings.ToLower(n.Name)
		}
	}
	return ""
}

// Run runs m, a machine of the program, through every time step of the
// trace, and calls visit after each with its number and time, when m is
// settled. A value that does not fit its net is an error; with all,
// also one of a signal that is no input.
func (s *Stimulus) Run(m *cycle.Machine, all bool,
	visit func(n int, at trace.Time) error,
) error {
	d := s.p.Design()
	for n, step := range trace.Settle(s.t) {
		for _, c := range step.Changes {
			x, ok := s.parts[c.Signal]
			w, in := s.input[x.net]
			if !ok || !in && !all {
				continue
			}
			v, err := encode(s.t, d, s.t.SignalType(c.Signal), c.Value,
				x.as, x.width)
			if err == nil && len(v) != x.width {
				err = fmt.Errorf("%d bits, but the IR has %d", len(v),
					x.width)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", s.t.Signals[c.Signal].Path,
					err)
			}
			s.now[c.Signal] = v
			if in {
				at := len(w) - x.lo - x.width
				w = w[:at] + v + w[at+x.width:]
				s.input[x.net] = w
				m.Set(x.net, w)
			}
		}
		if err := m.Settle(); err != nil {
			return err
		}
		if err := visit(n, step.Time); err != nil {
			return err
		}
	}
	return nil
}

// together returns the paths of Report.Together for clocks that are
// inputs. The changes of a trace are in the order of their delta cycles.
func (s *Stimulus) together(clocks []*clock) []string {
	falling := map[rtl.NetID]bool{}
	for _, c := range clocks {
		falling[c.net] = c.falling
	}
	level := map[rtl.NetID]rtl.Const{}
	found := map[string]bool{}
	// The other inputs that change at this time, by delta cycle.
	type early struct {
		path  string
		delta uint32
	}
	var inputs []early
	var edge uint32
	var at trace.Time
	hasEdge := false
	flush := func() {
		for _, x := range inputs {
			if hasEdge && x.delta <= edge {
				found[x.path] = true
			}
		}
		inputs, hasEdge = nil, false
	}
	for _, c := range s.t.Changes {
		if c.Time != at {
			flush()
			at = c.Time
		}
		x, ok := s.parts[c.Signal]
		if _, in := s.input[x.net]; !ok || !in {
			continue
		}
		neg, isClock := falling[x.net]
		if !isClock {
			inputs = append(inputs, early{s.t.Signals[c.Signal].Path,
				c.Delta})
			continue
		}
		v, err := encode(s.t, s.p.Design(), s.t.SignalType(c.Signal),
			c.Value, x.as, x.width)
		if err != nil {
			continue // Run reports it
		}
		to := rtl.Const("1")
		if neg {
			to = "0"
		}
		if old := level[x.net]; (old == "0" || old == "1") &&
			old != to && v == to {
			hasEdge, edge = true, c.Delta
		}
		level[x.net] = v
	}
	flush()
	return slices.Sorted(maps.Keys(found))
}

// Compare calls f for each signal of the trace that is no input and has
// a value, in order, with this value and the one of m.
func (s *Stimulus) Compare(m *cycle.Machine,
	f func(path string, want, got rtl.Const),
) {
	for i := range s.t.Signals {
		v, ok := s.now[i]
		x := s.parts[i]
		if _, in := s.input[x.net]; ok && !in {
			w := m.Get(x.net)
			at := len(w) - x.lo - x.width
			f(s.t.Signals[i].Path, v, w[at:at+x.width])
		}
	}
}

// recorded reports whether a trace can hold a signal of the type: it
// leaves out arrays of composites.
func recorded(d *rtl.Design, name string) bool {
	t := d.Type(name)
	if t == nil || t.Kind != rtl.ArrayType {
		return true
	}
	e := d.Type(t.Elem)
	return e == nil || e.Kind != rtl.ArrayType &&
		e.Kind != rtl.RecordType
}

// A part is the slice of a net that a trace signal shows.
type part struct {
	net       rtl.NetID
	lo, width int
	as        *rtl.Type
}

// find adds the trace signals of x, at path, to out: x itself, or the
// fields of a record.
func find(t *trace.Trace, d *rtl.Design, path string, x part,
	out map[int]part,
) {
	if s, ok := t.Lookup(path); ok {
		out[s] = x
		return
	}
	if x.as == nil || x.as.Kind != rtl.RecordType {
		return
	}
	hi := x.lo + x.width
	for _, f := range x.as.Fields {
		ft := d.Type(f.Type)
		if ft == nil {
			return
		}
		hi -= ft.Width
		find(t, d, path+"."+strings.ToLower(f.Name),
			part{net: x.net, lo: hi, width: ft.Width, as: ft}, out)
	}
}

// encode returns the IR value of a simulated one.
func encode(
	t *trace.Trace, d *rtl.Design, ty *trace.Type, v trace.Value,
	as *rtl.Type, width int,
) (rtl.Const, error) {
	switch ty.Kind {
	case trace.Logic:
		c, _ := rtl.FromStd(string(v.Logic()))
		return c, nil
	case trace.Enum:
		if as != nil && as.Kind == rtl.EnumType {
			// By name: the trace may be of an older text.
			name := ty.Literals[v.Int]
			for _, l := range as.Literals {
				if l.Name == name || !strings.ContainsAny(name, `'\\`) &&
					strings.EqualFold(l.Name, name) {
					return l.Code, nil
				}
			}
			return "", fmt.Errorf("%s has no value %s", as.Name, name)
		}
		if width == 1 && len(ty.Literals) == 2 { // bit, boolean
			return rtl.Uint(1, uint64(v.Int)), nil
		}
	case trace.Integer:
		if !fits(v.Int, as, width) {
			return "", fmt.Errorf("%d does not fit %d bits", v.Int, width)
		}
		return rtl.Int(width, v.Int), nil
	case trace.Array:
		var b strings.Builder
		n := max(1, len(v.Elems))
		var elem *rtl.Type
		if as != nil && as.Kind == rtl.ArrayType {
			elem = d.Type(as.Elem)
		}
		for _, e := range v.Elems {
			c, err := encode(t, d, t.ElemType(ty), e, elem, width/n)
			if err != nil {
				return "", err
			}
			b.WriteString(string(c))
		}
		return rtl.Const(b.String()), nil
	}
	return "", fmt.Errorf("type %s has no encoding", ty.Name)
}

// fits reports whether v has a code in width bits: unsigned or two's
// complement as the type says, or either if there is no type.
func fits(v int64, as *rtl.Type, width int) bool {
	if as != nil && as.Kind == rtl.IntType {
		if as.Low >= 0 {
			return v >= 0 && rtl.IntWidth(0, v) <= width
		}
		return rtl.IntWidth(min(v, -1), max(v, 0)) <= width
	}
	return rtl.IntWidth(min(v, 0), max(v, 0)) <= width
}
