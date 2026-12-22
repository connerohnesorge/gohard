package rtltest

import (
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// Replay checks the agreement law (docs/semantics.md, Q6) on one
// simulation: it drives p with the values the trace gives the input
// ports of the instance at path dut, and after every time step adds
// each output port and each net named like a recorded signal of the
// instance to a, with the step as sample number. The values compared
// are the settled ones: inout ports are compared, not driven.
//
// A record is compared field by field, as the trace has it.
//
// It fails when the trace has no such instance, a port has no signal
// (except an output of an array of composites, which no trace has),
// a type has no encoding, or a value does not fit its net. The caller
// judges a itself.
func Replay(
	t *trace.Trace, dut string, p *cycle.Program, a *rtl.Agreement,
) error {
	return ReplaySteps(t, dut, p, a, nil)
}

// ReplaySteps is Replay that also calls after, if not nil, with the
// settled machine of each time step.
func ReplaySteps(
	t *trace.Trace, dut string, p *cycle.Program, a *rtl.Agreement,
	after func(at trace.Time, m *cycle.Machine),
) error {
	f, d := p.Module(), p.Design()
	parts := map[int]part{} // by trace signal
	for i := range f.Nets {
		if n := &f.Nets[i]; n.Name != "" {
			find(t, d, dut+"."+strings.ToLower(n.Name),
				part{net: rtl.NetID(i), width: n.Width,
					as: d.Type(n.Type)}, parts)
		}
	}
	bound := map[rtl.NetID]bool{}
	for _, x := range parts {
		bound[x.net] = true
	}
	input := map[rtl.NetID]rtl.Const{}
	for _, x := range f.Ports {
		n := f.Net(x.Net)
		if !bound[x.Net] && (x.Dir == rtl.In || recorded(d, n.Type)) {
			return fmt.Errorf("the trace has no signal %s.%s", dut,
				strings.ToLower(n.Name))
		}
		if x.Dir == rtl.In {
			input[x.Net] = rtl.Const(strings.Repeat("x", n.Width))
		}
	}
	now := map[int]rtl.Const{}
	m := p.New()
	for n, step := range trace.Settle(t) {
		for _, c := range step.Changes {
			x, ok := parts[c.Signal]
			if !ok {
				continue
			}
			v, err := encode(t, d, t.SignalType(c.Signal), c.Value, x.as,
				x.width)
			if err == nil && len(v) != x.width {
				err = fmt.Errorf("%d bits, but the IR has %d", len(v),
					x.width)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", t.Signals[c.Signal].Path, err)
			}
			now[c.Signal] = v
			if w, ok := input[x.net]; ok {
				at := len(w) - x.lo - x.width
				w = w[:at] + v + w[at+x.width:]
				input[x.net] = w
				m.Set(x.net, w)
			}
		}
		if err := m.Settle(); err != nil {
			return err
		}
		if after != nil {
			after(step.Time, m)
		}
		for s := range t.Signals {
			v, ok := now[s]
			x := parts[s]
			if _, in := input[x.net]; ok && !in {
				w := m.Get(x.net)
				at := len(w) - x.lo - x.width
				a.Add(t.Signals[s].Path, n, v, w[at:at+x.width])
			}
		}
	}
	return nil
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
		if as != nil && as.Kind == rtl.EnumType &&
			v.Int < int64(len(as.Literals)) {
			return as.Literals[v.Int].Code, nil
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
