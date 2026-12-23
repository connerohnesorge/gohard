package hier

// checks.go binds generics and runs the per-instance static checks
// (#34): what elaboration evaluates under an instance's generics. An
// error that does not depend on the instance (Evaluator.Track) is the
// unit's and sema reports it once; the others name the instance.

import (
	"cmp"
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// defaults binds every generic of a top to its value in
// Options.Generics, else to its default.
func (b *builder) defaults(in *Instance) {
	set := map[sema.Key]string{}
	for _, o := range b.o.Generics {
		set[sema.IdentKey(o.Name)] = o.Value
	}
	for _, g := range interfaceDecls(in.Entity.Region, true) {
		gen := Generic{Decl: g}
		if text, ok := set[g.Name]; ok && g.Kind == sema.DeclGeneric {
			delete(set, g.Name)
			b.override(in, &gen, text)
		} else if g.Kind == sema.DeclGeneric && g.Value != nil {
			b.value(in, &gen, in.ev, in.ev, g.Value, g)
		} else {
			gen.Err = eval.NotStatic("generic " + g.Text)
		}
		if gen.Known {
			in.ev = in.ev.Bind(g, gen.Value)
		}
		in.Generics = append(in.Generics, gen)
	}
	for _, o := range b.o.Generics {
		if _, unused := set[sema.IdentKey(o.Name)]; unused {
			b.out.BadGenerics = append(b.out.BadGenerics,
				in.Path+" has no generic constant "+o.Name)
		}
	}
}

// override gives gen the value of text.
func (b *builder) override(in *Instance, gen *Generic, text string) {
	t, err := in.ev.Layout(gen.Decl.Type)
	if err == nil {
		gen.Value, err = eval.Parse(text, t)
	}
	if err == nil {
		gen.Value, err = eval.Check(gen.Value, t)
	}
	if gen.Err, gen.Known = err, err == nil; err != nil {
		b.out.BadGenerics = append(b.out.BadGenerics,
			"generic "+gen.Decl.Text+": "+err.Error())
	}
}

// generics binds the generics of the instance created by s. The
// actuals of s are evaluated by the parent's evaluator. For a component
// instance the component's generics are bound first (actual or
// component default); the entity's generics then take the binding's
// generic map actual, else the component generic of the same name
// (the default binding, LRM 7.3.3), else their own default.
func (b *builder) generics(in *Instance, s *sema.Stmt, bd *binding,
	parent *sema.Evaluator,
) {
	actual, isPartial := genericActuals(s)
	comp, bindEv := b.component(in, s, parent)
	child := b.base.Fresh()
	for _, g := range interfaceDecls(in.Entity.Region, true) {
		gen := Generic{Decl: g}
		ba := bd.generic(g)
		cg, fromComp := comp[g.Name]
		fromComp = fromComp && !bd.generics
		switch {
		case g.Kind == sema.DeclGenericType:
			var t *sema.Type
			switch {
			case ba != nil && ba.actual != nil &&
				ba.actual.Kind == sema.ExprTypeMark:
				t = ba.actual.Type
			case s.Component == nil:
				if a := actual(g); a != nil &&
					a.Kind == sema.ExprTypeMark {
					t = a.Type
				}
			case fromComp:
				t = cg.Type
			}
			if t != nil {
				gen.Type = t
				child = child.BindType(g, t)
			}
		case g.Kind != sema.DeclGeneric:
		case s.Component == nil && isPartial(g):
			gen.Err = eval.NotStatic("generic " + g.Text)
		case ba != nil && ba.part:
			gen.Err = eval.NotStatic("generic " + g.Text)
		case ba != nil:
			b.value(in, &gen, bindEv, child, ba.actual, g)
		case s.Component == nil && actual(g) != nil:
			b.value(in, &gen, parent, child, actual(g), g)
		case s.Component != nil && fromComp:
			if cg.Known {
				b.check(in, &gen, child, cg.Value, g)
			} else {
				gen.Err = cg.Err
			}
		case g.Value != nil:
			b.value(in, &gen, child, child, g.Value, g)
		default:
			gen.Err = eval.NotStatic("generic " + g.Text)
		}
		if gen.Known {
			child = child.Bind(g, gen.Value)
		}
		in.Generics = append(in.Generics, gen)
	}
	in.ev = child
	if s.Component != nil && !bd.generics {
		b.unmatched(in, true)
	}
	if bd.mapped && s.Component != nil {
		in.Local = &Instance{Kind: KindComponent, Path: in.Path,
			Component: s.Component, Stmt: s, Ports: in.Ports, ev: bindEv,
			parent: in.parent}
		in.Ports = bd.ports
	}
}

// blockGenerics binds the generics of the block in, which s creates: to
// the actuals of its generic map, else to their defaults (LRM 9.2). The
// names of the architecture around are visible in both.
func (b *builder) blockGenerics(in *Instance, s *sema.Stmt) {
	outer := in.ev
	for _, g := range interfaceDecls(s.Region, true) {
		gen := Generic{Decl: g, Err: eval.NotStatic("generic " + g.Text)}
		e, ev := g.Value, in.ev
		for _, as := range s.Generics {
			switch {
			case as.Formal != g:
			case !wholeFormal(as):
				e = nil
			case as.Actual != nil && as.Actual.Kind != sema.ExprOpen:
				e, ev = as.Actual, outer
			}
		}
		switch {
		case e == nil:
		case g.Kind == sema.DeclGenericType:
			if e.Kind == sema.ExprTypeMark {
				gen.Type = e.Type
				in.ev = in.ev.BindType(g, e.Type)
			}
		case g.Kind == sema.DeclGeneric:
			gen.Err = nil
			b.value(in, &gen, ev, in.ev, e, g)
		}
		if gen.Known {
			in.ev = in.ev.Bind(g, gen.Value)
		}
		in.Generics = append(in.Generics, gen)
	}
}

// genericActuals returns the actual of each generic that the generic map
// of s associates as a whole, and reports whether one is associated
// element by element: the value of such a one is not computed here.
func genericActuals(s *sema.Stmt) (actual func(*sema.Decl) *sema.Expr,
	isPartial func(*sema.Decl) bool,
) {
	partial := map[*sema.Decl]bool{}
	for _, as := range s.Generics {
		if as.Formal != nil && !wholeFormal(as) {
			partial[as.Formal] = true
		}
	}
	actual = func(g *sema.Decl) *sema.Expr {
		for _, as := range s.Generics {
			if as.Formal == g && !partial[g] {
				return as.Actual
			}
		}
		return nil
	}
	return actual, func(g *sema.Decl) bool { return partial[g] }
}

// component binds the generics of the component that s instantiates, if
// it does. The evaluator is for the actuals of a binding indication and
// the ports of the component. Without an entity the arrays among them
// matter only if a port or another generic names them, and not the
// contents of a memory.
func (b *builder) component(in *Instance, s *sema.Stmt,
	parent *sema.Evaluator,
) (map[sema.Key]Generic, *sema.Evaluator) {
	actual, isPartial := genericActuals(s)
	comp := map[sema.Key]Generic{}
	compEv := b.base.Fresh()
	// The actuals of a binding indication see the generics of the
	// component and the names of the block around the instance (#130).
	bindEv := parent
	if bindEv == nil {
		bindEv = compEv
	}
	if s.Component != nil {
		for _, g := range interfaceDecls(s.Component.Region, true) {
			gen := Generic{Decl: g}
			a := actual(g)
			switch {
			case g.Kind == sema.DeclGenericType:
				if a != nil && a.Kind == sema.ExprTypeMark {
					gen.Type = a.Type
					compEv = compEv.BindType(g, a.Type)
					bindEv = bindEv.BindType(g, a.Type)
				}
			case g.Kind != sema.DeclGeneric:
			case in.Kind == KindUnbound && !g.Type.IsScalar() &&
				!namedInside(s.Component, g):
				gen.Err = eval.NotStatic("generic " + g.Text)
			case isPartial(g):
				gen.Err = eval.NotStatic("generic " + g.Text)
			case a != nil:
				b.value(in, &gen, parent, compEv, a, g)
			case g.Value != nil:
				b.value(in, &gen, compEv, compEv, g.Value, g)
			default:
				gen.Err = eval.NotStatic("generic " + g.Text)
			}
			if gen.Known {
				compEv = compEv.Bind(g, gen.Value)
				bindEv = bindEv.Bind(g, gen.Value)
			}
			comp[g.Name] = gen
		}
	}
	return comp, bindEv
}

// namedInside reports whether the declaration of the component comp
// names its generic g elsewhere than where it declares it.
func namedInside(comp, g *sema.Decl) bool {
	if comp.Unit == nil {
		return false
	}
	in := comp.Region.Span
	refs := comp.Unit.Refs // sorted
	i, _ := slices.BinarySearchFunc(refs, in.Start,
		func(x sema.Ref, at int) int {
			return cmp.Compare(x.Span.Start, at)
		})
	for _, x := range refs[i:] {
		if x.Span.Start >= in.End {
			break
		}
		if x.Decl == g && x.Span != g.Span {
			return true
		}
	}
	return false
}

// value evaluates the actual e of the generic gen with ev and checks
// it against the formal's subtype, which fev evaluates (the instance's
// generics declared before the formal, LRM 6.5.6.2).
func (b *builder) value(in *Instance, gen *Generic, ev, fev *sema.Evaluator,
	e *sema.Expr, formal *sema.Decl,
) {
	if b.skip(in, nil, cst.Node{}, nil) {
		gen.Err = eval.ErrBudget
		return
	}
	// An actual is code of the parent instance, a default of in.
	ctx := in
	if in.parent != nil && ev == in.parent.ev {
		ctx = in.parent
	}
	nev := named(ev, ctx, in, e)
	v, err := nev.Value(e)
	b.spend(nev)
	if err != nil {
		b.genericError(in, gen, err)
		return
	}
	b.check(in, gen, fev, v, formal)
}

// check checks the value v of generic gen against the formal's
// subtype (evaluated by ev) and records it.
func (b *builder) check(in *Instance, gen *Generic, ev *sema.Evaluator,
	v eval.Value, formal *sema.Decl,
) {
	var err error
	if formal != nil {
		if t, terr := ev.Layout(formal.Type); terr == nil {
			v, err = eval.Check(v, t)
		}
	}
	gen.Value, gen.Err, gen.Known = v, err, err == nil
	if err != nil {
		b.genericError(in, gen, err)
	}
}

func (b *builder) genericError(in *Instance, gen *Generic, err error) {
	gen.Err = err
	switch c := eval.CodeOf(err); {
	case c == eval.ErrCodeBudget:
		b.out.Diagnostics = append(b.out.Diagnostics, b.genericAt(in,
			gen, diag.New(diag.SemaEvalLimit, "generic "+gen.Decl.Text+
				" of "+in.Path)))
		b.out.Incomplete = append(b.out.Incomplete, in.Path)
	case sema.DesignError(c):
		b.out.Diagnostics = append(b.out.Diagnostics, b.genericAt(in,
			gen, diag.New(diag.SemaStaticError, "generic "+
				gen.Decl.Text+": "+err.Error(), in.Path)))
	}
}

// genericAt locates a diagnostic about generic gen of instance in: at
// the instantiation, or for a top (no instantiation) at the generic's
// default value, else its declaration, in the entity's file.
func (b *builder) genericAt(in *Instance, gen *Generic,
	d diag.Diagnostic,
) diag.Diagnostic {
	if in.Stmt != nil {
		return b.at(in.Stmt, d)
	}
	g := gen.Decl
	if g == nil || g.File == nil {
		return d
	}
	if g.Value != nil && !g.Value.Node.IsZero() {
		return inFile(g.File, g.Value.Node, d)
	}
	l, c := g.File.Lines.LineCol(g.Span.Start)
	el, ec := g.File.Lines.LineCol(g.Span.End)
	return d.At(g.File.Path, l, c).To(el, ec)
}

// ports checks the port map of the instance in, and that of the binding
// indication that binds it: the static indices and slices of each actual
// name against the actual's index ranges (under the generics of the
// instance around), and the width of each formal associated as a whole
// (under the instance's generics) against its actual's (#34). The ranges
// of scalar ports are checked by portRange.
func (b *builder) ports(in *Instance) {
	if in.Local != nil {
		b.portMapOf(in, in.Local, in.Local.Ports)
	} else if in.Component != nil {
		b.unmatched(in, false)
	}
	b.portMapOf(in, in, in.Ports)
}

// portMapOf checks the port map as of the instance in, or of its
// component to.
func (b *builder) portMapOf(in, to *Instance, ass []PortAssoc) {
	outer := to.Outer().ev
	for _, as := range ass {
		if as.Actual == nil {
			continue
		}
		var err error
		if outer.Track(func() { err = outer.CheckName(as.Actual) }) {
			if b.instanceError(in, as, err,
				"port map actual of "+in.Path) {
				continue
			}
		}
		if as.Formal == nil || as.Formal.Kind != sema.DeclPort {
			continue
		}
		// The default binding associates the entity port of the same
		// name.
		byName := in.Component != nil && in.Local == nil
		f := as.Formal
		if !byName || !b.portRange(in, to, as, f) {
			if byName {
				f = entityPort(in, f)
			}
			b.portRange(in, to, as, f)
		}
		if !wholeFormal(as.Association) {
			continue
		}
		if f = as.Formal; byName {
			if f = entityPort(in, f); f == nil {
				continue
			}
		}
		ft, err := to.ev.Layout(f.Type)
		if err != nil || ft.Kind != eval.KindArray || ft.Bounds == nil {
			continue
		}
		at, err := outer.Layout(as.Actual.Type)
		if err != nil || at.Kind != eval.KindArray || at.Bounds == nil {
			continue
		}
		fw, aw := ft.Bounds[0].Len(), at.Bounds[0].Len()
		if fw == aw {
			continue
		}
		b.out.Diagnostics = append(b.out.Diagnostics,
			inFile(as.File, as.Actual.Node, diag.New(diag.SemaStaticError,
				"width mismatch: port "+f.Text+" is "+itoa(fw)+
					" wide, its actual is "+itoa(aw), in.Describe())))
	}
}

// unmatched reports the generics, or the ports, of the component of in
// that have none of the same name in its entity: the default binding
// associates each with one (LRM 7.3.3). A stand-in (simulation.models)
// may leave out generics of the unit that it stands in for. A component
// may also have a binding in a configuration declaration that the design
// runs with (--tb), so that the default one does not count.
func (b *builder) unmatched(in *Instance, generics bool) {
	if b.configured {
		return
	}
	formals := interfaceDecls(in.Entity.Region, generics)
	for _, d := range interfaceDecls(in.Component.Region, generics) {
		if slices.ContainsFunc(formals, func(f *sema.Decl) bool {
			return f.Name == d.Name
		}) {
			continue
		}
		standIn := Original(b.r, in.Entity) != nil
		if generics && standIn {
			return
		}
		kind := d.Kind.String()
		what := "component " + in.Component.Text + " has the " + kind +
			" " + d.Text + ", but entity " + in.Entity.Text +
			" has no " + kind + " of that name (LRM 7.3.3)"
		dg := diag.New(diag.SemaStaticError, what, in.Describe())
		if b.r.Lenient {
			dg = diag.New(diag.SemaRelaxed, what+" in "+in.Describe())
		}
		dg = b.at(in.Stmt, dg)
		b.out.Diagnostics = append(b.out.Diagnostics, dg)
		if !standIn { // which has sim/model-ports
			b.out.Unmatched = append(b.out.Unmatched, dg)
		}
	}
}

// Original returns the opaque unit that the entity e stands in for, or
// nil.
func Original(r *sema.Result, e *sema.Decl) *sema.Unit {
	if e == nil || e.Unit == nil || r == nil {
		return nil
	}
	u := e.Unit
	for _, o := range r.Units {
		if o != u && o.Modeled && o.Kind == u.Kind &&
			o.Library == u.Library && o.Name == u.Name {
			return o
		}
	}
	return nil
}

// entityPort returns the port of the entity of in that the port f of the
// component, or of the entity itself, stands for in the default binding;
// nil if there is none.
func entityPort(in *Instance, f *sema.Decl) *sema.Decl {
	var port *sema.Decl
	for _, p := range interfaceDecls(in.Entity.Region, false) {
		if p == f || p.Name == f.Name {
			port = p
		}
	}
	return port
}

// portRange checks the association as of a signal with the port f, or a
// scalar subelement of it (LRM 14.3.5): for a port of mode in or inout
// the subtype of the actual is compatible with that of the formal, for
// one of mode out, inout or buffer the subtype of the formal with that
// of the actual, each after the conversion that the association names.
// Before VHDL-2008 the two had to be the same; the rule of 2008 is used
// for every standard. Lenient analysis allows it, and the simulator then
// checks the values (elab). It reports whether it found an error.
func (b *builder) portRange(in, to *Instance, as PortAssoc,
	f *sema.Decl,
) bool {
	parent := to.Outer().ev
	if f == nil || f.Class == sema.ClassVariable || f.Type.Unknown() ||
		as.Actual.Type.Unknown() || as.File == nil {
		return false
	}
	at, ft := as.Actual.Type, f.Type
	if as.Part != nil {
		ft = as.Part.Type
	}
	if at == ft && wholeFormal(as.Association) || ft.ScalarRange() == nil &&
		at.ScalarRange() == nil {
		return false // no range that the type does not have
	}
	el, _ := cst.As[cst.AssociationElement](as.Node)
	if el.Actual().Kind() == cst.KindInertialActual {
		return false // an expression: its values are checked
	}
	sig := as.Actual
	if (sig.Kind == sema.ExprConversion || sig.Kind == sema.ExprCall) &&
		len(sig.Args) == 1 {
		sig = sig.Args[0]
	}
	if baseSignal(sig) == nil &&
		(sig.Kind != sema.ExprAttr || sig.Attr != "delayed") {
		return false
	}
	formal, err := to.ev.Layout(ft)
	if err != nil || !formal.Kind.IsScalar() {
		return false
	}
	name := "port " + f.Text
	if as.Part != nil {
		name = "port " + SourceText(as.File, as.Part.Node)
	}
	of := as.Text(as.Actual)
	problem := ""
	if f.Mode == sema.ModeIn || f.Mode == sema.ModeNone ||
		f.Mode == sema.ModeInout {
		actual, err := parent.Layout(at)
		if err == nil && !formal.Contains(actual) {
			problem = "the range " + actual.RangeText() + " of " + of +
				" is not within the range " + formal.RangeText() +
				" of " + name
		}
	}
	if problem == "" && f.Mode != sema.ModeLinkage && drivesMode(f.Mode) {
		if t := FormalConversion(b.r, as); t != nil {
			if formal, err = parent.Layout(t); err != nil {
				return false
			}
		}
		actual, err := parent.Layout(sig.Type)
		if err == nil && !actual.Contains(formal) {
			problem = "the range " + formal.RangeText() + " of " + name +
				" is not within the range " + actual.RangeText() +
				" of its actual " + as.Text(sig)
		}
	}
	if problem == "" {
		return false
	}
	dg := diag.New(diag.SemaStaticError, problem, in.Describe())
	if b.r.Lenient {
		dg = diag.New(diag.SemaRelaxed, problem+" in "+in.Describe())
	}
	b.out.Diagnostics = append(b.out.Diagnostics,
		inFile(as.File, as.Actual.Node, dg))
	return true
}

// FormalConversion returns the type that the formal of the association
// as in a port map is converted to, nil when it is not: T of
// T(p) => actual, and the result type of f of f(p) => actual (LRM
// 6.5.7.1).
func FormalConversion(r *sema.Result, as PortAssoc) *sema.Type {
	if x, _ := FormalConverter(r, as); x != nil {
		return x.Type
	}
	return nil
}

// FormalConverter returns the type mark or the function that the
// association as converts its formal with; whole says that the operand is
// the whole port. For a conversion whose name is not known, that of a
// part of a port, it returns a declaration without a type.
func FormalConverter(r *sema.Result, as PortAssoc) (x *sema.Decl,
	whole bool,
) {
	el, ok := cst.As[cst.AssociationElement](as.Node)
	if !ok || as.Part != nil || as.File == nil {
		return nil, false
	}
	c, ok := cst.As[cst.CallOrIndexName](el.Formal().Node)
	if !ok {
		return nil, false
	}
	for a := range c.Args().Items() {
		whole = a.Actual().Kind() == cst.KindSimpleName
	}
	ref, ok := r.RefAt(as.File.Path,
		c.Prefix().Node.LastToken().Span().Start)
	if !ok || ref.Decl == nil || ref.Decl.Denotes() == nil {
		return &sema.Decl{}, false
	}
	if x = ref.Decl.Denotes(); x.Kind == sema.DeclPort {
		return nil, false
	}
	return x, whole
}

// instanceError reports err (a design error or the step limit) found
// while evaluating the actual of as for instance in, and reports whether
// it did.
func (b *builder) instanceError(in *Instance, as PortAssoc, err error,
	what string,
) bool {
	n := as.Actual.Node
	switch c := eval.CodeOf(err); {
	case c == eval.ErrCodeBudget:
		b.out.Diagnostics = append(b.out.Diagnostics, inFile(as.File, n,
			diag.New(diag.SemaEvalLimit, what)))
		b.out.Incomplete = append(b.out.Incomplete, in.Path)
		return true
	case sema.DesignError(c):
		b.out.Diagnostics = append(b.out.Diagnostics, inFile(as.File, n,
			diag.New(diag.SemaStaticError, err.Error(), in.Describe())))
		return true
	}
	return false
}

// wholeFormal reports whether an association names its formal as a
// whole (positional or a simple name), not an element or slice of it
// (individual association) or through a conversion.
func wholeFormal(as sema.Association) bool {
	el, ok := cst.As[cst.AssociationElement](as.Node)
	if !ok {
		return as.Node.IsZero() // by name, for the default binding
	}
	f := el.Formal()
	return f.IsZero() || f.Kind() == cst.KindSimpleName
}

// declarations evaluates, for instance in, the constants and the
// subtypes and initial values of the signals declared in region r (an
// entity, architecture, block or generate body): a value out of range,
// a bad index or a width mismatch that depends on the instance is
// reported naming it.
func (b *builder) declarations(in *Instance, r *sema.Region) {
	if r == nil {
		return
	}
	defer b.assigns(in, r)
	ev := in.ev
	for _, d := range r.Decls {
		if d.Implicit || d.File == nil || b.indep[d] {
			continue
		}
		var (
			err  error
			node cst.Node
			dep  bool
		)
		switch d.Kind {
		case sema.DeclConstant:
			if d.Value == nil {
				continue
			}
			node = d.Value.Node
			if b.skip(in, d.File, node, d) {
				continue
			}
			dep = ev.Track(func() {
				_, err = ev.Constant(d)
				b.spend(ev)
			})
		case sema.DeclSignal, sema.DeclSharedVariable:
			node = d.Node
			if b.skip(in, d.File, node, d) {
				continue
			}
			dep = ev.Track(func() {
				var t *eval.Type
				t, err = ev.Layout(d.Type)
				b.spend(ev)
				if err != nil || d.Value == nil {
					return
				}
				node = d.Value.Node
				var v eval.Value
				// The design's elaboration evaluates it again
				// (internal/elab): its reports are made there.
				prev := ev.Mute(true)
				v, err = ev.Value(d.Value)
				ev.Mute(prev)
				b.spend(ev)
				if err == nil {
					_, err = eval.Check(v, t)
				}
			})
		default:
			continue
		}
		if !dep {
			// Instance-independent: sema reports it with the unit,
			// and no other instance needs to evaluate it again.
			b.indep[d] = true
			continue
		}
		if err == nil {
			continue
		}
		if eval.CodeOf(err) == eval.ErrCodeBudget {
			b.limited[d] = true
		}
		switch c := eval.CodeOf(err); {
		case c == eval.ErrCodeBudget:
			b.out.Diagnostics = append(b.out.Diagnostics, inFile(d.File,
				node, diag.New(diag.SemaEvalLimit, d.Kind.String()+" "+
					d.Text+" of "+in.Path)))
			b.out.Incomplete = append(b.out.Incomplete, in.Path)
		case sema.DesignError(c):
			b.out.Diagnostics = append(b.out.Diagnostics, inFile(d.File,
				node, diag.New(diag.SemaStaticError, d.Kind.String()+
					" "+d.Text+": "+err.Error(), in.Describe())))
		}
	}
}

// assigns checks, for instance in, the concurrent assignments of
// region r (sema.Assign): a width mismatch or an index out of range
// that depends on the instance's generics is reported naming it. One
// that does not is sema's (staticChecks); an assignment in a process
// is checked with its unit only, since its branch may not be taken
// (in a generate body, not at all).
func (b *builder) assigns(in *Instance, r *sema.Region) {
	ev := in.ev
	for _, as := range r.Assigns {
		if as.Seq || b.asgDone[as] {
			continue
		}
		f := r.File
		if b.skip(in, f, as.Target.Node, nil) {
			continue
		}
		var (
			n   cst.Node
			err error
		)
		dep := ev.Track(func() {
			n, err = ev.CheckAssign(as)
			b.spend(ev)
		})
		// sema checks the unit's own bodies but not a generate's
		// (only the alternatives and iterations elaborated exist):
		// here an error that does not depend on the instance is
		// reported once, for the first instance that elaborates it.
		gen := r.Kind == sema.RegionGenerate
		if !dep {
			b.asgDone[as] = true
			if !gen {
				continue
			}
		}
		if err == nil {
			continue
		}
		if n.IsZero() {
			n = as.Target.Node
		}
		switch c := eval.CodeOf(err); {
		case c == eval.ErrCodeBudget:
			b.asgDone[as] = true
			b.out.Diagnostics = append(b.out.Diagnostics, inFile(f, n,
				diag.New(diag.SemaEvalLimit, "assignment to "+
					SourceText(f, as.Target.Node)+" of "+in.Path)))
			b.out.Incomplete = append(b.out.Incomplete, in.Path)
		case sema.DesignError(c):
			if gen {
				b.asgDone[as] = !dep
			}
			if !gen && b.unitError(ev, as) {
				// Found without the instance: sema reports it once.
				b.asgDone[as] = true
				continue
			}
			b.out.Diagnostics = append(b.out.Diagnostics, inFile(f, n,
				diag.New(diag.SemaStaticError, "assignment to "+
					SourceText(f, as.Target.Node)+": "+err.Error(),
					in.Describe())))
		}
	}
}

// unitError reports whether assignment as is wrong without any
// instance's bindings (reading a signal counts as a dependence for
// Track, so the unbound result decides).
func (b *builder) unitError(ev *sema.Evaluator, as *sema.Assign) bool {
	_, err := ev.Fresh().CheckAssign(as)
	return err != nil
}

// skip reports whether the evaluation of declaration d (nil for a
// generic actual) for instance in is skipped: d already exceeded the
// step limit in another instance (one warning stands for all), or the
// whole hierarchy has used its total budget (Options.TotalSteps), in
// which case the first skipped evaluation is warned about at node n
// of file f. A skipped instance is incomplete. This bounds the work of
// one analysis however many instances a design has.
func (b *builder) skip(in *Instance, f *sema.File, n cst.Node,
	d *sema.Decl,
) bool {
	if d != nil && b.limited[d] {
		b.out.Incomplete = append(b.out.Incomplete, in.Path)
		return true
	}
	if b.spent <= b.o.TotalSteps {
		return false
	}
	b.out.Incomplete = append(b.out.Incomplete, in.Path)
	if !b.capped {
		b.capped = true
		w := diag.New(diag.SemaEvalLimit, "the per-instance checks "+
			"from "+in.Path+" on (the hierarchy used its total of "+
			itoa(b.o.TotalSteps)+" steps)")
		if f != nil {
			w = inFile(f, n, w)
		} else {
			w = b.at(in.Stmt, w)
		}
		b.out.Diagnostics = append(b.out.Diagnostics, w)
	}
	return true
}

// spend counts the steps of ev's last evaluation, at most one budget.
func (b *builder) spend(ev *sema.Evaluator) {
	b.spent += min(ev.Used(), b.o.Steps)
}

// SourceText returns the source text of n in f without its trivia.
func SourceText(f *sema.File, n cst.Node) string {
	sp := n.Span()
	if f == nil || sp.Start < 0 || sp.End > len(f.Text) ||
		sp.Start > sp.End {
		return n.Text()
	}
	return string(f.Text[sp.Start:sp.End])
}
