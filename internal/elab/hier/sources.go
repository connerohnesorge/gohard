package hier

// sources.go finds the unresolved signals with more than one source
// (#108), an error once the design is elaborated (LRM 6.4.2.3). A
// source of a signal is the driver of a process, or a port of mode out,
// inout, buffer or linkage associated with the signal, whether or not
// anything drives the port (LRM 14.7.3.1; GHDL and NVC count it too).
// Each signal and port is checked where it is declared, so a port map
// needs no collapsing. Parts of a signal that cannot be told apart
// statically (a dynamic index) are the longest static prefix (LRM
// 14.7.2). Assignments through external names are not counted.

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// signal is one elaborated signal: its declaration in the instance that
// declares it, nil for a package.
type signal struct {
	in *Instance
	d  *sema.Decl
}

// source is one name through which a process or a port is a source of a
// signal. Sources with the same id are one process.
type source struct {
	id   int
	in   *Instance // the instance the name is written in
	name *sema.Expr
	file *sema.File
	// what is the process's path, or port the port of instance inst.
	what string
	port *sema.Decl
	inst *Instance
	// field is the record element of the name that a mode view port
	// drives, nil for the whole name.
	field []step
}

type sourcer struct {
	b *builder
	// owner is the innermost instance that declares a signal, for the
	// instance being walked.
	owner map[*sema.Decl]*Instance
	found map[signal][]source
	order []signal
	next  int
}

// sources reports the unresolved signals of the hierarchy under top with
// more than one source, once per declaration.
func (b *builder) sources(top *Instance) {
	s := &sourcer{b: b, owner: map[*sema.Decl]*Instance{},
		found: map[signal][]source{}}
	s.walk(top)
	for _, sig := range s.order {
		if !b.multiple[sig.d] {
			s.check(sig, s.found[sig])
		}
	}
}

// walk collects the sources in in and below it.
func (s *sourcer) walk(in *Instance) {
	type part struct {
		unit *sema.Unit
		reg  *sema.Region
		body []*sema.Stmt
	}
	var parts []part
	unit := in.unit()
	switch {
	case in.Kind == KindEntity:
		eu := in.Entity.Unit
		parts = append(parts, part{eu, in.Entity.Region, eu.Body})
		if a := in.Arch; a != nil {
			parts = append(parts, part{a, a.Region, a.Body})
		}
		for _, v := range in.Vunits {
			parts = append(parts, part{v, v.Region, v.Body})
		}
	case in.Kind == KindUnbound:
		return
	case in.Alt != nil:
		parts = append(parts, part{unit, in.Alt.Region, in.Alt.Body})
	case in.Stmt != nil:
		parts = append(parts, part{unit, in.Stmt.Region, in.Stmt.Body})
	}
	type saved struct {
		d  *sema.Decl
		in *Instance
	}
	var outer []saved
	for _, p := range parts {
		if p.reg == nil {
			continue
		}
		for _, d := range p.reg.Decls {
			if isSignal(d) && s.unresolved(d) {
				outer = append(outer, saved{d, s.owner[d]})
				s.owner[d] = in
			}
		}
	}
	for _, p := range parts {
		s.processes(in, p.unit, p.reg, p.body)
	}
	for _, c := range in.Children {
		if c.Local != nil {
			s.component(in, c)
		} else {
			s.ports(in, c)
		}
		s.walk(c)
	}
	for _, o := range outer {
		s.owner[o.d] = o.in
	}
}

// unit returns the design unit the statements of a block or generate
// instance are written in.
func (in *Instance) unit() *sema.Unit {
	if in.Stmt != nil && in.Stmt.Label != nil {
		return in.Stmt.Label.Unit
	}
	return nil
}

// isSignal reports whether d declares a signal or a signal port.
func isSignal(d *sema.Decl) bool {
	return d.Kind == sema.DeclSignal || d.Kind == sema.DeclPort &&
		d.Class != sema.ClassVariable && d.Class != sema.ClassConstant &&
		d.Class != sema.ClassFile
}

func (s *sourcer) processes(in *Instance, u *sema.Unit, r *sema.Region,
	body []*sema.Stmt,
) {
	unlabeled := in.FirstUnlabeled(body)
	for _, st := range body {
		if pslDecl(st.Node) {
			continue
		}
		var name string
		if st.Label != nil {
			name = string(st.Label.Name)
		} else {
			// The names the simulation gives them (elab.Design.body).
			name = "_p" + strconv.Itoa(unlabeled)
			unlabeled++
		}
		if st.Kind != sema.StmtProcess && st.Kind != sema.StmtOther ||
			u == nil {
			continue
		}
		names, ok := s.b.drives[st]
		if !ok {
			names = s.b.driven(u, r, st)
			s.b.drives[st] = names
		}
		s.next++
		for _, e := range names {
			s.add(source{id: s.next, in: in, name: e, file: u.File,
				what: name})
		}
	}
}

// pslDecl reports whether n is a PSL declaration, which is no process.
func pslDecl(n cst.Node) bool {
	switch n.Kind() {
	case cst.KindPSLDefaultClock, cst.KindPSLPropertyDecl,
		cst.KindPSLSequenceDecl, cst.KindPSLEndpointDecl:
		return true
	}
	return false
}

// component adds the sources of the component of the child c of in, and
// the ports of c as sources of the component's ports.
func (s *sourcer) component(in, c *Instance) {
	s.ports(in, c.Local)
	ds := c.Component.Region.Decls
	outer := make([]*Instance, len(ds))
	for i, d := range ds { // the instance may be inside another of it
		if isSignal(d) {
			outer[i], s.owner[d] = s.owner[d], c.Local
		}
	}
	s.ports(c.Local, c)
	for i, d := range ds {
		if isSignal(d) {
			s.owner[d] = outer[i]
		}
	}
}

// ports adds the ports of the child c of in that are sources of in's
// signals.
func (s *sourcer) ports(in, c *Instance) {
	for _, as := range c.Ports {
		f := as.Formal
		if f == nil || as.Actual == nil || !isSignal(f) ||
			as.File == nil {
			continue
		}
		s.next++
		src := source{id: s.next, in: in, name: as.Actual,
			file: as.File, port: f, inst: c}
		if f.Mode == sema.ModeView && as.Part == nil &&
			f.Type.Base() != nil &&
			f.Type.Base().Class == sema.TypeRecord {
			for _, at := range viewFields(f.View, nil) {
				src.field = at
				s.add(src)
			}
		} else if drivesMode(f.Mode) {
			s.add(src)
		}
	}
}

// viewFields returns the record elements below at that mode view v
// drives. The elements of an array of views are not counted.
func viewFields(v *sema.View, at []step) [][]step {
	if v == nil {
		return nil
	}
	var out [][]step
	for _, el := range v.Elements {
		if el.Field == nil {
			continue
		}
		n := int64(el.Field.Pos)
		to := append(slices.Clip(at), step{lo: n, hi: n})
		if el.Mode == sema.ModeView && !el.Array {
			out = append(out, viewFields(el.View, to)...)
		} else if drivesMode(el.Mode) {
			out = append(out, to)
		}
	}
	return out
}

// drivesMode reports whether a port or parameter of mode m is a source
// of its actual.
func drivesMode(m sema.Mode) bool {
	switch m {
	case sema.ModeOut, sema.ModeInout, sema.ModeBuffer, sema.ModeLinkage:
		return true
	}
	return false
}

// add records src under the signal its name denotes.
func (s *sourcer) add(src source) {
	d := baseSignal(src.name)
	if d == nil || !s.unresolved(d) {
		return
	}
	sig := signal{s.owner[d], d}
	if sig.in == nil && !packageSignal(d) {
		return
	}
	if _, ok := s.found[sig]; !ok {
		s.order = append(s.order, sig)
	}
	s.found[sig] = append(s.found[sig], src)
}

// packageSignal reports whether d is a signal of a library package that
// has no generics. The signals of the instances of a generic package
// share their declarations, so they are not told apart here.
func packageSignal(d *sema.Decl) bool {
	u := d.Unit
	return u != nil && u.Kind == sema.UnitPackage && u.Region != nil &&
		slices.Contains(u.Region.Decls, d) &&
		len(interfaceDecls(u.Region, true)) == 0
}

// baseSignal returns the signal of which the name e denotes a part, nil
// when it denotes none.
func baseSignal(e *sema.Expr) *sema.Decl {
	for range 1000 {
		if e == nil {
			return nil
		}
		switch e.Kind {
		case sema.ExprIndex, sema.ExprSlice, sema.ExprSelect:
			e = e.Prefix
		case sema.ExprName:
			a := objectAlias(e.Decl)
			if a != nil {
				e = a.Value
				continue
			}
			if d := e.Decl.Denotes(); d != nil && isSignal(d) {
				return d
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

// objectAlias returns the alias of an object that d is, or denotes, with
// the name it stands for.
func objectAlias(d *sema.Decl) *sema.Decl {
	if d == nil {
		return nil
	}
	if d.Kind == sema.DeclAlias && d.Value != nil {
		return d
	}
	if d = d.Denotes(); d != nil && d.Kind == sema.DeclAlias &&
		d.Value != nil {
		return d
	}
	return nil
}

// driven returns the names of the signals the process or concurrent
// statement st of unit u and region r drives (LRM 14.7.2).
func (b *builder) driven(u *sema.Unit, r *sema.Region, st *sema.Stmt,
) []*sema.Expr {
	var out []*sema.Expr
	call := func(e *sema.Expr) {
		if e == nil || e.Kind != sema.ExprCall {
			return
		}
		for i, f := range e.Formals {
			if i < len(e.Args) && f != nil &&
				f.Class == sema.ClassSignal && drivesMode(f.Mode) {
				out = append(out, e.Args[i])
			}
		}
	}
	if st.Kind == sema.StmtOther {
		switch st.Node.Kind() {
		case cst.KindConcurrentProcedureCallStmt:
			call(b.exprAt(u, cst.ConcurrentProcedureCallStmt{
				Node: st.Node}.Call().Node))
		case cst.KindComponentInstantiationStmt:
			// `l: p;`, a call (#132).
			call(b.exprAt(u, cst.ComponentInstantiationStmt{
				Node: st.Node}.Unit().Name().Node))
		default:
			if r != nil {
				sp := st.Node.Span()
				for _, as := range b.assignsOf(r) {
					if at := as.Target.Node.Span().Start; at >= sp.End {
						break
					} else if at >= sp.Start {
						out = append(out, targets(as.Target)...)
					}
				}
			}
		}
		return out
	}
	var seq func([]*sema.SeqStmt)
	seq = func(ss []*sema.SeqStmt) {
		for _, q := range ss {
			// A force or release defines no driver.
			k := q.Node.Kind()
			if q.Kind == sema.SeqSignal && k != cst.KindForceAssignStmt &&
				k != cst.KindReleaseAssignStmt {
				out = append(out, targets(q.Target)...)
			}
			if q.Kind == sema.SeqCall {
				call(q.Call)
			}
			for _, br := range q.Branches {
				seq(br.Body)
			}
			seq(q.Else)
			for _, a := range q.Alts {
				seq(a.Body)
			}
			seq(q.Body)
		}
	}
	seq(st.Seq)
	// The assignments of a procedure declared in the process are the
	// process's. Those to its parameters name no signal (baseSignal).
	var procs func(*sema.Region)
	procs = func(r *sema.Region) {
		if r == nil {
			return
		}
		for _, d := range r.Decls {
			if d.Kind == sema.DeclProcedure && d.Seq != nil {
				seq(d.Seq)
				procs(d.Region)
			}
		}
	}
	procs(st.Region)
	return out
}

// assignsOf returns the concurrent assignments of region r in source
// order.
func (b *builder) assignsOf(r *sema.Region) []*sema.Assign {
	if as, ok := b.regAssigns[r]; ok {
		return as
	}
	var out []*sema.Assign
	for _, as := range r.Assigns {
		if !as.Seq && as.Target != nil {
			out = append(out, as)
		}
	}
	slices.SortStableFunc(out, func(x, y *sema.Assign) int {
		return cmp.Compare(x.Target.Node.Span().Start,
			y.Target.Node.Span().Start)
	})
	b.regAssigns[r] = out
	return out
}

// targets returns the names of an assignment target: the name, or the
// elements of an aggregate.
func targets(e *sema.Expr) []*sema.Expr {
	if e == nil {
		return nil
	}
	if e.Kind != sema.ExprAggregate {
		return []*sema.Expr{e}
	}
	var out []*sema.Expr
	for _, a := range e.Assocs {
		out = append(out, targets(a.Value)...)
	}
	return out
}

// unresolved reports whether any scalar part of signal d is unresolved.
func (s *sourcer) unresolved(d *sema.Decl) bool {
	u, ok := s.b.open[d]
	if !ok {
		u = unresolvedAt(d.Type, nil, nil)
		s.b.open[d] = u
	}
	return u
}

// unresolvedAt reports whether the part at of a signal of subtype t has
// an unresolved scalar element. outer are the resolution indications of
// the subtypes t is an element of, taken at t. It is false for a type it
// does not know (a generic type).
func unresolvedAt(t *sema.Type, outer []*sema.Resolution, at []step) bool {
	base := t.Base()
	if base == nil {
		return false
	}
	res := append(slices.Clip(outer), t.ResolutionOf())
	for _, r := range res {
		if r != nil && r.Func != nil {
			return false
		}
	}
	rest := at
	if len(rest) > 0 {
		rest = rest[1:]
	}
	switch base.Class {
	case sema.TypeEnum, sema.TypeInteger, sema.TypeFloating,
		sema.TypePhysical:
		return true
	case sema.TypeArray:
		et := base.Elem
		if t.ElemSub != nil {
			et = t.ElemSub
		}
		var in []*sema.Resolution
		for _, r := range res {
			if r != nil && r.Elem != nil {
				in = append(in, r.Elem)
			}
		}
		return unresolvedAt(et, in, rest)
	case sema.TypeRecord:
		for i, f := range base.Fields {
			if len(at) > 0 && at[0].lo != int64(i) {
				continue
			}
			ft := f.Type
			if i < len(t.FieldSubs) && t.FieldSubs[i] != nil {
				ft = t.FieldSubs[i]
			}
			var in []*sema.Resolution
			for _, r := range res {
				if r != nil && i < len(r.Fields) && r.Fields[i] != nil {
					in = append(in, r.Fields[i])
				}
			}
			if unresolvedAt(ft, in, rest) {
				return true
			}
		}
	}
	return false
}

// step is one step of a name into a signal: the elements lo to hi of a
// record (lo == hi, its position) or of an array's first dimension, and
// the indices of the other dimensions. A slice is always the last step
// of its array.
type step struct {
	lo, hi int64
	more   []int64
	slice  bool
}

func (s step) meets(t step) bool {
	return s.lo <= t.hi && t.lo <= s.hi && slices.Equal(s.more, t.more)
}

// place is the part of a signal a name denotes. shut is set at the
// first index that is not static: the rest of the name adds nothing. An
// index that is static but could not be computed (an error, or a generic
// without a value) leaves the part unknown.
type place struct {
	steps []step
	shut  bool
	// from and to, if set, are the index range of an alias and of the
	// array it stands for.
	from, to *eval.Range
}

// place evaluates the name e in instance in; ok is false when the part
// is empty or not known.
func (b *builder) place(in *Instance, e *sema.Expr) (p place, ok bool) {
	ev := in.ev
	switch e.Kind {
	case sema.ExprName:
		a := objectAlias(e.Decl)
		if a == nil {
			return place{}, true
		}
		if p, ok = b.place(in, a.Value); !ok || p.shut ||
			a.Type == nil || a.Type == a.Value.Type {
			return p, ok
		}
		at, err := ev.Layout(a.Type)
		b.spend(ev)
		if err != nil {
			return p, false
		}
		if at.Kind != eval.KindArray || len(at.Bounds) == 0 {
			return p, true
		}
		vt, err := ev.Layout(a.Value.Type)
		b.spend(ev)
		if err != nil || len(at.Bounds) != 1 || len(vt.Bounds) != 1 {
			return p, false
		}
		p.from, p.to = &at.Bounds[0], &vt.Bounds[0]
		return p, true
	case sema.ExprIndex:
		if p, ok = b.place(in, e.Prefix); !ok || p.shut {
			return p, ok
		}
		var st step
		for i, a := range e.Args {
			v, err := ev.Value(a)
			b.spend(ev)
			if err != nil {
				p.shut = true
				return p, !sema.GloballyStatic(a)
			}
			n, known := p.index(v.I)
			if !known {
				return p, false
			}
			if i == 0 {
				st.lo, st.hi = n, n
			} else {
				st.more = append(st.more, n)
			}
		}
		p.push(st)
		return p, true
	case sema.ExprSlice:
		if p, ok = b.place(in, e.Prefix); !ok || p.shut {
			return p, ok
		}
		r, err := ev.Range(e.Range)
		b.spend(ev)
		if err != nil {
			p.shut = true
			return p, !sema.GloballyStatic(&sema.Expr{
				Kind: sema.ExprRange, Range: e.Range})
		}
		if r.Null() {
			return p, false
		}
		x, k1 := p.index(r.Left)
		y, k2 := p.index(r.Right)
		if !k1 || !k2 {
			return p, false
		}
		p.push(step{lo: min(x, y), hi: max(x, y), slice: true})
		return p, true
	case sema.ExprSelect:
		if p, ok = b.place(in, e.Prefix); !ok || p.shut {
			return p, ok
		}
		if e.Decl == nil {
			return p, false
		}
		n := int64(e.Decl.Pos)
		p.push(step{lo: n, hi: n})
		return p, true
	}
	return p, false
}

// index maps an index of an alias to the index of its array.
func (p *place) index(n int64) (int64, bool) {
	if p.from == nil {
		return n, true
	}
	if !p.from.Contains(n) || p.from.Offset(n) >= p.to.Len() {
		return 0, false
	}
	return p.to.At(p.from.Offset(n)), true
}

// push adds a step. An index or slice of a slice replaces it, as a slice
// keeps the indices of its array.
func (p *place) push(s step) {
	p.from, p.to = nil, nil
	steps := slices.Clip(p.steps)
	if n := len(steps); n > 0 && steps[n-1].slice {
		steps = slices.Clip(steps[:n-1])
	}
	steps = append(steps, s)
	p.steps = steps
}

// check reports signal sig if two of its sources share an unresolved
// scalar element.
func (s *sourcer) check(sig signal, srcs []source) {
	if srcs[0].id == srcs[len(srcs)-1].id {
		return // one process
	}
	type located struct {
		source
		at     []step
		lo, hi int64
	}
	b := s.b
	var ps []located
	seen := map[string]bool{}
	for _, src := range srcs {
		if b.skip(src.in, src.file, src.name.Node, nil) {
			return
		}
		p, ok := b.place(src.in, src.name)
		if !ok || p.shut && src.field != nil {
			continue
		}
		for _, f := range src.field {
			p.push(f)
		}
		k := fmt.Sprint(src.id, p.steps)
		if seen[k] {
			continue
		}
		seen[k] = true
		l := located{source: src, at: p.steps, lo: math.MinInt64,
			hi: math.MaxInt64}
		if len(l.at) > 0 {
			l.lo, l.hi = l.at[0].lo, l.at[0].hi
		}
		ps = append(ps, l)
	}
	slices.SortStableFunc(ps, func(x, y located) int {
		return cmp.Compare(x.lo, y.lo)
	})
	for i, p := range ps {
		for _, q := range ps[i+1:] {
			if q.lo > p.hi {
				break
			}
			if p.id == q.id {
				continue
			}
			long, short := p.at, q.at
			if len(short) > len(long) {
				long, short = short, long
			}
			if slices.EqualFunc(long[:len(short)], short, step.meets) &&
				unresolvedAt(sig.d.Type, nil, long) {
				b.multiple[sig.d] = true
				first, second := p.source, q.source
				if first.id > second.id {
					first, second = second, first
				}
				b.reportSources(sig, first, second)
				return
			}
		}
	}
}

func (b *builder) reportSources(sig signal, srcs ...source) {
	d := sig.d
	if d.File == nil {
		return
	}
	kind, where := "signal ", "package "
	if d.Kind == sema.DeclPort {
		kind = "port "
	}
	if sig.in != nil {
		where = sig.in.Describe()
	} else if d.Unit != nil {
		where += string(d.Unit.Name)
	}
	l, c := d.File.Lines.LineCol(d.Span.Start)
	el, ec := d.File.Lines.LineCol(d.Span.End)
	dg := diag.New(diag.SemaMultipleSources, kind+d.Text, where).
		At(d.File.Path, l, c).To(el, ec)
	for _, s := range srcs {
		text := "driven by process " + s.in.Path + "." + s.what
		if s.port != nil {
			text = "driven by port " + s.port.Text + " of " + s.inst.Path
		}
		l, c := s.file.Lines.LineCol(s.name.Node.Span().Start)
		dg = dg.WithRelated(diag.Related{Path: s.file.Path, Line: l,
			Col: c, Message: text})
	}
	b.out.Diagnostics = append(b.out.Diagnostics, dg)
}
