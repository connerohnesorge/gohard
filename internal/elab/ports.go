package elab

import (
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// charging is an Indexer that charges the design's step budget.
type charging struct {
	d  *Design
	ev *sema.Evaluator
}

func (c charging) Value(e *sema.Expr) (eval.Value, error) {
	v, err := c.ev.Value(e)
	if c.d.charge(c.ev.Used(), sim.SrcRef{}) {
		return v, eval.ErrBudget
	}
	return v, err
}

func (c charging) Range(rc *sema.RangeCons) (eval.Range, error) {
	r, err := c.ev.Range(rc)
	if c.d.charge(c.ev.Used(), sim.SrcRef{}) {
		return r, eval.ErrBudget
	}
	return r, err
}

func dirOf(m sema.Mode) trace.Dir {
	switch m {
	case sema.ModeIn:
		return trace.In
	case sema.ModeOut:
		return trace.Out
	case sema.ModeInout:
		return trace.Inout
	case sema.ModeBuffer:
		return trace.Buffer
	case sema.ModeLinkage:
		return trace.Linkage
	case sema.ModeNone:
		return trace.In // a port without a mode is in
	}
	return trace.Inout
}

// ports declares the ports of an entity instance, or of the component
// that a binding's port map stands between (hier.Instance.Local), the
// signals of which are not shown. With stub, in is a component without
// an entity, which has only the ports that are sources. A port whose
// actual is a signal name (or an indexed, sliced or selected name of
// one, with static indices) is collapsed onto the actual's elements; an
// open or unassociated port, a port of the top, or a port with an
// expression actual is a signal of its own, initialized from its default
// or from the actual's value.
func (d *Design) ports(in *hier.Instance, stub bool) {
	if in.Local != nil {
		d.parent[in.Local] = d.parent[in]
		d.ports(in.Local, false)
	}
	parent := d.parent[in]
	if in.Local != nil {
		parent = in.Local
	}
	for _, x := range in.Interface().Decls {
		if d.stopped {
			return
		}
		if stub && (x.Mode == sema.ModeIn || x.Mode == sema.ModeNone) {
			continue // nothing reads it
		}
		if x.Kind == sema.DeclPort && x.Class == sema.ClassVariable {
			d.varPort(in, parent, x)
			continue
		}
		if x.Kind != sema.DeclPort || x.Class == sema.ClassConstant ||
			x.Class == sema.ClassFile {
			continue
		}
		if parent != nil {
			if parts := d.partsOf(in, x); parts != nil {
				d.partialPort(in, parent, x, parts)
				continue
			}
		}
		as := d.assocOf(in, x)
		actual := as.Actual
		var tgt sim.Target
		var shape eval.Value
		collapse := false
		if actual != nil && parent != nil &&
			actual.Kind != sema.ExprOpen && !inertial(as) {
			name := sameValues(actual)
			if stub && d.converts(as, x) {
				// Nothing reads the port, so that what converts the
				// actual for it does not matter.
				if e := operand(name); e != nil {
					name = sameValues(e)
				}
			}
			t, sh, err := d.Target(parent, name,
				charging{d, parent.Evaluator()})
			if d.stopped {
				return
			}
			if err == nil {
				tgt, shape, collapse = t, sh, true
			}
		}
		conv := collapse && d.converts(as, x)
		var shp *eval.Value
		if collapse && !conv {
			shp = &shape
		}
		t, init, ok := d.layout(in, x, shp)
		if !ok {
			continue
		}
		sig := sim.Signal{Path: portPath(in, x), Type: t,
			Init: init, Dir: dirOf(x.Mode), Src: d.declSrc(x)}
		if x.Mode == sema.ModeView && x.View != nil {
			sig.LeafDirs = viewDirs(x.View, init)
			sig.Dir = trace.Inout
		}
		if conv {
			_, whole := hier.FormalConverter(d.r, as)
			if !whole || !t.Constrained() || x.Mode != sema.ModeOut &&
				x.Mode != sema.ModeBuffer &&
				(!stub || x.Mode != sema.ModeInout) {
				d.unsupported(sig.Src, cConversion)
				continue
			}
			d.resolution(&sig, x.Type)
			at := shape.T
			if s := &d.Model.Signals[tgt.Sig]; isLeaf(shape) {
				at = sim.LeafType(s.Type, s.Init, tgt.First)
			}
			d.driveActual(in, parent, x, d.add(in, x, sig), tgt, at, as)
			continue
		}
		if collapse && leaves(init) == tgt.N {
			sig.Collapsed, sig.Of, sig.Offset = true, tgt.Sig, tgt.First
			d.sourceOf(&sig, x)
		} else {
			if collapse {
				d.runtime(sig.Src, in.Path, eval.LengthError(
					int64(tgt.N), int64(leaves(init))))
				continue
			}
			if actual != nil && actual.Kind != sema.ExprOpen &&
				parent != nil {
				// An expression actual (a constant, a function of
				// constants): the port's initial value.
				ev := parent.Evaluator()
				v, err := ev.ValueAs(actual, t)
				if d.charge(ev.Used(), sig.Src) {
					return
				}
				if err == nil {
					if v, err = eval.Check(v, t); err == nil {
						sig.Init = v
					}
				}
				if err != nil && dirOf(x.Mode) == trace.In {
					d.resolution(&sig, x.Type)
					d.drivePort(in, parent, d.add(in, x, sig), as)
					continue
				}
				if err != nil {
					d.unsupported(sig.Src, "port actual "+
						"that is not a signal name or a static value")
				}
			}
			d.resolution(&sig, x.Type)
		}
		id := d.add(in, x, sig)
		if sig.Collapsed {
			init.T = t
			d.portValues(in, parent, x, id, 0, init, tgt, shape, as)
		}
	}
}

// sourceOf completes the signal s of the port x, which is associated with
// a signal, with what matters if the port is a source of it (LRM
// 14.7.3.2).
func (d *Design) sourceOf(s *sim.Signal, x *sema.Decl) {
	if x.Mode != sema.ModeIn && x.Mode != sema.ModeNone &&
		x.Mode != sema.ModeLinkage {
		d.resolution(s, x.Type)
	}
}

// portPath is the path of the signal of the port x of in. That of a
// component has the component's name in it, as the entity may have a port
// of the same name.
func portPath(in *hier.Instance, x *sema.Decl) string {
	p := in.Path + "."
	if in.Kind == hier.KindComponent {
		p += string(in.Component.Name) + "."
	}
	return p + string(x.Name)
}

// drivePort adds the process that assigns the expression actual of the
// instance in's association to its port id (LRM 6.5.6.3).
func (d *Design) drivePort(in, parent *hier.Instance, id sim.SigID,
	as hier.PortAssoc,
) {
	actual := as.Actual
	s := d.Model.Signals[id]
	tgt := sim.Target{Sig: id, N: leaves(s.Init)}
	d.addDriver(in, parent, as.File, sim.Process{Path: s.Path + ".actual",
		Src:     srcOf(as.File, actual.Node.Span()),
		Modeled: d.standIn(parent), Drivers: []sim.Target{tgt},
		Converts: d.converted(parent, as)},
		&Proc{Actual: actual, Target: tgt, Type: s.Type})
}

// inertial reports whether the actual of as is an expression even if it
// is the name of a signal (LRM 6.5.7.1).
func inertial(as hier.PortAssoc) bool {
	el, ok := cst.As[cst.AssociationElement](as.Node)
	return ok && el.Actual().Kind() == cst.KindInertialActual
}

// converted returns the signal whose value the actual of as, a name in
// the instance in, converts: that of a type conversion or a function
// call with one argument, which is the name of a signal (LRM 6.5.7.1).
// It is nil if the actual is another expression.
func (d *Design) converted(in *hier.Instance, as hier.PortAssoc,
) []sim.SigID {
	e := operand(as.Actual)
	if inertial(as) || e == nil {
		return nil
	}
	t, ok := d.staticTarget(in, e, in.Evaluator())
	if !ok {
		return nil
	}
	return []sim.SigID{t.Sig}
}

// operand returns the name that e converts with a type conversion or a
// function call of one argument, or nil if e is another expression.
func operand(e *sema.Expr) *sema.Expr {
	if len(e.Args) != 1 || e.Args[0] == nil ||
		e.Kind != sema.ExprConversion && (e.Kind != sema.ExprCall ||
			e.Node.Kind() == cst.KindUnaryExpr) {
		return nil
	}
	switch e.Args[0].Kind {
	case sema.ExprName, sema.ExprIndex, sema.ExprSlice, sema.ExprSelect:
		return e.Args[0]
	}
	return nil
}

// addDriver adds the process p, which runs pr in the instance parent for
// the port map of the instance in, written in file.
func (d *Design) addDriver(in, parent *hier.Instance, f *sema.File,
	p sim.Process, pr *Proc,
) {
	pr.Index, pr.Path = len(d.Model.Processes), p.Path
	pr.Inst, pr.Stmt = parent, in.Stmt
	pr.Ev, pr.File = parent.Evaluator(), f
	d.Model.Processes = append(d.Model.Processes, p)
	d.Procs = append(d.Procs, pr)
}

// varPort binds the variable port x of entity instance in (VHDL-2019,
// LRM 6.5.2) to the shared object its actual denotes, so the port and
// the actual are one object: a shared variable of an enclosing
// instance or a package, or the object of a variable port of the
// enclosing entity (bound before, as elaboration goes top down). An
// open port, or a port of the top, is an object of its own, created
// with the shared variables.
func (d *Design) varPort(in, parent *hier.Instance, x *sema.Decl) {
	k := sharedKey{in, x}
	if a := d.actualOf(in, x); a != nil && parent != nil &&
		a.Kind != sema.ExprOpen {
		b, ok := d.boundVar(parent, a)
		if !ok {
			d.unsupported(d.declSrc(x), "variable port actual that is "+
				"not a shared variable or a variable port")
			return
		}
		k = b
	}
	if k.in == in && k.d == x {
		d.ownPorts = append(d.ownPorts, k)
	}
	d.varPorts[sigKey{in, x}] = k
}

// boundVar returns the shared object the variable port actual a
// denotes in instance parent.
func (d *Design) boundVar(parent *hier.Instance, a *sema.Expr) (sharedKey,
	bool,
) {
	a = sema.Unalias(a) // alias al is sv: the port is bound to sv
	if a == nil || a.Kind != sema.ExprName || a.Decl == nil {
		return sharedKey{}, false
	}
	x := a.Decl.Denotes()
	switch {
	case x.Kind == sema.DeclSharedVariable:
		for p := parent; p != nil; p = d.parent[p] {
			if declares(p, x.Parent) {
				return sharedKey{p, x}, true
			}
		}
		return sharedKey{nil, x}, true
	case x.Kind == sema.DeclPort && x.Class == sema.ClassVariable:
		return d.varPortKey(parent, x)
	}
	return sharedKey{}, false
}

// sameValues returns the operand of a type conversion actual that
// changes no scalar value, only the subtype (std_logic(u) of a
// std_ulogic u, or between arrays of one element base type): the port
// then shares the operand's net elements (LRM 6.5.7.1, 9.3.6). Any
// other actual is returned as it is.
func sameValues(e *sema.Expr) *sema.Expr {
	for e != nil && e.Kind == sema.ExprConversion && len(e.Args) == 1 &&
		e.Args[0] != nil && sameLeaves(e.Type, e.Args[0].Type) {
		e = e.Args[0]
	}
	return e
}

// sameLeaves reports whether values of a and b have the same scalar
// subelements of the same base types.
func sameLeaves(a, b *sema.Type) bool {
	if a.Unknown() || b.Unknown() {
		return false
	}
	ab, bb := a.Base(), b.Base()
	if ab == bb {
		return true
	}
	if ab.Class != sema.TypeArray || bb.Class != sema.TypeArray ||
		a.Dims() != b.Dims() {
		return false
	}
	return sameLeaves(a.ElemType(), b.ElemType())
}

// partsOf returns the subelement associations of entity port x of in
// (LRM 6.5.7.1), or nil when x is associated as a whole.
func (d *Design) partsOf(in *hier.Instance, x *sema.Decl,
) []hier.PortAssoc {
	var out []hier.PortAssoc
	for _, a := range in.Ports {
		if a.Part != nil && a.Formal != nil && (a.Formal == x ||
			a.Formal.Name == x.Name && a.Formal.Kind == sema.DeclPort) {
			out = append(out, a)
		}
	}
	return out
}

// partialPort declares port x of in, associated subelement by
// subelement: each formal part shares the net elements of its actual,
// so the port is the concatenation of the actuals' parts.
func (d *Design) partialPort(in, parent *hier.Instance, x *sema.Decl,
	parts []hier.PortAssoc,
) {
	t, init, ok := d.layout(in, x, nil)
	if !ok {
		return
	}
	src := d.declSrc(x)
	ix := charging{d, parent.Evaluator()}
	type piece struct {
		first int
		tgt   sim.Target
		// sub is the part of the port, act the part of the actual.
		sub, act eval.Value
		as       hier.PortAssoc
	}
	var ps []piece
	for _, a := range parts {
		_, first, sub, err := partFrom(a.Part, ix,
			func(*sema.Expr) (sim.SigID, int, eval.Value, error) {
				return 0, 0, init, nil
			})
		if d.stopped {
			return
		}
		if err != nil {
			d.runtime(src, in.Path, err)
			return
		}
		if a.Actual == nil || a.Actual.Kind == sema.ExprOpen {
			d.unsupported(src, "port associated in part with open")
			return
		}
		tgt, shape, err := d.Target(parent, sameValues(a.Actual), ix)
		if d.stopped {
			return
		}
		if err != nil || inertial(a) {
			if dirOf(x.Mode) != trace.In || sub.T == nil {
				d.unsupported(src, "port subelement actual that is "+
					"not a signal name")
				return
			}
			// An expression drives a signal of its own, a static one is
			// its initial value.
			ev := parent.Evaluator()
			v, err := ev.ValueAs(a.Actual, sub.T)
			if d.charge(ev.Used(), src) {
				return
			}
			if err == nil {
				v, err = eval.Check(v, sub.T)
			}
			if err == nil {
				sub = v
			}
			id := d.Model.AddSignal(sim.Signal{Path: portPath(in, x) +
				"$" + strconv.Itoa(first), Type: sub.T,
				Init: sub, Dir: trace.In, Src: src,
				Hidden: in.Kind == hier.KindComponent})
			if err != nil {
				d.drivePort(in, parent, id, a)
			}
			tgt = sim.Target{Sig: id, N: leaves(sub)}
		}
		if tgt.N != leaves(sub) {
			d.runtime(src, in.Path, eval.LengthError(int64(leaves(sub)),
				int64(tgt.N)))
			return
		}
		ps = append(ps, piece{first, tgt, sub, shape, a})
	}
	slices.SortStableFunc(ps, func(a, b piece) int {
		return a.first - b.first
	})
	next := 0
	pieces := make([]sim.Target, 0, len(ps))
	for _, p := range ps {
		if p.first != next {
			break
		}
		next += p.tgt.N
		pieces = append(pieces, p.tgt)
	}
	if next != leaves(init) {
		d.unsupported(src, "port whose subelements are not each "+
			"associated exactly once")
		return
	}
	sig := sim.Signal{Path: portPath(in, x), Type: t,
		Init: init, Dir: dirOf(x.Mode), Src: src, Collapsed: true,
		Of: pieces[0].Sig, Offset: -1, Pieces: pieces}
	d.sourceOf(&sig, x)
	id := d.add(in, x, sig)
	for _, p := range ps {
		p.sub.T = sim.LeafType(t, init, p.first)
		d.portValues(in, parent, x, id, p.first, p.sub, p.tgt, p.act, p.as)
	}
}

// actualOf returns the actual associated with entity port x of in, or
// nil.
func (d *Design) actualOf(in *hier.Instance, x *sema.Decl) *sema.Expr {
	return d.assocOf(in, x).Actual
}

// assocOf returns the association of entity port x of in, the zero one
// if there is none. A component instance's formals are the component's ports,
// matched to the entity's by name (default binding).
func (d *Design) assocOf(in *hier.Instance, x *sema.Decl,
) hier.PortAssoc {
	ports := entityPorts(in.Interface())
	pos := slices.Index(ports, x)
	formals := ports
	if in.Component != nil && in.Component.Region != nil {
		formals = entityPorts(in.Component.Region)
	}
	for i, a := range in.Ports {
		switch {
		case a.Formal == x:
			return a
		case a.Formal != nil && a.Formal.Name == x.Name &&
			a.Formal.Kind == sema.DeclPort:
			return a
		case a.Formal == nil && i < len(formals) && i == pos:
			return a // positional
		}
	}
	return hier.PortAssoc{}
}

func entityPorts(r *sema.Region) []*sema.Decl {
	var out []*sema.Decl
	if r == nil {
		return nil
	}
	for _, x := range r.Decls {
		if x.Kind == sema.DeclPort {
			out = append(out, x)
		}
	}
	return out
}

// viewDirs returns the mode of every scalar subelement of a port of
// mode view v (#17): each record element has its view element's mode,
// a nested view recurses and an array view applies to every element.
// Sema has already applied 'converse to the elements.
func viewDirs(v *sema.View, init eval.Value) []trace.Dir {
	var out []trace.Dir
	var walk func(v *sema.View, val eval.Value)
	walk = func(v *sema.View, val eval.Value) {
		for i, f := range val.E {
			var el *sema.ViewElement
			for _, e := range v.Elements {
				if e.Field != nil && e.Field.Pos == i {
					el = e
				}
			}
			if el == nil {
				for range leaves(f) {
					out = append(out, trace.Inout)
				}
				continue
			}
			if el.Mode == sema.ModeView && el.View != nil {
				if el.Array {
					for _, x := range f.E {
						walk(el.View, x)
					}
				} else {
					walk(el.View, f)
				}
				continue
			}
			m := dirOf(el.Mode)
			for range leaves(f) {
				out = append(out, m)
			}
		}
	}
	if init.Kind() == eval.KindRecord {
		walk(v, init)
	}
	return out
}
