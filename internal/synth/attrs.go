package synth

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// An attrSpec is the value an attribute specification gives to a
// declaration.
type attrSpec struct {
	name  string
	value *sema.Expr
}

// attributes returns the attribute specifications for x, those of the
// unit that declares it.
func (d *design) attributes(x *sema.Decl) []attrSpec {
	u := x.Unit
	if u == nil || u.File == nil || u.File.Bundled {
		return nil
	}
	if !d.attrRead[u] {
		d.attrRead[u] = true
		d.readAttributes(u)
	}
	return d.attrs[x]
}

func (d *design) readAttributes(u *sema.Unit) {
	if !bytes.Contains(bytes.ToLower(u.File.Text), []byte("attribute")) {
		return
	}
	values := map[span2]*sema.Expr{}
	for _, e := range u.Exprs {
		if e != nil && !e.Node.IsZero() {
			values[e.Node.Span()] = e
		}
	}
	names := map[int]*sema.Decl{}
	for _, r := range u.Refs {
		if r.Decl != nil {
			names[r.Span.Start] = r.Decl
		}
	}
	for n := range u.Node.Descendants() {
		as, ok := cst.As[cst.AttributeSpec](n)
		if !ok || as.Value().IsZero() {
			continue
		}
		v := values[as.Value().Node.Span()]
		if v == nil {
			continue
		}
		s := attrSpec{string(sema.TokenKey(as.Designator())), v}
		for ed := range as.Entities().Names().Designators() {
			if x := names[ed.Tag().Span().Start]; x != nil {
				d.attrs[x] = append(d.attrs[x], s)
			}
		}
	}
}

// attrText returns the value of an attribute as text: a string, a
// number or the name of a literal.
func attrText(in *hier.Instance, e *sema.Expr) (string, bool) {
	ev := in.Evaluator()
	if ev == nil {
		return "", false
	}
	v, err := ev.Value(e)
	if err != nil {
		return "", false
	}
	switch v.Kind() {
	case eval.KindInteger:
		return strconv.FormatInt(v.I, 10), true
	case eval.KindEnum:
		if l := v.T.BaseType().Literals; v.I < int64(len(l)) {
			return strings.ToLower(l[v.I]), true
		}
	case eval.KindArray:
		// The characters of a string: its literals are 'a'.
		var b strings.Builder
		for _, c := range v.E {
			if c.Kind() != eval.KindEnum {
				return "", false
			}
			l := c.T.BaseType().Literals
			if len(l) != 256 || c.I < ' ' || c.I > '~' {
				return "", false
			}
			b.WriteByte(byte(c.I))
		}
		return b.String(), true
	}
	return "", false
}

// annotate copies the attributes of the signal x to its net, and those
// of its enumeration types to the inference.
func (m *lowering) annotate(in *hier.Instance, x *sema.Decl, n *rtl.Net) {
	for _, a := range m.d.attributes(x) {
		if v, ok := attrText(in, a.value); ok {
			n.SetAttr(a.name, v)
		}
	}
}

// enumCodes notes the attribute enum_encoding of the enumeration type
// st, whose IR type is called name.
func (d *design) enumCodes(st *sema.Type, name string) {
	if st == nil || st.Unknown() || st.Base().Decl == nil {
		return
	}
	d.enums[name] = st.Base()
	for _, a := range d.attributes(st.Base().Decl) {
		if a.name != infer.EnumAttr {
			continue
		}
		if v, ok := attrText(d.d.Top, a.value); ok {
			d.codes[name] = v
		}
	}
}

// infer finds the state machines and other shapes of the design, and
// reports what they show.
func (d *design) infer() {
	for _, f := range infer.Run(d.out, infer.Options{Codes: d.codes,
		Notes: d.o.Properties}) {
		if f.Problem != infer.BadEncoding && len(f.Module.Generics) > 0 {
			// Another value of a generic may need the state. The report
			// still lists it.
			continue
		}
		if f.Problem != infer.BadEncoding {
			c := diag.SynthUnreachableState
			if f.Problem == infer.DeadEnd {
				c = diag.SynthDeadEndState
			}
			d.reportState(diag.New(c, f.State, f.Subject), f.Type,
				f.State, f.Srcs)
			continue
		}
		d.reportSrcs(diag.New(diag.SynthBadEncoding, f.Attr, f.Subject,
			f.Detail), f.Srcs)
	}
}

// reportSrcs reports g at the first origin.
func (d *design) reportSrcs(g diag.Diagnostic, srcs []rtl.Span) {
	if len(srcs) == 0 {
		d.report(g, site{})
		return
	}
	s := srcs[0]
	d.reportSpan(g, d.byID[s.File], span2{Start: s.Start, End: s.End})
}

// resetMismatch reports the registers whose reset gives another value
// than their declaration does.
func (d *design) resetMismatch(m *lowering) {
	for i := 1; i < len(m.g.M.Cells); i++ {
		c := &m.g.M.Cells[i]
		o := m.regs[c.Name]
		if c.Kind != rtl.Dff || o == nil || !o.given ||
			c.Reg.Value == "" || c.Reg.Init == "" {
			continue
		}
		for k := range c.Reg.Value.Width() {
			a, b := c.Reg.Value.Bit(k), c.Reg.Init.Bit(k)
			if a.Defined() && b.Defined() && a != b {
				if c.Reg.Reset == rtl.ResetSync &&
					!infer.NamedReset(m.g.M, c.Reg.Rst) {
					// "if start = '1' then cnt <= last" is no disagreement.
					break
				}
				d.reportSrcs(diag.New(diag.SynthResetMismatch, o.name),
					m.declSpan(o))
				break
			}
		}
	}
}

// reportState reports g, about a state of the register declared at srcs,
// at the literal of the state.
func (d *design) reportState(g diag.Diagnostic, typ, state string,
	srcs []rtl.Span,
) {
	x := d.literal(typ, state)
	if x == nil {
		d.reportSrcs(g, srcs)
		return
	}
	if len(srcs) > 0 {
		s := srcs[0]
		g = g.WithRelated(related(d.byID[s.File],
			span2{Start: s.Start, End: s.End}, "the state register"))
	}
	d.reportSpan(g, x.File, x.Span)
}

// literal returns the declaration of a literal of the IR type typ, nil
// if it is in no source of the project.
func (d *design) literal(typ, name string) *sema.Decl {
	t := d.enums[typ]
	if t == nil {
		return nil
	}
	for _, x := range t.Literals {
		if strings.EqualFold(x.Text, name) && x.File != nil &&
			!x.File.Bundled {
			return x
		}
	}
	return nil
}
