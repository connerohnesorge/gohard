package sema

// bindmap.go types the generic and port maps of binding indications
// (LRM 7.3.2.1) with what the names in them denote: the formals are
// those of the entity, the actuals the local generics and ports of the
// component and the names of the block around the instance (LRM 12.1). A
// configuration declaration does not depend on the architecture it
// configures, so its maps are typed once every unit is analyzed.

import (
	"math"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/token"
)

// AspectDecl returns the entity or the configuration that the entity
// aspect ea in unit u names, and the architecture it names (zero if it
// names none).
func (u *Unit) AspectDecl(ea cst.EntityAspect) (d *Decl, arch cst.Token) {
	if ea.IsZero() || !ea.Node.Token(token.KwOpen, 0).IsZero() {
		return nil, arch
	}
	n := ea.Unit().Node
	if c, ok := cst.As[cst.CallOrIndexName](n); ok {
		n = c.Prefix().Node
		for item := range c.Args().Items() {
			arch = item.Actual().Node.FirstToken()
			break
		}
	} else if !ea.Node.Token(token.LParen, 0).IsZero() {
		arch = ea.Node.Token(token.Identifier, 0)
	}
	if n.IsZero() {
		return nil, arch
	}
	ref, ok := refAt(u.Refs, n.LastToken().Span().Start)
	if !ok || ref.Decl == nil {
		return nil, arch
	}
	return ref.Decl.Denotes(), arch
}

// ConfigSpecOf returns the configuration specification of the
// declarative part of owner (an architecture body, a block statement or
// a generate body) that applies to the component instance s.
func ConfigSpecOf(owner cst.Node, s *Stmt) (cst.ConfigurationSpec, bool) {
	decls := declarativePartOf(owner)
	if decls.IsZero() {
		return cst.ConfigurationSpec{}, false
	}
	var cfs []cst.ConfigurationSpec
	var specs []cst.ComponentSpecification
	for item := range decls.Nodes() {
		if item.Kind() == cst.KindConfigurationSpec && !item.Inactive() {
			cf := cst.ConfigurationSpec{Node: item}
			cfs = append(cfs, cf)
			specs = append(specs, cf.Spec())
		}
	}
	for _, cf := range cfs {
		if SpecApplies(cf.Spec(), s, specs) {
			return cf, true
		}
	}
	return cst.ConfigurationSpec{}, false
}

func declarativePartOf(n cst.Node) cst.Node {
	switch n.Kind() {
	case cst.KindArchitectureBody:
		return cst.ArchitectureBody{Node: n}.Decls().Node
	case cst.KindBlockStmt:
		return cst.BlockStmt{Node: n}.Decls().Node
	case cst.KindGenerateBody:
		return cst.GenerateBody{Node: n}.Decls().Node
	}
	return cst.Node{}
}

// SpecApplies reports whether the component specification sp applies to
// the instance s; all is every specification of the same declarative part
// or block configuration (for `others`).
func SpecApplies(sp cst.ComponentSpecification, s *Stmt,
	all []cst.ComponentSpecification,
) bool {
	if s.Component == nil || s.Label == nil {
		return false
	}
	names := func(sp cst.ComponentSpecification) bool {
		comp := sp.Component().Node
		return !comp.IsZero() &&
			TokenKey(comp.LastToken()) == s.Component.Name
	}
	labels := func(sp cst.ComponentSpecification) bool {
		for tok := range sp.Instances().Labels() {
			if TokenKey(tok) == s.Label.Name {
				return true
			}
		}
		return false
	}
	if !names(sp) {
		return false
	}
	insts := sp.Instances()
	if !insts.Node.Token(token.KwAll, 0).IsZero() {
		return true
	}
	if !insts.Node.Token(token.KwOthers, 0).IsZero() {
		return !slices.ContainsFunc(all,
			func(o cst.ComponentSpecification) bool {
				return !o.Node.Equal(sp.Node) && names(o) && labels(o)
			})
	}
	return labels(sp)
}

// scratch returns an analyzer that types nodes of the analyzed unit u in
// the region reg, with the generics and ports of comp, if not nil,
// visible before it. What it records goes to a unit of its own, whose
// level lets it read every unit. The result r is only read.
func (r *Result) scratch(u *Unit, reg *Region, comp *Decl, sp cst.Range,
) *analyzer {
	x := &Unit{Kind: u.Kind, Name: u.Name, Library: u.Library, Of: u.Of,
		File: u.File, Node: u.Node, Lib: u.Lib, Index: -1,
		Level: math.MaxInt}
	a := &analyzer{s: &session{std: r.Standard, base: r.Bundle,
		cfg: config.Config{Lenient: r.Lenient}, libs: r.libs}, u: x,
		f: u.File, std: r.Standard, cur: reg}
	if comp != nil && comp.Region != nil {
		a.cur = &Region{Kind: RegionComponent, Owner: comp, Parent: reg,
			File: u.File, Span: sp, Unit: x,
			Includes: []*Region{comp.Region}}
	}
	return a
}

// A BoundMap is the typed generic and port map of a binding indication.
type BoundMap struct {
	Generics, Ports []Association
	Diagnostics     []diag.Diagnostic
	refs            []Ref
}

// BindingMaps types the maps of the binding indication b, written in
// unit u, that binds an instance of the component comp in the region reg
// to an entity with the interface ent. primary says that b has to
// associate every port that needs an actual.
func (r *Result) BindingMaps(u *Unit, reg *Region, comp *Decl,
	ent *Region, b cst.BindingIndication, primary bool,
) BoundMap {
	in := func(reg *Region) BoundMap {
		a := r.scratch(u, reg, comp, b.Node.Span())
		gs := a.assocMap(b.GenericMap().List(), ent, DeclGeneric)
		n := len(a.u.diags)
		ps := a.assocMap(b.PortMap().List(), ent, DeclPort)
		a.bindingPorts(ps, ent, b, primary)
		// The errors of the generic map are reported where the generics
		// get their values.
		return BoundMap{gs, ps, a.u.diags[n:], a.u.Refs}
	}
	m := in(reg)
	if len(m.Diagnostics) > 0 && u.Context != nil {
		// Names that only the unit itself makes visible.
		if m2 := in(u.Context); len(m2.Diagnostics) == 0 {
			return m2
		}
	}
	return m
}

// bindingPorts checks the associations as of the port map of the
// binding indication b with the ports of the entity interface region.
func (a *analyzer) bindingPorts(as []Association, region *Region,
	b cst.BindingIndication, primary bool,
) {
	pm := b.PortMap()
	if pm.IsZero() {
		return
	}
	at := pm.Node
	if !primary {
		at = cst.Node{} // the primary binding associates the others
	}
	a.mapRules(as, region, DeclPort, at)
}

// openMaps reports the maps of a binding indication whose entity aspect
// is open (LRM 7.3.2.2).
func (a *analyzer) openMaps(b cst.BindingIndication) {
	if a.quiet || b.Entity().IsZero() ||
		b.Entity().Node.Token(token.KwOpen, 0).IsZero() {
		return
	}
	for _, m := range []cst.Node{b.GenericMap().Node, b.PortMap().Node} {
		if !m.IsZero() {
			a.semaError(m.Span(), "a binding indication with the entity "+
				"aspect open has no generic map or port map "+
				"(LRM 7.3.2.2)")
		}
	}
}

// bindingMaps types the maps of the configuration declarations with the
// architectures they configure: the names in them then have references,
// and what is wrong with a port map is reported. An error in a generic
// map is reported where the generics get their values (elab/hier).
func (s *session) bindingMaps() {
	r := &Result{Standard: s.std, Bundle: s.base, libs: s.libs,
		Lenient: s.cfg.Lenient}
	for i, u := range s.units {
		if u.Kind != UnitConfiguration || u.Duplicate || u.File == nil ||
			u.File.Bundled || u.Decl == nil || u.Decl.Spec == nil ||
			u.Decl.Spec.Unit == nil {
			continue
		}
		cd, ok := cst.As[cst.ConfigurationDecl](u.Lib)
		if !ok {
			continue
		}
		w := &bindWalk{s: s, r: r, u: u, i: i}
		w.architecture(cd.Block(), u.Decl.Spec.Unit)
		if len(w.refs) == 0 || !s.fresh[i] {
			continue
		}
		// The names the unit's own analysis found in the maps give way.
		refs := slices.DeleteFunc(slices.Clone(u.Refs), func(r Ref) bool {
			return slices.ContainsFunc(w.maps, func(m cst.Range) bool {
				return m.Start <= r.Span.Start && r.Span.End <= m.End
			})
		})
		u.Refs = sortRefs(append(refs, w.refs...))
	}
}

// bindWalk walks the block configurations of a configuration declaration
// (bindingMaps).
type bindWalk struct {
	s    *session
	r    *Result
	u    *Unit
	i    int // its position
	maps []cst.Range
	refs []Ref
}

// architecture walks the block configuration bc of an architecture of
// the entity eu.
func (w *bindWalk) architecture(bc cst.BlockConfiguration, eu *Unit) {
	name := simpleKey(bc.Spec().Node)
	l, ok := w.s.libs[eu.Library]
	if !ok || name == "" {
		return
	}
	for _, x := range l.Secondary(eu.Name) {
		if x.Kind != UnitArchitecture || x.Name != name || x.Duplicate ||
			x.Region == nil || x.Opaque {
			continue
		}
		w.reads(x)
		w.block(bc, x.Region, x.Body, x.Lib, x)
		return
	}
}

// reads records that the unit's references depend on x.
func (w *bindWalk) reads(x *Unit) {
	if j := w.s.pos(x); j >= 0 && w.s.fresh[w.i] {
		w.s.lates[w.i] = append(w.s.lates[w.i], j)
	}
}

// block walks the items of the block configuration bc of the block or
// generate statement body that owner is, with the region reg and the
// statements body, in the architecture au.
func (w *bindWalk) block(bc cst.BlockConfiguration, reg *Region,
	body []*Stmt, owner cst.Node, au *Unit,
) {
	var specs []cst.ComponentSpecification
	for item := range bc.Items() {
		if item.Kind() == cst.KindComponentConfiguration {
			specs = append(specs,
				cst.ComponentConfiguration{Node: item.Node}.Spec())
		}
	}
	for item := range bc.Items() {
		switch item.Kind() {
		case cst.KindBlockConfiguration:
			w.nested(cst.BlockConfiguration{Node: item.Node}, body, au)
		case cst.KindComponentConfiguration:
			cc := cst.ComponentConfiguration{Node: item.Node}
			var seen [][2]*Decl
			for _, st := range body {
				if st.Kind != StmtInstance ||
					!SpecApplies(cc.Spec(), st, specs) {
					continue
				}
				w.names(cc.Spec(), st)
				w.component(cc, st, reg, owner, au, &seen)
			}
		}
	}
}

// names records the references of a component specification to the
// instance st and its component.
func (w *bindWalk) names(sp cst.ComponentSpecification, st *Stmt) {
	ref := func(t cst.Token, d *Decl, k RefKind) {
		if !t.IsZero() && !t.Missing() {
			w.refs = append(w.refs, Ref{File: w.u.File, Span: t.Span(),
				Decl: d, Kind: k})
		}
	}
	for tok := range sp.Instances().Labels() {
		if TokenKey(tok) == st.Label.Name {
			ref(tok, st.Label, RefLabel)
		}
	}
	ref(sp.Component().Node.LastToken(), st.Component, RefRead)
}

// nested walks the block configuration bc of a block or generate
// statement among body.
func (w *bindWalk) nested(bc cst.BlockConfiguration, body []*Stmt,
	au *Unit,
) {
	k := TokenKey(bc.Spec().Node.FirstToken())
	for _, st := range body {
		if st.Label == nil || st.Label.Name != k {
			continue
		}
		switch st.Kind {
		case StmtBlock:
			w.block(bc, st.Region, st.Body, st.Node, au)
		case StmtForGenerate:
			w.block(bc, st.Region, st.Body,
				cst.ForGenerateStmt{Node: st.Node}.Body().Node, au)
		case StmtIfGenerate, StmtCaseGenerate:
			i := 0
			if spec := bc.Node.Child[cst.AssociationList](0); !spec.
				IsZero() {
				i = slices.IndexFunc(st.Alts, func(x Alt) bool {
					return x.Label != nil &&
						x.Label.Name == TokenKey(argToken(spec.Node))
				})
			}
			if i >= 0 && i < len(st.Alts) {
				w.block(bc, st.Alts[i].Region, st.Alts[i].Body,
					AltBody(st, i), au)
			}
		}
	}
}

// argToken is the first token of a list in parentheses.
func argToken(l cst.Node) cst.Token {
	for t := range l.DescendantTokens() {
		if t.Kind() != token.LParen {
			return t
		}
	}
	return cst.Token{}
}

// AltBody returns the generate body node of alternative i of the if or
// case generate s.
func AltBody(s *Stmt, i int) cst.Node {
	n := 0
	switch s.Kind {
	case StmtIfGenerate:
		for br := range (cst.IfGenerateStmt{Node: s.Node}).Branches() {
			if n == i {
				return br.Body().Node
			}
			n++
		}
	case StmtCaseGenerate:
		for a := range (cst.CaseGenerateStmt{Node: s.Node}).Alternatives() {
			if n == i {
				return a.Body().Node
			}
			n++
		}
	}
	return cst.Node{}
}

// component types the maps of the component configuration cc for the
// instance st, once for each component and entity.
func (w *bindWalk) component(cc cst.ComponentConfiguration, st *Stmt,
	reg *Region, owner cst.Node, au *Unit, seen *[][2]*Decl,
) {
	b := cc.Binding()
	ent, _ := w.u.AspectDecl(b.Entity())
	var first cst.BindingIndication
	incremental := b.Entity().IsZero()
	cs, bound := ConfigSpecOf(owner, st)
	switch {
	case incremental && bound:
		first = cs.Binding()
		ent, _ = au.AspectDecl(first.Entity())
	case incremental:
		ent = defaultEntity(st, w.s.std, w.s.libs)
	case bound && !w.s.cfg.Lenient:
		w.s.note(w.u, at(w.u.File, b.Entity().Span(),
			diag.New(diag.SemaError, "a configuration specification "+
				"binds "+st.Label.Text+" already, so its component "+
				"configuration has no entity aspect (LRM 7.3.2.1)")))
	}
	if ent != nil && ent.Kind == DeclConfiguration {
		ent = ent.Spec
	}
	if ent == nil || ent.Kind != DeclEntity || ent.Unit == nil ||
		ent.Region == nil {
		return
	}
	key := [2]*Decl{st.Component, ent}
	if slices.Contains(*seen, key) {
		return
	}
	*seen = append(*seen, key)
	w.reads(ent.Unit)
	if !b.IsZero() && (!b.PortMap().IsZero() || !b.GenericMap().IsZero()) {
		m := w.r.BindingMaps(w.u, reg, st.Component, ent.Region, b,
			!incremental)
		for _, d := range m.Diagnostics {
			w.s.note(w.u, d)
		}
		for _, n := range []cst.Node{b.GenericMap().Node,
			b.PortMap().Node} {
			if !n.IsZero() {
				w.maps = append(w.maps, n.Span())
			}
		}
		w.refs = append(w.refs, m.refs...)
		if !first.IsZero() && len(m.Ports) > 0 {
			w.twice(m.Ports, w.r.BindingMaps(au, reg, st.Component,
				ent.Region, first, true).Ports)
		}
	}
	if nb := cc.Block(); !nb.IsZero() {
		w.architecture(nb, ent.Unit)
	}
}

// twice reports the ports that the incremental port map inc associates
// and the primary one does too (LRM 7.3.2.1).
func (w *bindWalk) twice(inc, primary []Association) {
	for _, x := range inc {
		if x.Formal == nil || x.Actual == nil {
			continue
		}
		for _, y := range primary {
			if y.Formal == x.Formal && y.Actual != nil {
				w.s.note(w.u, at(w.u.File, x.Node.Span(),
					diag.New(diag.SemaError, "port "+x.Formal.Text+
						" already has an actual in the configuration "+
						"specification of the instance (LRM 7.3.2.1)")))
				break
			}
		}
	}
}
