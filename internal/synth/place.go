package synth

import (
	"errors"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// A place is a part of an object that an assignment writes. Which part
// may depend on signals.
type place struct {
	obj   int
	path  []step
	shape eval.Value // a value of the part, with its index ranges
}

// A step selects an element or a record field at position at from the
// left, or if slice n elements with at others to their right.
type step struct {
	slice bool
	at    word
	n     int
}

func (s step) static() bool { return allKnown(s.at.bits) }

var errTarget = errors.New("the target is no signal or variable of " +
	"this design unit")

// placeOf resolves the name of an object or a part of one.
func (p *proc) placeOf(e *sema.Expr) (place, error) {
	switch e.Kind {
	case sema.ExprName:
		d := e.Decl
		if d == nil {
			return place{}, errors.New("an external name")
		}
		for d.Kind == sema.DeclAlias && d.Value == nil &&
			d.Target != nil && d.Target != d {
			d = d.Target
		}
		if d.Kind == sema.DeclAlias && d.Value != nil {
			pl, err := p.placeOf(d.Value)
			if err != nil || d.Type == nil || d.Type == d.Value.Type {
				return pl, err
			}
			t, err := p.ev.LayoutIn(d.Type, p.b)
			if err != nil {
				return pl, err
			}
			if pl.shape.Kind() == eval.KindArray && t.Constrained() {
				pl.shape.B = t.Bounds
			}
			return pl, nil
		}
		b, ok := p.binding(d)
		if !ok {
			if d.Kind == sema.DeclSharedVariable {
				return place{}, errShared
			}
			return place{}, errTarget
		}
		if b.place != nil {
			return *b.place, nil
		}
		o := p.m.objs[b.obj]
		sh := o.shape
		if o.local && composite(sh) {
			// An unconstrained local takes the bounds of its value.
			if v, ok := p.st.get(slot{b.obj, o.dom}); ok {
				sh = v
			}
		}
		return place{obj: b.obj, shape: sh}, nil
	case sema.ExprDeref:
		return place{}, errPointer
	case sema.ExprIndex, sema.ExprSlice, sema.ExprSelect:
	case sema.ExprConversion:
		if x := elab.SameValues(e); x != e {
			return p.placeOf(x)
		}
		return place{}, errTarget
	default:
		return place{}, errTarget
	}
	pl, err := p.placeOf(e.Prefix)
	if err != nil {
		return pl, err
	}
	sh := pl.shape
	pl.path = slices.Clone(pl.path)
	switch e.Kind {
	case sema.ExprSelect:
		if sh.Kind() != eval.KindRecord || e.Decl == nil ||
			e.Decl.Pos >= len(sh.E) {
			return pl, errTarget
		}
		pl.path = append(pl.path, step{at: number(int64(e.Decl.Pos))})
		pl.shape = sh.E[e.Decl.Pos]
		return pl, nil
	case sema.ExprIndex:
		if sh.Kind() != eval.KindArray || len(e.Args) != len(sh.B) {
			return pl, errTarget
		}
		idx := make([]eval.Value, len(e.Args))
		for i, a := range e.Args {
			if idx[i], err = p.value(a); err != nil {
				return pl, err
			}
			if !idx[i].HasSymbolic() && sh.B[i].Sym == 0 &&
				!sh.B[i].Contains(idx[i].I) {
				return pl, p.located(eval.IndexError(idx[i].I, sh.B[i]),
					a.Node)
			}
		}
		off, err := p.offset(sh.B, idx)
		if err != nil {
			return pl, err
		}
		pl.path = append(pl.path, step{at: off})
		if len(sh.E) == 0 {
			return pl, errors.New("an index of a null array")
		}
		pl.shape = sh.E[0]
		if allKnown(off.bits) {
			pl.shape = sh.E[toUint(off.bits)]
		}
		return pl, nil
	}
	l, r, dir, err := p.bounds(e.Range)
	if err != nil {
		return pl, err
	}
	if !l.HasSymbolic() && !r.HasSymbolic() && sh.B[0].Sym == 0 {
		rg := eval.Range{Left: l.I, Right: r.I, Dir: dir}
		ar := sh.B[0]
		if !rg.Null() && (dir != ar.Dir || !ar.Contains(l.I) ||
			!ar.Contains(r.I)) {
			return pl, eval.SliceError(rg, ar)
		}
	}
	at, n, err := p.sliceAt(sh, l, r, dir)
	if err != nil {
		return pl, err
	}
	pl.path = append(pl.path, step{slice: true, at: at, n: n})
	out := sh
	if out.T != nil && out.T.Bounds != nil {
		out.T = out.T.BaseType()
	}
	out.E = sh.E[:n]
	if allKnown(at.bits) {
		k := len(sh.E) - n - int(toUint(at.bits))
		out.E = sh.E[k : k+n]
	}
	if out.B, err = p.sliceBounds(l, r, dir, n); err != nil {
		return pl, err
	}
	pl.shape = out
	return pl, nil
}

// bounds evaluates the bounds of a slice, which may be symbolic.
func (p *proc) bounds(rc *sema.RangeCons) (l, r eval.Value, d eval.Dir,
	err error,
) {
	if rc.Left != nil && rc.Right != nil && rc.Attr == nil {
		if l, err = p.value(rc.Left); err == nil {
			r, err = p.value(rc.Right)
		}
		return l, r, rc.Dir, err
	}
	x, err := p.ev.EvalRange(rc, p.b)
	if err == nil {
		l, err = p.Bound(eval.UniversalInteger, x, x.Left)
	}
	if err == nil {
		r, err = p.Bound(eval.UniversalInteger, x, x.Right)
	}
	return l, r, x.Dir, err
}

// assign writes v to the target, a name or an aggregate of names.
func (p *proc) assign(target *sema.Expr, v eval.Value, signal bool,
) error {
	if target.Kind == sema.ExprAggregate {
		return p.assignParts(target, v, signal)
	}
	pl, err := p.placeOf(target)
	if err != nil {
		return p.located(err, target.Node)
	}
	return p.located(p.store(pl, v, target.Node), target.Node)
}

// assignParts assigns the elements of v to an aggregate's names.
func (p *proc) assignParts(target *sema.Expr, v eval.Value, signal bool,
) error {
	if !composite(v) || v.F != 0 {
		return errOperands
	}
	at := 0
	for i, a := range target.Assocs {
		if a.Others {
			return errors.New("others in an aggregate target")
		}
		pos := []int{at}
		var pl place
		slice := false
		if v.Kind() == eval.KindArray && at < len(v.E) &&
			a.Value.Kind != sema.ExprAggregate {
			var err error
			if pl, err = p.placeOf(a.Value); err != nil {
				return p.located(err, a.Value.Node)
			}
			slice = isSlice(pl.shape, v)
		}
		if len(a.Choices) > 0 {
			pos = pos[:0]
			for _, c := range a.Choices {
				k, err := p.position(c, v)
				if err != nil {
					return p.located(err, c.Node)
				}
				pos = append(pos, k...)
			}
		} else if slice {
			pos = pos[:0]
			for k := range pl.shape.E {
				pos = append(pos, at+k)
			}
		} else if v.Kind() == eval.KindRecord {
			pos[0] = i
		}
		at += len(pos)
		if slice || len(pos) != 1 {
			part := eval.Value{T: v.T, B: []eval.Range{oneTo(len(pos))}}
			for _, k := range pos {
				if k >= len(v.E) {
					return eval.LengthError(int64(at), int64(len(v.E)))
				}
				part.E = append(part.E, v.E[k])
			}
			if part.T != nil && part.T.Bounds != nil {
				part.T = part.T.BaseType()
			}
			if err := p.assign(a.Value, part, signal); err != nil {
				return err
			}
			continue
		}
		if pos[0] >= len(v.E) {
			return eval.LengthError(int64(at), int64(len(v.E)))
		}
		if err := p.assign(a.Value, v.E[pos[0]], signal); err != nil {
			return err
		}
	}
	if v.Kind() == eval.KindArray && at != len(v.E) {
		return eval.LengthError(int64(at), int64(len(v.E)))
	}
	return nil
}

// isSlice reports whether an object like x takes several elements of the
// array v and not one (VHDL-2008, LRM 10.6.2.1): sema types a target
// before it knows the value's type.
func isSlice(x, v eval.Value) bool {
	if x.Kind() != eval.KindArray {
		return false
	}
	return !composite(v.E[0]) ||
		x.T != nil && v.T != nil && x.T.BaseType() == v.T.BaseType()
}

// position returns the elements of v a choice of an aggregate names.
func (p *proc) position(c *sema.Expr, v eval.Value) ([]int, error) {
	if v.Kind() == eval.KindRecord {
		if c.Decl == nil || c.Decl.Pos >= len(v.E) {
			return nil, errTarget
		}
		return []int{c.Decl.Pos}, nil
	}
	r := eval.Range{}
	if c.Kind == sema.ExprRange {
		var err error
		if r, err = p.ev.EvalRange(c.Range, p.b); err != nil {
			return nil, err
		}
	} else {
		x, err := p.value(c)
		if err != nil {
			return nil, err
		}
		r = eval.Range{Left: x.I, Right: x.I}
	}
	if r.Sym != 0 || v.B[0].Sym != 0 {
		return nil, errBounds
	}
	var out []int
	for i := range r.Len() {
		if !v.B[0].Contains(r.At(i)) {
			return nil, eval.IndexError(r.At(i), v.B[0])
		}
		out = append(out, int(v.B[0].Offset(r.At(i))))
	}
	return out, nil
}

// store writes v to pl.
func (p *proc) store(pl place, v eval.Value, n cst.Node) error {
	if err := p.b.Step(1 + int64(len(v.E))); err != nil {
		return err
	}
	o := p.m.objs[pl.obj]
	if o.mem != nil {
		return p.writeMem(pl, v)
	}
	if o.port && o.dir == rtl.In {
		return errors.New("an assignment to an input")
	}
	k, cur, err := p.pending(pl.obj)
	if err != nil {
		return err
	}
	nv, err := p.setAt(cur, pl.path, v)
	if err != nil {
		return err
	}
	if o.signal && o.cur.T != nil && o.dir != rtl.InOut {
		nv = p.keepAt(o, nv, o.cur, pl.path)
	}
	p.st.set(k, nv)
	if !o.local {
		w, ok := p.wrote[k]
		if !ok {
			w = write{seq: p.n, src: site{p.top().file, n}}
			if len(p.at) > 0 && (w.src.file == nil || w.src.file.Bundled) {
				w.src = p.at[len(p.at)-1]
			}
		}
		w.last = p.n
		p.wrote[k] = w
	}
	return nil
}

// keepAt returns nv with the scalars path selects unassigned where they
// are the signal's own value: "x <= x" stores x, it is no loop.
func (p *proc) keepAt(o *object, nv, own eval.Value, path []step,
) eval.Value {
	if len(path) > 0 {
		s := path[0]
		if s.slice || !s.static() {
			return nv
		}
		i := toUint(s.at.bits)
		nv.E[i] = p.keepAt(o, nv.E[i], own.E[i], path[1:])
		return nv // setAt made the slice
	}
	if !composite(nv) {
		if k, h := nv.Symbolic(); k != 0 && k != symHold {
			if ok, oh := own.Symbolic(); ok == k && oh == h {
				o.kept = true
				return hold(nv)
			}
		}
		return nv
	}
	if len(nv.E) != len(own.E) {
		return nv
	}
	var e []eval.Value
	for i := range nv.E {
		x := p.keepAt(o, nv.E[i], own.E[i], nil)
		if e == nil && (composite(x) || x.F != nv.E[i].F) {
			e = slices.Clone(nv.E)
		}
		if e != nil {
			e[i] = x
		}
	}
	if e != nil {
		nv.E = e
	}
	return nv
}

// setAt returns cur with the part path selects replaced by v.
func (p *proc) setAt(cur eval.Value, path []step, v eval.Value,
) (eval.Value, error) {
	if len(path) == 0 {
		return p.conform(v, cur)
	}
	s := path[0]
	n := len(cur.E)
	e := slices.Clone(cur.E)
	out := cur
	out.E = e
	if !s.slice {
		if s.static() {
			i := toUint(s.at.bits)
			if i >= uint64(n) {
				return cur, errors.New("an element outside the object")
			}
			x, err := p.setAt(e[i], path[1:], v)
			e[i] = x
			return out, err
		}
		for i := range e {
			if err := p.b.Step(1); err != nil {
				return cur, err
			}
			c := p.isAt(s.at, i)
			if c == b0 {
				continue
			}
			x, err := p.setAt(e[i], path[1:], v)
			if err != nil {
				return cur, err
			}
			if e[i], err = p.choose(c, x, e[i]); err != nil {
				return cur, err
			}
		}
		return out, nil
	}
	if s.n == 0 {
		return cur, nil
	}
	part := func(right int) (eval.Value, int, error) {
		k := n - s.n - right
		if k < 0 {
			return cur, k, errors.New("a slice outside the object")
		}
		sub := cur
		sub.B = []eval.Range{downto(s.n)}
		sub.E = cur.E[k : k+s.n]
		if sub.T != nil && sub.T.Bounds != nil {
			sub.T = sub.T.BaseType()
		}
		x, err := p.setAt(sub, path[1:], v)
		return x, k, err
	}
	if s.static() {
		x, k, err := part(int(toUint(s.at.bits)))
		if err != nil {
			return cur, err
		}
		copy(e[k:], x.E)
		return out, nil
	}
	conds := make([][]bit, n)
	vals := make([][]eval.Value, n)
	for r := 0; r <= n-s.n; r++ {
		if err := p.b.Step(1); err != nil {
			return cur, err
		}
		c := p.isAt(s.at, r)
		if c == b0 {
			continue
		}
		x, k, err := part(r)
		if err != nil {
			return cur, err
		}
		for i := range x.E {
			conds[k+i] = append(conds[k+i], c)
			vals[k+i] = append(vals[k+i], x.E[i])
		}
	}
	for i := range e {
		if len(conds[i]) == 0 {
			continue
		}
		x, err := p.merge(conds[i], vals[i], e[i])
		if err != nil {
			return cur, err
		}
		e[i] = x
	}
	return out, nil
}

// isAt is the condition that the position w is i.
func (p *proc) isAt(w word, i int) bit {
	if int64(i) < w.lo || int64(i) > w.hi {
		return b0
	}
	return p.g.eq(w.bits, constBits(uint64(i), len(w.bits)))
}

// conform returns v with the subtypes and index ranges of the object
// value old (LRM 10.6.2.1).
func (p *proc) conform(v, old eval.Value) (eval.Value, error) {
	switch old.Kind() {
	case eval.KindArray, eval.KindRecord:
		if v.F != 0 {
			return v, errWholeMem(v)
		}
		if len(v.E) != len(old.E) {
			return v, eval.LengthError(int64(len(old.E)),
				int64(len(v.E)))
		}
		out := eval.Value{T: old.T, B: old.B, E: v.E}
		if len(v.E) == 0 || old.Kind() == eval.KindArray &&
			v.E[0].Kind() == eval.KindEnum {
			return out, nil
		}
		out.E = make([]eval.Value, len(v.E))
		for i := range v.E {
			x, err := p.conform(v.E[i], old.E[i])
			if err != nil {
				return v, err
			}
			out.E[i] = x
		}
		return out, nil
	}
	if old.T == nil {
		return v, nil
	}
	if k, _ := v.Symbolic(); k != 0 {
		return p.clipTo(v, old.T), nil
	}
	return eval.Check(v, old.T)
}
