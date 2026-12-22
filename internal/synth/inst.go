package synth

import (
	"errors"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// A formal is a port of an instantiated module.
type formal struct {
	decl  *sema.Decl
	name  string
	dir   rtl.Dir
	width int
	shape eval.Value
}

// A unit is a finished module.
type unit struct {
	mod     *rtl.Module
	formals []formal
	failed  bool
}

// instance places the module of c.
func (m *lowering) instance(c *hier.Instance, by int) {
	at := site{m.d.fileOf(c.Parent()), c.Stmt.Node}
	path := strings.TrimPrefix(c.Path, m.in.Path+".")
	u, params, err := m.d.unitOf(c)
	if err != nil {
		m.report(err, at)
		return
	}
	if u.failed {
		m.failed = true
		return
	}
	p := m.newProc(c.Parent(), path, at.file)
	defer p.watchChecks()()
	defer p.enterStmt(c.Stmt.Node)()
	m.g.Hint = path
	defer func() { m.g.Hint = "" }()
	id := m.g.Instance(path, rtl.Instance{Of: u.mod.Name, Params: params})
	conn := func(f formal, dir rtl.Dir, s rtl.Sig) {
		x := m.g.M.Cell(id).Inst
		i, _ := slices.BinarySearchFunc(x.Conns, f.name,
			func(c rtl.Conn, n string) int {
				return strings.Compare(c.Port, n)
			})
		x.Conns = slices.Insert(x.Conns, i, rtl.Conn{Port: f.name,
			Dir: dir, Sig: s})
	}
	for _, f := range u.formals {
		if f.width == 0 {
			continue
		}
		a, parts := m.d.actual(c, f.decl)
		if a != nil {
			// What is checked of a value is said at the actual.
			p.at = append(p.at, site{at.file, a.Node})
		}
		var err error
		if f.dir == rtl.In {
			var bs []bit
			if bs, err = p.input(f, a, parts); err == nil {
				conn(f, rtl.In, m.g.sig(bs))
			}
			if m.g.bad {
				m.g.bad = false
				err = errEdgeData
			}
		} else if m.d.d.Converted(c, f.decl) {
			err = errFormalConversion
		} else {
			err = p.output(f, a, parts, path, by, at,
				func(s rtl.Sig) { conn(f, f.dir, s) })
		}
		if a != nil {
			p.at = p.at[:len(p.at)-1]
		}
		if err != nil {
			m.report(p.located(err, c.Stmt.Node), at)
		}
	}
	if !m.wanted && !m.failed {
		m.finishChecks(nil, p)
	}
}

// bindFormal makes the port f a name of the process, with an unassigned
// value.
func (p *proc) bindFormal(f formal, parts []sema.Association) int {
	id := p.local(f.decl, holdAll(f.shape))
	p.top().vars[f.decl] = binding{obj: id}
	for _, a := range parts {
		p.top().vars[a.Formal] = binding{obj: id}
	}
	return id
}

// input returns the bits of the actual of the input port f.
func (p *proc) input(f formal, a *sema.Expr, parts []sema.Association,
) ([]bit, error) {
	if parts != nil {
		id := p.bindFormal(f, parts)
		for _, x := range parts {
			if x.Actual == nil || x.Actual.Kind == sema.ExprOpen {
				continue
			}
			v, err := p.valueFor(x.Actual, x.Part)
			if err != nil {
				return nil, err
			}
			if err := p.assign(x.Part, v, true); err != nil {
				return nil, err
			}
		}
		v, err := p.load(id)
		if err != nil {
			return nil, err
		}
		return p.flat(v, f.shape)
	}
	if a == nil || a.Kind == sema.ExprOpen {
		return p.flat(f.shape, f.shape)
	}
	id := p.bindFormal(f, nil)
	name := &sema.Expr{Kind: sema.ExprName, Decl: f.decl,
		Type: f.decl.Type}
	v, err := p.valueFor(a, name)
	if err != nil {
		return nil, err
	}
	if v, err = p.conform(v, f.shape); err != nil {
		return nil, p.located(err, a.Node)
	}
	_ = id
	return p.flat(v, f.shape)
}

// span returns the bits a static place covers: the lowest and how many.
func (p *proc) span(pl place) (lo, w int, err error) {
	v := p.m.objs[pl.obj].shape
	if w, err = widthOf(v); err != nil {
		return 0, 0, err
	}
	for _, s := range pl.path {
		if !s.static() {
			return 0, 0, errors.New("a port connected to a part of a " +
				"signal that another signal selects")
		}
		at := int(toUint(s.at.bits))
		var right []eval.Value
		if s.slice {
			right = v.E[len(v.E)-at:]
			v.E = v.E[len(v.E)-at-s.n : len(v.E)-at]
		} else {
			right = v.E[at+1:]
			v = v.E[at]
		}
		for _, e := range right {
			n, err := widthOf(e)
			if err != nil {
				return 0, 0, err
			}
			lo += n
		}
	}
	w, err = widthOf(v)
	return lo, w, err
}

// output connects the output or inout port f.
func (p *proc) output(f formal, a *sema.Expr, parts []sema.Association,
	path string, by int, at site, conn func(rtl.Sig),
) error {
	m := p.m
	claimAt := func(e *sema.Expr, w int) (int, claim, error) {
		pl, err := p.placeOf(elab.SameValues(e))
		if err != nil {
			return 0, claim{}, p.located(err, e.Node)
		}
		o := m.objs[pl.obj]
		if o.mem != nil {
			return 0, claim{}, wholeMem{pl.obj}
		}
		if !o.signal {
			return 0, claim{}, p.located(errTarget, e.Node)
		}
		lo, n, err := p.span(pl)
		if err == nil && n != w {
			err = p.located(eval.LengthError(int64(w), int64(n)), e.Node)
		}
		return pl.obj, claim{lo: lo, w: n, by: by,
			src: site{p.top().file, e.Node}, scope: ""}, err
	}
	if parts == nil {
		if a == nil || a.Kind == sema.ExprOpen {
			return nil
		}
		if done, err := p.outputInt(f, a, path, conn, claimAt); done {
			return err
		}
		obj, c, err := claimAt(a, f.width)
		if err != nil {
			return err
		}
		if f.dir == rtl.InOut {
			c.bus = conn
		} else {
			c.inst = func(n rtl.NetID) { conn(m.g.M.Sig(n)) }
		}
		m.claims[obj] = append(m.claims[obj], c)
		return nil
	}
	if f.dir == rtl.InOut {
		return errors.New("a three-state port connected in parts")
	}
	n := m.g.Net(path+"."+f.name, f.width)
	conn(m.g.M.Sig(n))
	p.bindFormal(f, parts)
	for _, x := range parts {
		if x.Actual == nil || x.Actual.Kind == sema.ExprOpen {
			continue
		}
		pl, err := p.placeOf(x.Part)
		if err != nil {
			return err
		}
		lo, w, err := p.span(pl)
		if err != nil {
			return err
		}
		obj, c, err := claimAt(x.Actual, w)
		if err != nil {
			return err
		}
		c.bits = netBits(n, f.width)[lo : lo+w]
		m.claims[obj] = append(m.claims[obj], c)
	}
	return nil
}

// outputInt connects an integer output whose subtype takes another
// number of bits than the signal it drives, or whose values are checked.
func (p *proc) outputInt(f formal, a *sema.Expr, path string,
	conn func(rtl.Sig),
	claimAt func(*sema.Expr, int) (int, claim, error),
) (bool, error) {
	if f.dir != rtl.Out || f.shape.Kind() != eval.KindInteger {
		return false, nil
	}
	pl, err := p.placeOf(elab.SameValues(a))
	if err != nil {
		return true, p.located(err, a.Node)
	}
	w, err := widthOf(pl.shape)
	same := w == f.width
	if a, b := f.shape.T, pl.shape.T; same && p.oblige != nil &&
		a != nil && b != nil {
		same = b.Range.Low() <= a.Range.Low() &&
			a.Range.High() <= b.Range.High()
	}
	if err != nil || same {
		return err != nil, err
	}
	n := p.m.g.Net(path+"."+f.name, f.width)
	conn(p.m.g.M.Sig(n))
	v, err := p.m.vs.build(f.shape, netBits(n, f.width))
	if err != nil {
		return true, err
	}
	if v, err = p.conform(v, pl.shape); err != nil {
		return true, p.located(err, a.Node)
	}
	bs, err := p.flat(v, pl.shape)
	if err != nil {
		return true, err
	}
	obj, c, err := claimAt(a, w)
	if err != nil {
		return true, err
	}
	c.bits = bs
	p.m.claims[obj] = append(p.m.claims[obj], c)
	return true, nil
}
