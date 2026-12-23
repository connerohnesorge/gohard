package synth

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// maxCells bounds the cells of one module and maxNest the decisions
// inside each other: an exit that depends on a signal puts the rest of
// the loop inside it.
const (
	maxCells = 1 << 21
	maxNest  = 1 << 14
)

// A limitError is a limit of synthesis itself, not of the step budget.
type limitError struct{ what string }

func (e *limitError) Error() string { return "more than " + e.what }

var (
	errCells = &limitError{strconv.Itoa(maxCells) + " cells"}
	errNest  = &limitError{strconv.Itoa(maxNest) + " nested decisions"}
	errCalls = &limitError{strconv.Itoa(maxFrames) + " nested calls"}
)

// design is the state of one Elaborate.
type design struct {
	o      Options
	d      *elab.Design
	stmts  *elab.Statements
	budget *eval.Budget
	out    *rtl.Design
	units  map[string]*unit
	names  map[string]bool
	keys   map[*hier.Instance]string
	files  map[*sema.File]span.FileID
	byID   []*sema.File
	types  map[string]string // structure to name
	taken  map[string]bool
	procs  map[*hier.Instance][]*elab.Proc
	diags  []diag.Diagnostic
	seen   map[string]bool
	stop   bool
	consts map[constKey]constant
	// typeIDs number the actuals of generic types.
	typeIDs map[*sema.Type]int
	// latchName is the object of each latch cell.
	latchName map[string]string
	// attrs are the attribute specifications of the units in attrRead.
	attrs    map[*sema.Decl][]attrSpec
	attrRead map[*sema.Unit]bool
	// codes are the enum_encoding attributes, by IR type.
	codes map[string]string
	// enums are the enumeration types of the design, by IR type.
	enums map[string]*sema.Type
	// generics are the places that generic was asked about.
	generics map[string]bool
	// looped and shorted: there is a combinational loop, or a net with
	// two drivers across the hierarchy.
	looped, shorted bool
}

func (d *design) fileID(f *sema.File) span.FileID {
	id, ok := d.files[f]
	if !ok {
		text := f.Text
		if d.o.Text != nil {
			text = d.o.Text(f.Path)
		}
		id = d.out.AddFile(f.Path, hashOf(text))
		d.files[f] = id
		for len(d.byID) <= int(id) {
			d.byID = append(d.byID, nil)
		}
		d.byID[id] = f
	}
	return id
}

func (d *design) span(f *sema.File, r span2) rtl.Span {
	return rtl.Span{File: d.fileID(f), Start: r.Start, End: r.End}
}

func (d *design) fileOf(in *hier.Instance) *sema.File {
	for ; in != nil; in = in.Parent() {
		if in.Kind == hier.KindEntity {
			if in.Arch != nil {
				return in.Arch.File
			}
			return in.Entity.File
		}
	}
	return nil
}

// report adds a diagnostic at a place, once.
func (d *design) report(g diag.Diagnostic, at site) {
	d.reportSpan(g, at.file, at.nodeSpan())
}

func (d *design) reportSpan(g diag.Diagnostic, f *sema.File, r span2) {
	if f != nil {
		g = place2(g, f, r)
	}
	k := fmt.Sprintf("%s:%d:%d:%s:%s", g.Path, g.Line, g.Col, g.Code,
		g.Message)
	if d.seen[k] {
		return
	}
	d.seen[k] = true
	d.diags = append(d.diags, g)
}

func place2(g diag.Diagnostic, f *sema.File, r span2) diag.Diagnostic {
	l, c := f.Lines.LineCol(r.Start)
	el, ec := f.Lines.LineCol(r.End)
	return g.At(f.Path, l, c).To(el, ec)
}

func related(f *sema.File, r span2, msg string) diag.Related {
	l, c := f.Lines.LineCol(r.Start)
	el, ec := f.Lines.LineCol(r.End)
	return diag.Related{Path: f.Path, Line: l, Col: c, EndLine: el,
		EndCol: ec, Message: msg}
}

func (s site) nodeSpan() span2 {
	if s.node.IsZero() {
		return span2{}
	}
	return s.node.Span()
}

func (d *design) unsupported(err error, at site) {
	if l := (*limitError)(nil); errors.As(err, &l) {
		d.exceeded(l.what, at)
		return
	}
	if eval.CodeOf(err) == eval.ErrCodeBudget {
		d.exceeded(stepLimit(d.budget.Limit()), at)
		return
	}
	reason := err.Error()
	if what, ok := sema.UnsupportedWhat(err); ok {
		reason = what
	}
	d.report(diag.New(diag.SynthUnsupported, reason), at)
}

func (d *design) exceeded(what string, at site) {
	if d.stop {
		return
	}
	d.stop = true
	d.report(diag.New(diag.SynthBudgetExceeded, what), at)
}

func (d *design) multiDriver(o *object, a, b site) {
	g := diag.New(diag.SynthMultiDriver, o.name)
	if a.file != nil {
		g = g.WithRelated(related(a.file, a.nodeSpan(), "another driver"))
	}
	d.report(g, b)
}

// valueKey appends the identity of a value.
func valueKey(b *strings.Builder, v eval.Value) {
	fmt.Fprintf(b, "%d,%g", v.I, v.F)
	for _, r := range v.B {
		fmt.Fprintf(b, "[%d:%d:%d]", r.Left, r.Right, r.Dir)
	}
	if v.E != nil {
		b.WriteByte('(')
		for _, e := range v.E {
			valueKey(b, e)
			b.WriteByte(' ')
		}
		b.WriteByte(')')
	}
}

// key identifies what the module of in is made of: instances with the
// same key share it.
func (d *design) key(in *hier.Instance) string {
	if k, ok := d.keys[in]; ok {
		return k
	}
	var b strings.Builder
	switch in.Kind {
	case hier.KindEntity:
		fmt.Fprintf(&b, "%s.%s", in.Entity.Unit.Library, in.Entity.Name)
		if in.Arch != nil {
			fmt.Fprintf(&b, "(%s)", in.Arch.Name)
		}
		for _, g := range in.Generics {
			fmt.Fprintf(&b, ";%s=", g.Decl.Name)
			if g.Type != nil {
				t := g.Type.Base()
				if d.typeIDs[t] == 0 { // numbered as the walk meets them
					d.typeIDs[t] = len(d.typeIDs) + 1
				}
				fmt.Fprintf(&b, "type %d", d.typeIDs[t])
			}
			valueKey(&b, g.Value)
		}
		if d.black(in) {
			b.WriteString(";black")
		}
		for _, x := range ports(in.Entity.Region) {
			if t, _, ok := d.d.Shape(in, x); ok && t != nil {
				for _, r := range t.Bounds {
					fmt.Fprintf(&b, ";%d:%d:%d", r.Left, r.Right, r.Dir)
				}
			}
		}
	case hier.KindUnbound:
		b.WriteString("component")
		if x := in.Stmt.Component; x != nil {
			b.WriteString(" " + string(x.Name))
		}
	default:
		valueKey(&b, in.Param)
	}
	for _, c := range in.Children {
		fmt.Fprintf(&b, "{%s:%s", strings.TrimPrefix(c.Path, in.Path),
			d.key(c))
		if c.Local != nil { // the port map is not the statement's alone
			for _, a := range c.Ports {
				sp := a.Node.Span()
				fmt.Fprintf(&b, ";%d:%d:%d", d.fileID(a.File), sp.Start,
					sp.End)
			}
		}
		b.WriteByte('}')
	}
	k := b.String()
	if len(k) > 256 {
		k = hashOf([]byte(k))
	}
	d.keys[in] = k
	return k
}

// black reports whether in is a black box: the user says so, it has no
// architecture, or it runs a stand-in for an opaque unit.
func (d *design) black(in *hier.Instance) bool {
	if in.Arch == nil || in.Arch.Opaque || d.d.IsStandIn(in) {
		return true
	}
	return named(d.o.BlackBoxes, nameOf(in.Entity),
		string(in.Entity.Name))
}

func ports(r *sema.Region) []*sema.Decl {
	var out []*sema.Decl
	if r != nil {
		for _, x := range r.Decls {
			if x.Kind == sema.DeclPort {
				out = append(out, x)
			}
		}
	}
	return out
}

func (d *design) actual(c *hier.Instance, x *sema.Decl) (*sema.Expr,
	[]hier.PortAssoc, *sema.File,
) {
	if c.Kind != hier.KindUnbound {
		return d.d.PortActual(c, x)
	}
	var parts []hier.PortAssoc
	for i, a := range c.Ports {
		switch {
		case a.Formal == x && a.Part != nil:
			parts = append(parts, a)
		case a.Formal == x, a.Formal == nil && x.Pos == i &&
			ports(x.Parent)[i] == x:
			return a.Actual, nil, a.File
		}
	}
	return nil, parts, nil
}

// name reserves a module name.
func (d *design) name(base string) string {
	n := base
	for i := 2; d.names[n]; i++ {
		n = base + "$" + strconv.Itoa(i)
	}
	d.names[n] = true
	return n
}

// unitOf returns the module of the instance c and the parameters of a
// black box.
func (d *design) unitOf(c *hier.Instance) (*unit, []rtl.Param, error) {
	if c.Kind == hier.KindUnbound {
		return d.component(c)
	}
	if !d.black(c) {
		return d.module(c), nil, nil
	}
	u, ok := d.units[d.key(c)]
	if !ok {
		u = &unit{}
		d.units[d.key(c)] = u
		var err error
		u.mod, u.formals, err = d.box(string(c.Entity.Unit.Library),
			c.Entity, func(x *sema.Decl) (eval.Value, error) {
				_, v, ok := d.d.Shape(c, x)
				if !ok {
					return v, errors.New("the port " + x.Text)
				}
				return v, nil
			})
		if err != nil {
			return nil, nil, err
		}
	}
	return u, params(c.Generics), nil
}

// component is an instance with nothing bound to it.
func (d *design) component(c *hier.Instance) (*unit, []rtl.Param, error) {
	x := c.Stmt.Component
	if x == nil {
		return nil, nil, errors.New("an instance of an unknown unit")
	}
	ev := c.Parent().Evaluator()
	var gs []hier.Generic
	pos := 0
	for _, g := range x.Region.Decls {
		if g.Kind != sema.DeclGeneric {
			continue
		}
		e := g.Value
		for i, a := range c.Stmt.Generics {
			if a.Formal == g || a.Formal == nil && i == pos {
				e = a.Actual
			}
		}
		pos++
		if e == nil {
			return nil, nil, errors.New("the generic " + g.Text +
				" without a value")
		}
		v, err := ev.Value(e)
		if err != nil {
			return nil, nil, err
		}
		ev = ev.Bind(g, v)
		gs = append(gs, hier.Generic{Decl: g, Value: v, Known: true})
	}
	var k strings.Builder
	k.WriteString("component " + string(x.Name))
	shapes := map[*sema.Decl]eval.Value{}
	for _, q := range ports(x.Region) {
		t, err := ev.Layout(q.Type)
		if err != nil {
			return nil, nil, err
		}
		v, err := eval.Default(d.budget, t)
		if err != nil {
			return nil, nil, err
		}
		if q.Value != nil {
			if v, err = ev.Value(q.Value); err != nil {
				return nil, nil, err
			}
			if v, err = eval.Check(v, t); err != nil {
				return nil, nil, err
			}
		}
		shapes[q] = v
		w, err := widthOf(v)
		if err != nil {
			return nil, nil, err
		}
		fmt.Fprintf(&k, ";%s:%d:%d", q.Name, q.Mode, w)
	}
	u, ok := d.units[k.String()]
	if !ok {
		u = &unit{}
		var err error
		u.mod, u.formals, err = d.box("", x,
			func(q *sema.Decl) (eval.Value, error) { return shapes[q], nil })
		if err != nil {
			return nil, nil, err
		}
		d.units[k.String()] = u
	} else {
		// The ports of another declaration of the same component.
		v := *u
		v.formals = slices.Clone(u.formals)
		for i, q := range ports(x.Region) {
			v.formals[i].decl, v.formals[i].shape = q, shapes[q]
		}
		u = &v
	}
	return u, params(gs), nil
}

// box is a module without a body.
func (d *design) box(lib string, e *sema.Decl,
	shape func(*sema.Decl) (eval.Value, error),
) (*rtl.Module, []formal, error) {
	base := string(e.Name)
	if lib != "" {
		base = lib + "." + base
	}
	m := rtl.NewModule(d.name(base))
	m.Kind, m.Library, m.Entity = rtl.BlackBox, lib, string(e.Name)
	b := rtl.NewBuilder(d.out, m)
	var fs []formal
	for _, x := range ports(e.Region) {
		v, err := shape(x)
		if err != nil {
			return nil, nil, err
		}
		w, err := widthOf(v)
		if err != nil {
			return nil, nil, err
		}
		f := formal{decl: x, name: string(x.Name), width: w, shape: v}
		switch x.Mode {
		case sema.ModeIn, sema.ModeNone:
		case sema.ModeOut, sema.ModeBuffer:
			f.dir = rtl.Out
		default:
			f.dir = rtl.InOut
		}
		fs = append(fs, f)
		if w > 0 {
			n := b.Port(f.name, f.dir, w)
			m.Net(n).Type = d.typeOf(x.Type, v)
		}
	}
	d.out.Modules = append(d.out.Modules, m)
	return m, fs, nil
}

// params are the generic values a name or a black box shows.
func params(gs []hier.Generic) []rtl.Param {
	var out []rtl.Param
	for _, g := range gs {
		if g.Decl.Kind != sema.DeclGeneric {
			continue
		}
		p := rtl.Param{Name: string(g.Decl.Name)}
		v := g.Value
		switch {
		case v.T == nil:
			continue
		case v.Kind() == eval.KindInteger, v.Kind() == eval.KindPhysical:
			p.Kind, p.Int = rtl.ParamInt, v.I
		case v.Kind() == eval.KindArray && len(v.E) > 0 && len(v.B) == 1 &&
			v.E[0].Kind() == eval.KindEnum && isStd(v.E[0].T):
			c := make([]byte, len(v.E))
			for i, e := range v.E {
				c[i] = stdBits[e.I].rtl().String()[0]
			}
			p.Kind, p.Bits = rtl.ParamBits, rtl.Const(c)
		default:
			p.Kind, p.Text = rtl.ParamText, v.Image()
			if v.Kind() == eval.KindArray && !printable(p.Text) {
				continue
			}
		}
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b rtl.Param) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return out
}

func printable(s string) bool {
	for i := range len(s) {
		if s[i] < ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}

// module returns the lowered module of the entity instance in.
func (d *design) module(in *hier.Instance) *unit {
	k := d.key(in)
	if u, ok := d.units[k]; ok {
		return u
	}
	// The modules below come first: whether an output is three-state is
	// only known then.
	var below func(in *hier.Instance)
	bad := false
	below = func(in *hier.Instance) {
		for _, c := range in.Children {
			if d.stop {
				return
			}
			switch c.Kind {
			case hier.KindEntity:
				if !d.black(c) && d.module(c).failed {
					bad = true
				}
			case hier.KindBlock, hier.KindGenerate:
				below(c)
			}
		}
	}
	below(in)
	u := &unit{failed: bad}
	d.units[k] = u
	if d.stop {
		u.failed = true
		return u
	}
	lib, ent := string(in.Entity.Unit.Library), string(in.Entity.Name)
	arch := string(in.Arch.Name)
	ps := params(in.Generics)
	name := d.name(rtl.ModuleName(lib, ent, arch, ps))
	registers := map[string]bool{}
	mark := len(d.diags)
	for {
		mod := rtl.NewModule(name)
		mod.Library, mod.Entity, mod.Arch = lib, ent, arch
		mod.Generics = ps
		if f := in.Entity.File; f != nil {
			mod.Srcs = []rtl.Span{d.span(f, in.Entity.Span)}
		}
		g := newGates(rtl.NewBuilder(d.out, mod))
		g.exact = d.o.Properties
		m := &lowering{d: d, in: in, g: g, vs: newValues(g),
			sigs: map[sigKey]int{}, claims: map[int][]claim{},
			latches: map[string]claim{}, regs: map[string]*object{},
			registers: registers}
		m.run()
		if m.wanted && !d.stop {
			for _, x := range d.diags[mark:] {
				delete(d.seen, diagKey(x))
			}
			d.diags = d.diags[:mark]
			continue
		}
		u.mod = mod
		u.failed = u.failed || m.failed || d.stop
		for _, x := range ports(in.Entity.Region) {
			id, ok := m.sigs[sigKey{in, x}]
			if !ok {
				continue
			}
			o := m.objs[id]
			u.formals = append(u.formals, formal{decl: x, name: o.name,
				dir: o.dir, width: o.width, shape: o.shape})
		}
		if !u.failed {
			keep := m.keep
			for _, id := range m.order {
				keep = append(keep, m.objs[id].net)
			}
			mod.SetWatchers()
			infer.Registers(mod)
			sweep(mod, keep)
			d.latchWarnings(m)
			d.resetMismatch(m)
			d.initialValues(m)
			d.out.Modules = append(d.out.Modules, mod)
		}
		return u
	}
}

func diagKey(g diag.Diagnostic) string {
	return fmt.Sprintf("%s:%d:%d:%s:%s", g.Path, g.Line, g.Col, g.Code,
		g.Message)
}

// run lowers everything in the module.
func (m *lowering) run() {
	m.signals(m.in, "")
	by := 0
	var walk func(in *hier.Instance)
	walk = func(in *hier.Instance) {
		for _, p := range m.d.procs[in] {
			if p.Actual != nil {
				continue // instance evaluates it
			}
			if m.d.stop {
				return
			}
			by++
			m.process(p, by)
		}
		for _, c := range in.Children {
			if m.d.stop {
				return
			}
			switch c.Kind {
			case hier.KindBlock:
				by++
				m.portMap(c, strings.TrimPrefix(c.Path,
					m.in.Path+"."), by)
				walk(c)
			case hier.KindGenerate:
				walk(c)
			default:
				by++
				m.instance(c, by)
			}
		}
	}
	walk(m.in)
	if !m.wanted && !m.failed && !m.d.stop {
		m.connect()
	}
}

func (d *design) latchWarnings(m *lowering) {
	for i := 1; i < len(m.g.M.Cells); i++ {
		c := &m.g.M.Cells[i]
		if c.Kind == rtl.Latch {
			if x, ok := m.latches[c.Name]; ok {
				g := diag.New(diag.SynthLatch,
					d.latchName[m.latchKey(rtl.CellID(i))])
				slices.SortStableFunc(x.open, func(a, b arm) int {
					return a.at.node.Offset() - b.at.node.Offset()
				})
				for _, a := range x.open {
					g = g.WithRelated(related(a.at.file, a.at.nodeSpan(),
						a.what))
				}
				d.report(g, x.src)
			}
		}
	}
}

// A constKey is a constant as an instance sees it.
type constKey struct {
	in *hier.Instance
	d  *sema.Decl
}

type constant struct {
	v   eval.Value
	ok  bool
	err error
}

// constant returns the value of x if only the interpreter can compute
// it: it reads a file, or calls an impure function.
func (d *design) constant(in *hier.Instance, x *sema.Decl) constant {
	k := constKey{in, x}
	c, seen := d.consts[k]
	if !seen {
		c.v, c.ok, c.err = d.d.Constant(in, x, d.budget)
		d.consts[k] = c
	}
	return c
}
