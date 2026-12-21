package target

import (
	"math/bits"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// maxWidth bounds the nets of one port; no package has as many pins.
const maxWidth = 1 << 14

// Ports returns the ports of an entity as synthesis names them, with
// its generics at their defaults.
func Ports(res *sema.Result, u *sema.Unit) *constraint.Top {
	top := &constraint.Top{Name: u.Decl.Text}
	ev := sema.NewEvaluator(res, 0)
	for _, d := range portDecls(u) {
		if d.Kind == sema.DeclGeneric {
			if d.Value != nil {
				if v, err := ev.Value(d.Value); err == nil {
					ev = ev.Bind(d, v)
				}
			}
			continue
		}
		p := constraint.Port{Ident: d.Text, Mode: modeNames[d.Mode]}
		if d.File != nil {
			p.Path = d.File.Path
			p.Line, p.Col = d.File.Lines.LineCol(d.Span.Start)
			_, p.EndCol = d.File.Lines.LineCol(d.Span.End)
		}
		if t, err := ev.Layout(d.Type); err == nil && d.Type != nil {
			shape(&p, t)
		}
		top.Ports = append(top.Ports, p)
	}
	return top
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

// PortDecl returns the declaration of port i of Ports.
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
	if t.Kind == eval.KindArray && len(t.Bounds) == 1 {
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
func notClock(res *sema.Result, u *sema.Unit) func(int) bool {
	if !slices.ContainsFunc(res.Units, func(a *sema.Unit) bool {
		return a.Kind == sema.UnitArchitecture && a.Of == u.Name &&
			a.Library == u.Library && !a.Opaque
	}) {
		return nil // a black box
	}
	return func(i int) bool {
		d := PortDecl(u, i)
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
