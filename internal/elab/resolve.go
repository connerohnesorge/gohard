package elab

import (
	"errors"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/ieeenative"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/sim"
)

// FuncResolver is a resolution function run by the interpreter on the
// vendored source (ieee.std_logic_1164.resolved, a user function): it
// builds the array of driver values the function takes and calls it
// through the shared evaluator, charging the run's budget.
type FuncResolver struct {
	Fn  *sema.Decl
	ev  *sema.Evaluator
	arr *eval.Type // the parameter's (unconstrained) array type
	// subs[n] is the argument subtype of n drivers, built on first
	// use: a net resolves the same few driver counts over and over.
	subs []*eval.Type
	// native resolves natively (ieeenative.Resolve): Fn is
	// ieee.std_logic_1164.resolved and the design runs native bodies
	// (#59). rt is then the result subtype, STD_ULOGIC.
	native bool
	rt     *eval.Type
	// out is the result subtype, nil when it is not known.
	out *eval.Type
}

// Memoizable implements sim.Memoizable: a resolution function is pure
// (LRM 4.6) and its warm calls cost the same steps (sema's memo).
func (f *FuncResolver) Memoizable() {}

// Associative implements sim.Associative. Of a function of the user it
// is not known.
func (f *FuncResolver) Associative() bool { return nativeResolved(f.Fn) }

// Resolve implements sim.Resolver.
func (f *FuncResolver) Resolve(b *eval.Budget, drivers []eval.Value) (
	eval.Value, error,
) {
	if f.native && len(drivers) > 0 {
		if pr, ok := b.Observer().(*sema.Profile); ok {
			pr.Enter(f.Fn) // the #35 measure, as for ev.Call
			defer pr.Exit()
		}
		if p, ok := ieeenative.Resolve(drivers); ok {
			// The steps of the native call on its array argument.
			_, err := metered(b, func(sb *eval.Budget) (struct{}, error) {
				return struct{}{}, sb.Step(1 + int64(len(drivers)))
			})
			return eval.Enum(f.rt, p), err
		}
	}
	n := int64(len(drivers))
	r := eval.Range{Left: 0, Right: n - 1, Dir: eval.To}
	if len(f.arr.Index) > 0 && f.arr.Index[0] != nil {
		lo := f.arr.Index[0].Range.Low()
		r = eval.Range{Left: lo, Right: lo + n - 1, Dir: eval.To}
	}
	elems := make([]eval.Value, n)
	for i, v := range drivers {
		v.T = f.arr.Elem
		elems[i] = v
	}
	arg := eval.Array(f.subtype(len(drivers), r), []eval.Range{r}, elems)
	return metered(b, func(sb *eval.Budget) (eval.Value, error) {
		return f.ev.Call(f.Fn, []eval.Value{arg}, sb)
	})
}

// subtype returns the argument subtype of n drivers, index range r.
func (f *FuncResolver) subtype(n int, r eval.Range) *eval.Type {
	if n >= len(f.subs) {
		if n > 64 {
			return f.arr.ArraySubtype(r)
		}
		f.subs = append(f.subs, make([]*eval.Type, n+1-len(f.subs))...)
	}
	if f.subs[n] == nil {
		f.subs[n] = f.arr.ArraySubtype(r)
	}
	return f.subs[n]
}

// nativeResolved reports whether fn is the resolution function of
// STD_LOGIC, ieee.std_logic_1164.resolved, as bundled.
func nativeResolved(fn *sema.Decl) bool {
	u := fn.Unit
	return u != nil && u.File != nil && u.File.Bundled &&
		u.Library == "ieee" && u.Name == "std_logic_1164" &&
		fn.Name == "resolved" && len(fn.Params) == 1
}

type resolverEntry struct {
	fn *sema.Decl
	r  sim.Resolver
}

// resolver returns the (shared) resolver of resolution function fn.
func (d *Design) resolver(fn *sema.Decl) (sim.Resolver, error) {
	for _, e := range d.res {
		if e.fn == fn {
			return e.r, nil
		}
	}
	if len(fn.Params) != 1 {
		return nil, errors.New("resolution function " + fn.Text +
			" does not take one parameter")
	}
	ev := sema.NewEvaluator(d.r, d.Budget.Limit())
	arr, err := ev.Layout(fn.Params[0].Type)
	if err != nil {
		return nil, err
	}
	if arr.Kind != eval.KindArray || arr.Elem == nil {
		return nil, errors.New("resolution function " + fn.Text +
			" does not take an array")
	}
	ev.SetNativeBodies(d.native)
	fr := &FuncResolver{Fn: fn, ev: ev.WithMemo(), arr: arr}
	fr.out, _ = ev.Layout(fn.Type)
	if d.native && nativeResolved(fn) {
		if fr.rt, err = ev.Layout(fn.Type); err != nil {
			return nil, err
		}
		fr.native = true
	}
	// Warm the evaluator's constant cache (the resolution table) at
	// elaboration, so every simulation call costs the same steps and a
	// forked kernel counts like a fresh one.
	// Two such values need not have a resolution (a sum of integers).
	init, err := eval.Default(d.Budget, arr.Elem)
	if err != nil {
		return nil, err
	}
	if _, err = fr.Resolve(d.Budget, []eval.Value{init, init}); err !=
		nil && eval.CodeOf(err) == eval.ErrCodeBudget {
		return nil, err
	}
	d.res = append(d.res, resolverEntry{fn, fr})
	return fr, nil
}

// resolution sets the resolution of signal s of subtype st: one
// resolver for every scalar subelement when they agree, else one per
// subelement. A resolution function of a whole composite is not
// supported yet, which is reported unless s shares the nets of another
// signal.
func (d *Design) resolution(s *sim.Signal, st *sema.Type) {
	var fns []*sema.Decl
	composite := false
	// outer are the resolution indications of the enclosing subtypes
	// for this part, outermost first. The outermost function applies:
	// its subtype was declared last.
	var walk func(t *sema.Type, v eval.Value, outer []*sema.Resolution)
	walk = func(t *sema.Type, v eval.Value, outer []*sema.Resolution) {
		res := outer
		var base *sema.Type
		if t != nil {
			base = t.Base()
			if r := t.ResolutionOf(); r != nil {
				res = append(slices.Clip(outer), r)
			}
		}
		var fn *sema.Decl
		for _, r := range res {
			if r.Func != nil {
				fn = r.Func
				break
			}
		}
		if isLeaf(v) {
			fns = append(fns, fn)
			return
		}
		composite = composite || fn != nil
		switch v.Kind() {
		case eval.KindArray:
			var in []*sema.Resolution
			for _, r := range res {
				if r.Elem != nil {
					in = append(in, r.Elem)
				}
			}
			var et *sema.Type
			if t != nil && t.ElemSub != nil {
				et = t.ElemSub
			} else if base != nil {
				et = base.Elem
			}
			for _, e := range v.E {
				walk(et, e, in)
			}
		case eval.KindRecord:
			for i, e := range v.E {
				var ft *sema.Type
				if t != nil && i < len(t.FieldSubs) &&
					t.FieldSubs[i] != nil {
					ft = t.FieldSubs[i]
				} else if base != nil && i < len(base.Fields) {
					ft = base.Fields[i].Type
				}
				var in []*sema.Resolution
				for _, r := range res {
					if i < len(r.Fields) && r.Fields[i] != nil {
						in = append(in, r.Fields[i])
					}
				}
				walk(ft, e, in)
			}
		}
	}
	walk(st, s.Init, nil)
	if composite && s.Collapsed {
		return
	}
	if composite {
		d.unsupported(s.Src, "a resolution function of a composite "+
			"signal")
		return
	}
	same := true
	for _, f := range fns {
		same = same && f == fns[0]
	}
	if len(fns) == 0 || (same && fns[0] == nil) {
		return
	}
	rs := make([]sim.Resolver, len(fns))
	for i, f := range fns {
		if f == nil {
			continue
		}
		r, err := d.resolver(f)
		if err != nil {
			d.runtime(s.Src, s.Path, err)
			return
		}
		rs[i] = r
	}
	if same {
		s.Resolve = rs[0]
		return
	}
	s.LeafResolve = rs
}
