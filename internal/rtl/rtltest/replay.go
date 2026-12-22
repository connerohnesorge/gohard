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
// It fails when the trace has no such instance, a port has no signal,
// a type has no encoding, or a value does not fit its net. The trace
// has a signal per field of a record, so a net of a record type has no
// signal: as a port it is an error, inside it is not compared. The
// caller judges a itself.
func Replay(
	t *trace.Trace, dut string, p *cycle.Program, a *rtl.Agreement,
) error {
	f := p.Module()
	nets := map[int]rtl.NetID{} // trace signal -> net
	for i := range f.Nets {
		if f.Nets[i].Name == "" {
			continue
		}
		path := dut + "." + strings.ToLower(f.Nets[i].Name)
		if s, ok := t.Lookup(path); ok {
			nets[s] = rtl.NetID(i)
		}
	}
	input := map[rtl.NetID]bool{}
	for _, x := range f.Ports {
		path := dut + "." + strings.ToLower(f.Net(x.Net).Name)
		if _, ok := t.Lookup(path); !ok {
			return fmt.Errorf("the trace has no signal %s", path)
		}
		input[x.Net] = x.Dir == rtl.In
	}
	now := map[int]rtl.Const{}
	m := p.New()
	for n, step := range trace.Settle(t) {
		for _, c := range step.Changes {
			net, ok := nets[c.Signal]
			if !ok {
				continue
			}
			d, x := p.Design(), f.Net(net)
			v, err := encode(t, d, t.SignalType(c.Signal), c.Value,
				d.Type(x.Type), x.Width)
			if err != nil {
				return fmt.Errorf("%s: %w", t.Signals[c.Signal].Path, err)
			}
			if now[c.Signal] = v; input[net] && !m.Set(net, v) {
				return fmt.Errorf("%s: %d bits, but the IR has %d",
					t.Signals[c.Signal].Path, len(v), x.Width)
			}
		}
		if err := m.Settle(); err != nil {
			return err
		}
		for s := range t.Signals {
			v, ok := now[s]
			if net := nets[s]; ok && !input[net] {
				a.Add(t.Signals[s].Path, n, v, m.Get(net))
			}
		}
	}
	return nil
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
