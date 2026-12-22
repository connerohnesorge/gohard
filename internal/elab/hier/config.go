package hier

// config.go binds component instances (LRM 7.3, 14.5.2): component
// configurations of configuration declarations, configuration
// specifications, and the default binding. The configuration items are
// read from the syntax tree; their names were resolved by sema
// (Result.RefAt) and the actuals of their generic maps typed into the
// unit's expressions.

import (
	"cmp"
	"iter"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/token"
)

// binding is how one instance is bound: the entity and architecture,
// the block configuration that applies inside it, and the generic map
// of the binding indication.
type binding struct {
	entity *sema.Decl
	arch   sema.Key
	block  *blockConfig
	// config is the configuration declaration that supplied the
	// binding (a configuration instantiation, a top, or `use
	// configuration`).
	config *sema.Unit
	// unit holds the binding indication (its references and typed
	// actuals).
	unit *sema.Unit
	gmap []bindAssoc
	// generics is set when the primary binding indication has a generic
	// map: a generic without an actual in it has its default then, not
	// the value of the component's generic of the same name.
	generics bool
	// ports are the associations of the entity's ports if mapped is set:
	// the binding has a port map. Else they are associated by name.
	ports  []PortAssoc
	mapped bool
	// aspect is set when the binding indication has an entity aspect.
	aspect bool
	// vunits are the PSL verification units the binding's verification
	// unit binding indications name (#66).
	vunits []*sema.Unit
}

// bindAssoc is one association of a binding's generic map.
type bindAssoc struct {
	formal *sema.Decl
	// name is the formal's name, for an incremental binding whose
	// entity is not known where it is written.
	name   sema.Key
	actual *sema.Expr
	// part is set for an association of a part or a conversion of the
	// generic, which has no value.
	part bool
}

// generic returns the binding's association of the entity generic g.
func (bd *binding) generic(g *sema.Decl) *bindAssoc {
	if bd == nil {
		return nil
	}
	for i := range bd.gmap {
		f := bd.gmap[i].formal
		if f == g || (f == nil && bd.gmap[i].name == g.Name) {
			return &bd.gmap[i]
		}
	}
	return nil
}

// blockConfig is a block configuration (LRM 3.4.2) and the unit it is
// written in.
type blockConfig struct {
	unit *sema.Unit
	node cst.BlockConfiguration
	// arch is the architecture a top-level block configuration names.
	arch sema.Key
}

// configuration returns the binding a configuration declaration makes
// for its entity.
func (b *builder) configuration(u *sema.Unit) *binding {
	if u == nil || u.Decl == nil || u.Decl.Spec == nil {
		return nil
	}
	cd, ok := cst.As[cst.ConfigurationDecl](u.Lib)
	if !ok {
		return &binding{entity: u.Decl.Spec, config: u}
	}
	bc := &blockConfig{unit: u, node: cd.Block()}
	if sp := bc.node.Spec(); !sp.IsZero() &&
		sp.Kind() == cst.KindSimpleName {
		bc.arch = sema.TokenKey(sp.FirstToken())
	}
	return &binding{entity: u.Decl.Spec, arch: bc.arch, block: bc,
		config: u, vunits: b.vunitsOf(u, cd.Node)}
}

// vunitsOf returns the PSL verification units that the verification
// unit binding indications (`use vunit v, w;`, LRM 7.3.4) among the
// children of n, written in unit u, name, as sema resolved them.
func (b *builder) vunitsOf(u *sema.Unit, n cst.Node) []*sema.Unit {
	if u == nil || u.File == nil {
		return nil
	}
	var out []*sema.Unit
	for vb := range n.Children[cst.VerificationUnitBinding]() {
		for name := range vb.Names() {
			v := b.r.NamedVunit(u, name.Node)
			if v != nil && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// inlineVunits returns the PSL verification units of r bound in their
// own declaration (vunit v(e(a))), in canonical order.
func inlineVunits(r *sema.Result) []*sema.Unit {
	var out []*sema.Unit
	for _, u := range r.Units {
		if u.Kind == sema.UnitVunit && u.Decl != nil && !u.Duplicate &&
			!u.Opaque && u.BoundInline() {
			out = append(out, u)
		}
	}
	return out
}

// vunits returns the verification units bound to the entity instance
// in, whose binding is bd (#66): the units bound inline to its design
// entity (sema.Unit.Binds) and those bd's verification unit binding
// indications name, in canonical order, each once.
func (b *builder) vunits(in *Instance, bd *binding) []*sema.Unit {
	var out []*sema.Unit
	for _, u := range b.inline {
		if u.Binds(in.Entity.Unit, in.Arch) {
			out = append(out, u)
		}
	}
	if bd != nil {
		for _, u := range bd.vunits {
			if !slices.Contains(out, u) && !u.Opaque && !u.Duplicate {
				out = append(out, u)
			}
		}
	}
	slices.SortFunc(out, func(x, y *sema.Unit) int {
		return cmp.Compare(x.Index, y.Index)
	})
	return out
}

// nested returns the block configuration inside bc for the block or
// generate statement named lbl that has no index specification.
func (bc *blockConfig) nested(lbl string) *blockConfig {
	for n := range bc.blocks(lbl) {
		if indexSpec(n).IsZero() {
			return &blockConfig{unit: bc.unit, node: n}
		}
	}
	return nil
}

// blocks yields the block configurations inside bc for the block or
// generate statement named lbl.
func (bc *blockConfig) blocks(lbl string) iter.Seq[cst.BlockConfiguration] {
	return func(yield func(cst.BlockConfiguration) bool) {
		if bc == nil || bc.node.IsZero() {
			return
		}
		for item := range bc.node.Items() {
			if item.Kind() != cst.KindBlockConfiguration {
				continue
			}
			n := cst.BlockConfiguration{Node: item.Node}
			if string(sema.TokenKey(n.Spec().Node.FirstToken())) == lbl &&
				!yield(n) {
				return
			}
		}
	}
}

// iterConfig is a block configuration of a for generate and the
// iterations it configures.
type iterConfig struct {
	bc *blockConfig
	// all is set without an index specification (LRM 3.4.2).
	all bool
	r   eval.Range
}

// iterConfigs returns the block configurations inside bc for the for
// generate s of in. An index specification that has no value is
// reported and configures no iteration (#130).
func (b *builder) iterConfigs(in *Instance, s *sema.Stmt,
	bc *blockConfig,
) []iterConfig {
	var out []iterConfig
	for n := range bc.blocks(label(s)) {
		ic := iterConfig{bc: &blockConfig{unit: bc.unit, node: n}}
		spec := indexSpec(n)
		if spec.Kind() == cst.KindAssociationElement {
			spec = cst.AssociationElement{Node: spec}.Actual().Node
		}
		if spec.IsZero() {
			ic.all = true
			out = append(out, ic)
			continue
		}
		r, d := b.indexRange(in, s, bc.unit, spec)
		if d != nil {
			b.out.Diagnostics = append(b.out.Diagnostics,
				inFile(bc.unit.File, spec, *d))
			continue
		}
		ic.r = r
		out = append(out, ic)
	}
	return out
}

// pickIter returns the block configuration of ics for iteration v.
func pickIter(ics []iterConfig, v eval.Value) *blockConfig {
	for _, ic := range ics {
		if ic.all || ic.r.Contains(v.I) {
			return ic.bc
		}
	}
	return nil
}

// indexRange evaluates the index specification spec, written in unit
// u, of the for generate s in the instance in. A single index is a
// range of one.
func (b *builder) indexRange(in *Instance, s *sema.Stmt, u *sema.Unit,
	spec cst.Node,
) (eval.Range, *diag.Diagnostic) {
	e, d := b.typeInBlock(u, s, nil, spec, s.Param.Type)
	if d != nil {
		return eval.Range{}, d
	}
	if !sema.GloballyStatic(e) {
		x := diag.New(diag.SemaError, "the index specification of a "+
			"block configuration must be globally static (LRM 3.4.2)")
		return eval.Range{}, &x
	}
	var r eval.Range
	var err error
	switch e.Kind {
	case sema.ExprRange:
		r, err = in.ev.Range(e.Range)
	case sema.ExprTypeMark:
		r, err = in.ev.Range(&sema.RangeCons{Node: e.Node, Type: e.Type,
			Attr: e})
	default:
		var v eval.Value
		v, err = in.ev.Value(e)
		r = eval.Range{Left: v.I, Right: v.I}
	}
	if err != nil {
		x := diag.New(diag.SemaStaticError, "index specification: "+
			err.Error(), in.Describe())
		if eval.CodeOf(err) == eval.ErrCodeBudget {
			x = diag.New(diag.SemaEvalLimit, "the index specification of "+
				in.Path+"."+label(s))
		}
		return eval.Range{}, &x
	}
	return r, nil
}

// blockExpr is a node of a configuration declaration and the block it
// is typed in.
type blockExpr struct {
	u          *sema.Unit
	start, end int
	reg        *sema.Region
	comp       *sema.Decl
}

type typedExpr struct {
	e *sema.Expr
	d *diag.Diagnostic
}

// typeInBlock types the node n of unit u where the statement s stands,
// with the generics of comp visible, or else where the unit itself
// declares or uses its names. It returns the first error when neither
// gives one a type.
func (b *builder) typeInBlock(u *sema.Unit, s *sema.Stmt, comp *sema.Decl,
	n cst.Node, want *sema.Type,
) (*sema.Expr, *diag.Diagnostic) {
	k := blockExpr{u: u, start: n.Span().Start, end: n.Span().End,
		reg: s.Label.Parent, comp: comp}
	if t, ok := b.typed[k]; ok {
		return t.e, t.d
	}
	e, ds := b.r.TypeInBlock(u, k.reg, comp, n, want)
	if len(ds) > 0 && u.Context != nil {
		if e2, ds2 := b.r.TypeInBlock(u, u.Context, comp, n,
			want); len(ds2) == 0 {
			e, ds = e2, nil
		}
	}
	t := typedExpr{e: e}
	if len(ds) > 0 {
		t.d = &ds[0]
	}
	b.typed[k] = t
	return t.e, t.d
}

// nestedAlt returns the block configuration of alternative alt of the
// if or case generate lbl (VHDL-2008: for lbl(alt)).
func (bc *blockConfig) nestedAlt(lbl, alt string) *blockConfig {
	for n := range bc.blocks(lbl) {
		arg := indexSpec(n)
		if arg.Kind() == cst.KindAssociationElement {
			arg = cst.AssociationElement{Node: arg}.Actual().Node
		}
		if arg.Kind() == cst.KindSimpleName &&
			string(sema.TokenKey(arg.FirstToken())) == alt {
			return &blockConfig{unit: bc.unit, node: n}
		}
	}
	return nil
}

// indexSpec returns the index specification of a block
// configuration (the node inside the parentheses of gen(3) or
// gen(1 to 3)), or the zero Node.
func indexSpec(n cst.BlockConfiguration) cst.Node {
	l := n.Node.Child[cst.AssociationList](0)
	if l.IsZero() {
		return cst.Node{}
	}
	return inParens(l.Node)
}

// inParens returns the first child node after the first "(" of n.
func inParens(n cst.Node) cst.Node {
	seen := false
	for e := range n.Elements() {
		if e.IsToken() {
			if e.Token.Kind() == token.LParen {
				seen = true
			}
			continue
		}
		if seen {
			return e.Node
		}
	}
	return cst.Node{}
}

// componentBinding binds the component instance s: a component
// configuration of bc, else a configuration specification of the
// declarative part sc, else the default binding. A component
// configuration without an entity aspect (incremental binding) keeps
// the entity of the specification or the default, and what its maps
// associate, and adds its own maps and block configuration.
func (b *builder) componentBinding(s *sema.Stmt, sc scope,
	bc *blockConfig,
) *binding {
	cc, ok := componentConfig(s, bc)
	if !ok {
		return b.primaryBinding(s, sc)
	}
	bi := cc.Binding()
	var bd *binding
	if incremental := bi.IsZero() || bi.Entity().IsZero(); !incremental {
		bd = b.bindingOf(bc.unit, s, bi, nil)
	} else {
		bd = b.primaryBinding(s, sc)
		if !bi.IsZero() && bd.entity != nil {
			inc := b.bindingOf(bc.unit, s, bi, bd.entity)
			if inc.mapped && !bd.mapped {
				bd.ports = byName(s.Component, bd.entity, bc.unit.File,
					bi.PortMap().Node)
			}
			bd.add(inc)
		}
	}
	bd.vunits = append(bd.vunits, b.vunitsOf(bc.unit, cc.Node)...)
	if blk := cc.Block(); !blk.IsZero() {
		bd.block = &blockConfig{unit: bc.unit, node: blk}
		if sp := blk.Spec(); !sp.IsZero() &&
			sp.Kind() == cst.KindSimpleName && bd.arch == "" {
			bd.arch = sema.TokenKey(sp.FirstToken())
		}
	}
	return bd
}

// componentConfig returns the component configuration of bc that applies
// to the instance s.
func componentConfig(s *sema.Stmt, bc *blockConfig,
) (cst.ComponentConfiguration, bool) {
	if bc == nil || bc.node.IsZero() {
		return cst.ComponentConfiguration{}, false
	}
	var ccs []cst.ComponentConfiguration
	var specs []cst.ComponentSpecification
	for item := range bc.node.Items() {
		if item.Kind() == cst.KindComponentConfiguration {
			cc := cst.ComponentConfiguration{Node: item.Node}
			ccs = append(ccs, cc)
			specs = append(specs, cc.Spec())
		}
	}
	for _, cc := range ccs {
		if sema.SpecApplies(cc.Spec(), s, specs) {
			return cc, true
		}
	}
	return cst.ComponentConfiguration{}, false
}

// byName returns the associations that the default binding makes: of each
// port of the entity ent with the port of the component comp of the same
// name (LRM 7.3.3). They are said to be at the node at of file f.
func byName(comp, ent *sema.Decl, f *sema.File, at cst.Node) []PortAssoc {
	var out []PortAssoc
	for _, p := range interfaceDecls(ent.Region, false) {
		for _, q := range interfaceDecls(comp.Region, false) {
			if p.Name == q.Name {
				out = append(out, PortAssoc{sema.Association{Formal: p,
					Actual: &sema.Expr{Kind: sema.ExprName, Node: at,
						Decl: q, Type: q.Type}}, f})
			}
		}
	}
	return out
}

// add adds the maps of the incremental binding inc to the primary
// binding bd (LRM 7.3.2.1): a formal that inc associates with an actual
// has that one, any other keeps its own.
func (bd *binding) add(inc *binding) {
	bd.gmap = append(inc.gmap, bd.gmap...)
	bd.unit = inc.unit
	if !inc.mapped {
		return
	}
	given := map[*sema.Decl]bool{}
	var ports []PortAssoc
	for _, x := range inc.ports {
		if x.Formal != nil && x.Actual != nil {
			given[x.Formal] = true
			ports = append(ports, x)
		}
	}
	for _, x := range bd.ports {
		if !given[x.Formal] {
			ports = append(ports, x)
		}
	}
	bd.ports, bd.mapped = ports, true
}

// open reports a binding to open (no entity, LRM 7.3.2.1).
func (bd *binding) open() bool {
	return bd != nil && bd.aspect && bd.entity == nil
}

// primaryBinding is the binding of s by the configuration specification
// of the declarative part sc that applies to it, else the default
// binding.
func (b *builder) primaryBinding(s *sema.Stmt, sc scope) *binding {
	cf, ok := sema.ConfigSpecOf(sc.node, s)
	if !ok {
		return &binding{entity: b.r.DefaultEntity(s)}
	}
	bd := b.bindingOf(sc.unit, s, cf.Binding(), nil)
	if bd.entity == nil && cf.Binding().Entity().IsZero() {
		bd.entity = b.r.DefaultEntity(s)
	}
	bd.vunits = append(bd.vunits, b.vunitsOf(sc.unit, cf.Node)...)
	return bd
}

// bindingOf reads a binding indication for the instance s, written in
// unit u. primary is the entity of the primary binding if this is an
// incremental one, else nil.
func (b *builder) bindingOf(u *sema.Unit, s *sema.Stmt,
	bi cst.BindingIndication, primary *sema.Decl,
) *binding {
	bd := &binding{unit: u}
	if bi.IsZero() || u == nil || u.File == nil {
		return bd
	}
	bd.aspect = !bi.Entity().IsZero()
	if d, arch := u.AspectDecl(bi.Entity()); d != nil {
		switch d.Kind {
		case sema.DeclEntity:
			bd.entity = d
			if !arch.IsZero() {
				bd.arch = sema.TokenKey(arch)
			}
		case sema.DeclConfiguration:
			if c := b.configuration(d.Unit); c != nil {
				c.unit, c.aspect = u, true
				bd = c
			}
		}
	}
	bd.generics = !bi.GenericMap().IsZero()
	ent := bd.entity
	if primary != nil {
		ent = primary
	}
	b.genericMap(bd, u, s, bi, ent)
	if ent != nil && ent.Region != nil &&
		!(bi.PortMap().IsZero() && bi.GenericMap().IsZero()) {
		b.portMap(bd, u, s, bi, ent)
	}
	return bd
}

// genericMap reads the generic map of the binding indication bi of unit
// u for the instance s, bound to ent, into bd.
func (b *builder) genericMap(bd *binding, u *sema.Unit, s *sema.Stmt,
	bi cst.BindingIndication, ent *sema.Decl,
) {
	var formals []*sema.Decl
	if ent != nil {
		formals = interfaceDecls(ent.Region, true)
	}
	i := 0
	for item := range bi.GenericMap().List().Items() {
		var f *sema.Decl
		var name sema.Key
		part := false
		if fn := item.Formal(); !fn.IsZero() {
			part = fn.Kind() == cst.KindCallOrIndexName ||
				fn.Kind() == cst.KindSliceName ||
				fn.Kind() == cst.KindSelectedName
			for tok := range fn.Node.DescendantTokens() {
				// The formal is the first generic that a part or a
				// conversion of one names.
				name = sema.TokenKey(tok)
				if ref, ok := b.r.RefAt(u.File.Path,
					tok.Span().Start); ok && ref.Decl != nil &&
					ref.Decl.Kind == sema.DeclGeneric {
					f = ref.Decl
				}
				if f != nil || !part {
					break
				}
			}
		} else if i < len(formals) {
			f = formals[i]
		}
		i++
		v := item.Actual().Node
		if (f == nil && name == "") || v.IsZero() ||
			v.Kind() == cst.KindOpenExpr {
			continue
		}
		if part {
			bd.gmap = append(bd.gmap, bindAssoc{formal: f, name: name,
				part: true})
			continue
		}
		e := b.exprAt(u, v)
		if u.Kind == sema.UnitConfiguration && (e == nil ||
			e.Type.Unknown() || f != nil && f.Kind == sema.DeclGeneric) {
			// Its names may be those of the block s stands in (#130),
			// also if they are only a part of it, as in n + 1.
			var want *sema.Type
			if f != nil {
				want = f.Type
			}
			x, d := b.typeInBlock(u, s, s.Component, v, want)
			if d != nil {
				b.out.Diagnostics = append(b.out.Diagnostics, *d)
			}
			e = x
		}
		if e != nil {
			bd.gmap = append(bd.gmap, bindAssoc{formal: f, name: name,
				actual: e})
		}
	}
}

// portMap reads the port map of the binding indication bi of unit u for
// the instance s, bound to ent, into bd.
func (b *builder) portMap(bd *binding, u *sema.Unit, s *sema.Stmt,
	bi cst.BindingIndication, ent *sema.Decl,
) {
	if bi.PortMap().IsZero() || s.Component == nil {
		return
	}
	k := boundMap{u: u, at: bi.Node.Span().Start, reg: s.Label.Parent,
		comp: s.Component, ent: ent}
	m, ok := b.maps[k]
	if !ok {
		// Its errors are the analysis's (sema's bindmap.go).
		m = b.r.BindingMaps(u, k.reg, k.comp, ent.Region, bi, true).Ports
		b.maps[k] = m
	}
	bd.mapped = true
	for _, as := range m {
		bd.ports = append(bd.ports, PortAssoc{as, u.File})
	}
}

// boundMap is a binding indication and what its names are typed with.
type boundMap struct {
	u    *sema.Unit
	at   int
	reg  *sema.Region
	comp *sema.Decl
	ent  *sema.Decl
}

// exprAt returns the typed top-level expression of unit u at node n.
func (b *builder) exprAt(u *sema.Unit, n cst.Node) *sema.Expr {
	idx, ok := b.exprs[u]
	if !ok {
		idx = map[[2]int]*sema.Expr{}
		for _, e := range u.Exprs {
			sp := e.Node.Span()
			k := [2]int{sp.Start, sp.End}
			if _, dup := idx[k]; !dup {
				idx[k] = e
			}
		}
		b.exprs[u] = idx
	}
	sp := n.Span()
	return idx[[2]int{sp.Start, sp.End}]
}
