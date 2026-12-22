package elab

import (
	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
)

// portrange.go adds the checks of the values that go through a port map
// (sim.RangeCheck). A port shares its nets with the actual, so nothing
// assigns to it and checks the value. The subtypes of the two sides are
// compatible by hier's check (LRM 14.3.5), which leaves the type
// conversions, whose operand can have any value (LRM 9.3.6), and what
// lenient analysis allows.

// cConversion is a conversion of a formal that driveActual cannot do.
const cConversion = "a conversion of an inout port, of a part of a port " +
	"or of an unconstrained port in a port map"

// converts reports whether the association as of port x of instance in
// converts the formal with a function, or to a type with other values,
// so that the port and its actual cannot share a net.
func (d *Design) converts(in *hier.Instance, as sema.Association,
	x *sema.Decl,
) bool {
	c, whole := hier.FormalConverter(d.r, in.Stmt, as)
	return c != nil && (!whole || !c.Kind.IsTypeMark() ||
		!sameLeaves(x.Type, c.Type))
}

// Converted reports whether the port map of the instance in converts the
// port x of its entity or component to other values.
func (d *Design) Converted(in *hier.Instance, x *sema.Decl) bool {
	for _, a := range in.Stmt.Ports {
		if a.Formal != nil && a.Formal.Kind == sema.DeclPort &&
			a.Formal.Name == x.Name && d.converts(in, a, x) {
			return true
		}
	}
	return false
}

// driveActual adds the process that assigns the port id of instance in,
// which is the declaration x, to the part tgt, of the type t, of its
// actual, after the conversion that the formal of as names (LRM
// 6.5.7.1). Like the process of an expression (drivePort) it takes a
// delta cycle, which the conversion of the standard does not.
func (d *Design) driveActual(in, parent *hier.Instance, x *sema.Decl,
	id sim.SigID, tgt sim.Target, t *eval.Type, as sema.Association,
) {
	f := d.fileOf(parent)
	n := cst.AssociationElement{Node: as.Node}.Formal().Node
	c, _ := hier.FormalConverter(d.r, in.Stmt, as)
	// The function and the type mark are names of parent, and the port
	// is not: it gets a declaration of its own there.
	port := &sema.Decl{Kind: x.Kind, Class: x.Class, Name: x.Name,
		Text: x.Text, Type: x.Type, Mode: x.Mode}
	d.sigs[sigKey{parent, port}] = id
	e := &sema.Expr{Kind: sema.ExprConversion, Node: n, Type: c.Type,
		Args: []*sema.Expr{{Kind: sema.ExprName, Node: n, Decl: port,
			Type: x.Type}}}
	if !c.Kind.IsTypeMark() {
		e.Kind, e.Decl = sema.ExprCall, c
		e.Formals = c.Params
	}
	d.addDriver(in, parent, sim.Process{
		Path: d.Model.Signals[id].Path + ".formal",
		Src:  srcOf(f, n.Span()), Modeled: d.standIn(in),
		Drivers: []sim.Target{tgt}}, &Proc{Actual: e, Target: tgt,
		Type: t})
}

// portValues adds the checks of port id of instance in, whose leaves
// from first on, of the shape port, as associates with the part tgt, of
// the shape act, of a signal.
func (d *Design) portValues(in, parent *hier.Instance, x *sema.Decl,
	id sim.SigID, first int, port eval.Value, tgt sim.Target,
	act eval.Value, as sema.Association,
) {
	if isLeaf(act) { // the values of an array may have a wider type
		s := &d.Model.Signals[tgt.Sig]
		act.T = sim.LeafType(s.Type, s.Init, tgt.First)
	}
	a := as.Actual
	f := d.fileOf(parent)
	c := sim.RangeCheck{Sig: id, First: first, Inst: in.Path,
		Src: srcOf(f, a.Node.Span())}
	name := func(e *sema.Expr) string {
		return hier.SourceText(f, e.Node)
	}
	dir := x.Mode
	if dir == sema.ModeIn || dir == sema.ModeNone ||
		dir == sema.ModeInout || dir == sema.ModeView {
		c.To, c.Elem = "port "+x.Text, true
		inner := sameValues(a)
		c.Of = name(inner)
		from := act.T
		var conv []*sema.Expr // innermost first
		for e := a; e != inner; e = e.Args[0] {
			conv = append([]*sema.Expr{e}, conv...)
		}
		for _, e := range conv {
			t, ok := d.layoutOf(parent, e.Type)
			if !ok {
				return
			}
			if !t.Contains(from) {
				v := c
				v.To, v.Elem = name(e), false
				d.rangeChecks(v, t, port)
			}
			from = t
		}
		if !port.T.Contains(from) {
			d.rangeChecks(c, port.T, port)
		}
	}
	if dir != sema.ModeIn && dir != sema.ModeNone &&
		dir != sema.ModeLinkage {
		c.Of, c.Elem = "port "+x.Text, false
		from := port.T
		if ct := hier.FormalConversion(d.r, in.Stmt, as); ct != nil {
			t, ok := d.layoutOf(parent, ct)
			if !ok {
				return
			}
			if !t.Contains(from) {
				c.To = hier.SourceText(f, cst.AssociationElement{
					Node: as.Node}.Formal().Node)
				d.rangeChecks(c, t, port)
			}
			from = t
		}
		if !act.T.Contains(from) {
			c.To = "its actual " + name(sameValues(a))
			d.rangeChecks(c, act.T, port)
		}
	}
}

// layoutOf is the layout of t in the instance in.
func (d *Design) layoutOf(in *hier.Instance, t *sema.Type) (*eval.Type,
	bool,
) {
	ev := in.Evaluator()
	l, err := ev.Layout(t)
	return l, !d.charge(ev.Used(), sim.SrcRef{}) && err == nil
}

// rangeChecks adds c for the leaves of a value of the shape v, with the
// scalar subtypes of t: one check for each run of leaves that a scalar
// or an array of scalars makes, where the subtype has a range.
func (d *Design) rangeChecks(c sim.RangeCheck, t *eval.Type, v eval.Value) {
	if t == nil {
		return
	}
	switch {
	case isLeaf(v):
		c.N, c.Type = 1, t
		d.Model.Ranges = append(d.Model.Ranges, c)
	case t.Kind == eval.KindArray && t.Elem != nil &&
		t.Elem.Kind.IsScalar():
		if len(v.E) > 0 {
			c.N, c.Type = len(v.E), t.Elem
			d.Model.Ranges = append(d.Model.Ranges, c)
		}
	default:
		for i, e := range v.E {
			f := t.Elem
			if t.Kind == eval.KindRecord {
				if i >= len(t.Fields) {
					return
				}
				f = t.Fields[i].Type
			}
			d.rangeChecks(c, f, e)
			c.First += leaves(e)
		}
	}
}

// resolvedValues adds the check that the result of a resolution function
// is a value of signal id (LRM 14.7.3.4).
func (d *Design) resolvedValues(id sim.SigID) {
	s := &d.Model.Signals[id]
	check := func(r sim.Resolver, first, n int) {
		f, ok := r.(*FuncResolver)
		if !ok || f.native || f.out == nil {
			return
		}
		t := sim.LeafType(s.Type, s.Init, first)
		if t == nil || t.Contains(f.out) {
			return
		}
		d.Model.Ranges = append(d.Model.Ranges, sim.RangeCheck{Sig: id,
			First: first, N: n, Type: t, Of: "function " + f.Fn.Text,
			To: "signal " + s.Path, Elem: true, Inst: d.Top.Path,
			Src: s.Src})
	}
	if s.Resolve != nil && len(s.LeafResolve) == 0 {
		if n := leaves(s.Init); n > 0 {
			check(s.Resolve, 0, n)
		}
	}
	for i, r := range s.LeafResolve {
		check(r, i, 1)
	}
}
