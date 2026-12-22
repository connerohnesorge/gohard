package target

import (
	"math/bits"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// maxWidth bounds the nets of one port; no package has as many pins.
const maxWidth = 1 << 14

// Ports returns the ports of an entity as synthesis names them, a
// record port as one port for each element. generics are overrides
// "NAME=VALUE" as GHDL takes them; the other generics have their
// defaults. A port whose type depends on a value GoHard cannot read has
// an Unknown shape.
func Ports(res *sema.Result, u *sema.Unit, generics ...string,
) *constraint.Top {
	top := &constraint.Top{Name: u.Decl.Text}
	ev := sema.NewEvaluator(res, 0)
	n := 0
	for _, d := range portDecls(u) {
		if d.Kind == sema.DeclGeneric {
			if v, ok := generic(ev, d, generics); ok {
				ev = ev.Bind(d, v)
			}
			continue
		}
		p := constraint.Port{Ident: d.Text, Decl: n,
			Mode: modeNames[d.Mode]}
		n++
		if d.File != nil {
			p.Path = d.File.Path
			p.Line, p.Col = d.File.Lines.LineCol(d.Span.Start)
			_, p.EndCol = d.File.Lines.LineCol(d.Span.End)
		}
		ps := []constraint.Port{p}
		if d.Type != nil {
			if t, err := ev.Layout(d.Type); err == nil {
				if es, ok := elements(p, t, d.Type, 0); ok {
					ps = es
				}
			}
		}
		top.Ports = append(top.Ports, ps...)
	}
	return top
}

// generic is the value of a generic: the override if there is one, else
// the default.
func generic(ev *sema.Evaluator, d *sema.Decl, overrides []string) (
	eval.Value, bool,
) {
	text, given := "", false
	for _, o := range overrides {
		name, v, _ := strings.Cut(o, "=")
		if sema.IdentKey(name) == d.Name {
			text, given = strings.TrimSpace(v), true
		}
	}
	if !given {
		if d.Value == nil {
			return eval.Value{}, false
		}
		v, err := ev.Value(d.Value)
		return v, err == nil
	}
	if d.Type == nil {
		return eval.Value{}, false
	}
	t, err := ev.Layout(d.Type)
	if err != nil {
		return eval.Value{}, false
	}
	switch t.BaseType().Kind {
	case eval.KindInteger:
		v, err := strconv.ParseInt(text, 10, 64)
		return eval.Int(t, v), err == nil
	case eval.KindEnum:
		i := slices.IndexFunc(t.BaseType().Literals, func(l string,
		) bool {
			return l == text || l[0] != '\'' &&
				strings.EqualFold(l, text)
		})
		return eval.Enum(t, int64(i)), i >= 0
	}
	return eval.Value{}, false
}

// elements are the ports p becomes: a record gives one for each element
// ("rec[deep][lo]"), as GHDL writes them. st is the type of t.
func elements(p constraint.Port, t *eval.Type, st *sema.Type, depth int,
) ([]constraint.Port, bool) {
	if t.BaseType().Kind != eval.KindRecord {
		shape(&p, t)
		return []constraint.Port{p}, p.Shape != constraint.Unknown
	}
	fields := st.Base().Fields
	if depth > 8 || len(fields) != len(t.Fields) || len(fields) == 0 {
		return nil, false
	}
	var out []constraint.Port
	for i, f := range t.Fields {
		// The name of an extended identifier was not measured.
		if strings.HasPrefix(fields[i].Text, `\`) {
			return nil, false
		}
		e := p
		e.Field += "[" + fields[i].Text + "]"
		es, ok := elements(e, f.Type, fields[i].Type, depth+1)
		if !ok || len(out)+len(es) > maxWidth {
			return nil, false
		}
		out = append(out, es...)
	}
	return out, true
}

var modeNames = map[sema.Mode]string{sema.ModeIn: "in",
	sema.ModeOut: "out", sema.ModeInout: "inout",
	sema.ModeBuffer: "buffer", sema.ModeLinkage: "linkage",
	sema.ModeView: "view"}

// portDecls are the generics and ports of an entity in order.
func portDecls(u *sema.Unit) []*sema.Decl {
	var out []*sema.Decl
	if u.Region == nil {
		return nil
	}
	for _, d := range u.Region.Decls {
		if d.Kind == sema.DeclGeneric || d.Kind == sema.DeclPort {
			out = append(out, d)
		}
	}
	return out
}

// PortDecl returns the declaration of the port with Decl i in Ports.
func PortDecl(u *sema.Unit, i int) *sema.Decl {
	for _, d := range portDecls(u) {
		if d.Kind != sema.DeclPort {
			continue
		}
		if i == 0 {
			return d
		}
		i--
	}
	return nil
}

// shape sets the nets of a port of type t, as measured with GHDL's
// synthesis (docs/constraints.md): one bit is a scalar, whatever the
// type, and everything else a vector counted from 0 at the right.
func shape(p *constraint.Port, t *eval.Type) {
	n, ok := width(t, 0)
	if !ok || n <= 0 || n > maxWidth {
		return
	}
	p.Shape, p.Width = constraint.Vector, int(n)
	if n == 1 {
		p.Shape = constraint.Scalar
	}
	if t.Kind == eval.KindArray && len(t.Bounds) == 1 &&
		t.Elem.BaseType().Kind != eval.KindRecord {
		if e, ok := width(t.Elem, 0); ok && e == 1 {
			p.Indexed = true
			p.Left, p.Right = t.Bounds[0].Left, t.Bounds[0].Right
		}
	}
}

// width is the number of bits synthesis gives a type.
func width(t *eval.Type, depth int) (int64, bool) {
	if t == nil || depth > 8 {
		return 0, false
	}
	switch t.Kind {
	case eval.KindEnum:
		lits := t.Literals
		if b := t.BaseType(); len(lits) == 0 && b != nil {
			lits = b.Literals
		}
		if len(lits) == 9 && lits[0] == "'U'" {
			return 1, true // std_ulogic
		}
		if len(lits) < 2 {
			return 0, false
		}
		return int64(bits.Len(uint(len(lits) - 1))), true
	case eval.KindInteger:
		lo, hi := t.Range.Low(), t.Range.High()
		if lo > hi || hi == 0 && lo == 0 {
			return 0, false
		}
		if lo >= 0 {
			return int64(bits.Len64(uint64(hi))), true
		}
		n := bits.Len64(uint64(-(lo + 1)))
		if hi > 0 {
			n = max(n, bits.Len64(uint64(hi)))
		}
		return int64(n) + 1, true
	case eval.KindRecord:
		sum := int64(0)
		for _, f := range t.Fields {
			n, ok := width(f.Type, depth+1)
			if sum += n; !ok || sum > maxWidth {
				return 0, false
			}
		}
		return sum, true
	case eval.KindArray:
		n, ok := width(t.Elem, depth+1)
		if !ok || len(t.Bounds) == 0 {
			return 0, false
		}
		for _, r := range t.Bounds {
			l := r.Len()
			if l > maxWidth || n*l > maxWidth {
				return 0, false
			}
			n *= l
		}
		return n, true
	}
	return 0, false
}

// notClock returns the test for ports the design never uses as a
// clock (constraint/clock-not-clock). It is conservative: a port that
// reaches another signal, an instance or a subprogram may be a clock
// there, so only a port whose every use is something else, such as the
// condition of an if statement without an edge, is none. It is nil for
// an entity without an architecture GoHard can read.
func notClock(res *sema.Result, u *sema.Unit, top *constraint.Top,
) func(int) bool {
	if !slices.ContainsFunc(res.Units, func(a *sema.Unit) bool {
		return a.Kind == sema.UnitArchitecture && a.Of == u.Name &&
			a.Library == u.Library && !a.Opaque
	}) {
		return nil // a black box
	}
	return func(i int) bool {
		if i >= len(top.Ports) {
			return false
		}
		d := PortDecl(u, top.Ports[i].Decl)
		if d == nil {
			return false
		}
		for _, r := range res.References(d) {
			if maybeClock(r) {
				return false
			}
		}
		return true
	}
}

// maybeClock reports a use that may be of a clock.
func maybeClock(r sema.Ref) bool {
	t := r.File.Root().TokenAt(r.Span.Start)
	if t.IsZero() || t.Next().Text() == "'" {
		return true // clk'event
	}
	if p := t.Prev(); p.Text() == "(" {
		switch strings.ToLower(p.Prev().Text()) {
		case "process", "all", "if", "elsif", "when", "and", "or",
			"not", "case", "(":
		default:
			return true // rising_edge(clk), or a conversion
		}
	}
	assigned := false
	for n := range t.Parent().Ancestors() {
		switch n.Kind() {
		case cst.KindSignalAssignStmt,
			cst.KindConditionalSignalAssignStmt,
			cst.KindSelectedSignalAssignStmt,
			cst.KindVariableAssignStmt,
			cst.KindConditionalVariableAssignStmt,
			cst.KindSelectedVariableAssignStmt:
			assigned = true
		case cst.KindAssociationList, cst.KindWaitStmt,
			cst.KindProcedureCallStmt:
			return true
		case cst.KindProcessStmt:
			// Copied by a combinational process it may be a clock; read
			// by a clocked one it is data.
			return assigned && !clocked(n)
		case cst.KindEntityDecl, cst.KindArchitectureBody:
			return true
		}
	}
	return true
}

// clocked reports a process that tests a clock edge.
func clocked(n cst.Node) bool {
	tick := false
	for t := range n.DescendantTokens() {
		s := strings.ToLower(t.Text())
		if s == "rising_edge" || s == "falling_edge" ||
			tick && s == "event" {
			return true
		}
		tick = s == "'"
	}
	return false
}
