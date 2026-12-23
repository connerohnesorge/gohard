package synth

import (
	"errors"

	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// This file is the sema.Dynamic of a process: what names mean, and the
// calls of subprograms, whose bodies are executed in place.

type (
	objRef   struct{ obj int }
	constRef struct{ c constant }
	placeRef struct{ pl place }
	errRef   struct{ err error }

	// callFn is a function the static evaluator does not call: impure
	// or with a signal parameter.
	callFn struct {
		x      *sema.Decl
		e      *sema.Expr
		places []*place
	}
)

var errShared = errors.New("a shared variable that is no memory " +
	"accessed at clock edges")

// maxFrames bounds the nesting of calls.
const maxFrames = 256

var (
	_ sema.Dynamic        = (*proc)(nil)
	_ sema.GenericDynamic = (*proc)(nil)
	_ eval.Symbolic       = (*proc)(nil)
	_ eval.Bounded        = (*proc)(nil)
	_ eval.Checked        = (*proc)(nil)
)

// binding returns what the name of d means here.
func (p *proc) binding(d *sema.Decl) (binding, bool) {
	d = d.Denotes()
	for i := len(p.frames) - 1; i >= 0; i-- {
		if b, ok := p.frames[i].vars[d]; ok {
			return b, true
		}
	}
	if d.Kind == sema.DeclSignal || d.Kind == sema.DeclPort ||
		d.Kind == sema.DeclSharedVariable {
		id, ok := p.m.signalOf(p.in, d)
		return binding{obj: id}, ok
	}
	return binding{}, false
}

// Ref implements sema.Dynamic.
func (p *proc) Ref(d *sema.Decl) (eval.Ref, bool) {
	switch d.Kind {
	case sema.DeclSignal, sema.DeclPort, sema.DeclVariable,
		sema.DeclConstant, sema.DeclParameter, sema.DeclLoopParam,
		sema.DeclGeneric, sema.DeclSharedVariable:
	default:
		return nil, false
	}
	b, ok := p.binding(d)
	switch {
	case ok && b.place != nil:
		return placeRef{*b.place}, true
	case ok:
		return objRef{b.obj}, true
	case d.Kind == sema.DeclSharedVariable:
		return errRef{errShared}, true
	case d.Kind == sema.DeclSignal || d.Kind == sema.DeclPort:
		return errRef{errors.New("the signal " + d.Text +
			", which is not part of the design unit")}, true
	case d.Kind == sema.DeclConstant:
		if c := p.m.d.constant(p.in, d); c.ok {
			return constRef{c}, true
		}
	}
	return nil, false
}

// Load implements sema.Dynamic.
func (p *proc) Load(ref eval.Ref) (eval.Value, error) {
	switch r := ref.(type) {
	case objRef:
		return p.load(r.obj)
	case placeRef:
		return p.loadPlace(r.pl)
	case constRef:
		return r.c.v, r.c.err
	case errRef:
		return eval.Value{}, r.err
	}
	return eval.Value{}, errors.New("unknown reference")
}

// loadPlace returns the value of a part.
func (p *proc) loadPlace(pl place) (eval.Value, error) {
	v, err := p.load(pl.obj)
	if err != nil {
		return v, err
	}
	for i, s := range pl.path {
		if v.F != 0 && v.Kind() == eval.KindArray && !s.slice {
			if v, err = p.readMem(int(v.I), s.at); err != nil {
				return v, err
			}
			continue
		}
		if v.F != 0 && composite(v) {
			return v, errWholeMem(v)
		}
		n := len(v.E)
		if !s.slice {
			off := eval.SymbolicScalar(eval.UniversalInteger, 0, 0)
			off = p.word(eval.UniversalInteger, s.at)
			a := v
			a.B = []eval.Range{{Left: 0, Right: int64(n) - 1}}
			if v.Kind() == eval.KindRecord {
				v = v.E[off.I]
				continue
			}
			if v, err = p.index(a, []eval.Value{off}); err != nil {
				return v, err
			}
			continue
		}
		a := v
		a.B = []eval.Range{downto(n)}
		lo := p.word(eval.UniversalInteger, s.at)
		w, _ := p.asWord(lo)
		hw, err := p.arith(eval.OpAdd, w, number(int64(s.n)-1))
		if err != nil {
			return v, err
		}
		if v, err = p.Slice(p.b, a, p.word(eval.UniversalInteger, hw), lo,
			eval.Downto); err != nil {
			return v, err
		}
		_ = i
	}
	if composite(v) {
		v.B = pl.shape.B
	}
	return v, nil
}

// Index implements eval.Symbolic.
func (p *proc) Index(_ *eval.Budget, a eval.Value, idx []eval.Value,
) (eval.Value, error) {
	if a.F != 0 {
		off, err := p.offset(a.B, idx)
		if err != nil {
			return eval.Value{}, err
		}
		return p.readMem(int(a.I), off)
	}
	return p.index(a, idx)
}

// Lower implements sema.Dynamic.
func (p *proc) Lower(ev *sema.Evaluator, e *sema.Expr, b *eval.Budget,
) (eval.Expr, bool, error) {
	switch e.Kind {
	case sema.ExprUnknown:
		if v, ok := p.calls[e]; ok {
			return &eval.Const{V: v}, true, nil
		}
	case sema.ExprName:
		if e.Decl == nil {
			return nil, true, errors.New("an external name")
		}
	case sema.ExprAttr:
		return p.lowerAttr(e)
	case sema.ExprCall:
		return p.lowerCall(ev, e, b)
	case sema.ExprDeref, sema.ExprAllocator:
		return nil, true, errPointer
	}
	return nil, false, nil
}

func (p *proc) lowerAttr(e *sema.Expr) (eval.Expr, bool, error) {
	if e.Prefix == nil {
		return nil, false, nil
	}
	switch e.Attr {
	case "event":
		pl, err := p.placeOf(e.Prefix)
		if err != nil {
			return nil, true, err
		}
		v, err := p.loadPlace(pl)
		if err != nil {
			return nil, true, err
		}
		b, ok := p.oneBit(v)
		if !ok || b.isEdge() {
			return nil, true, errors.New("'event of a signal that is " +
				"no single bit")
		}
		c := b0
		if !b.isConst() {
			c = p.clockEdge(b, edgeEvent)
		}
		return &eval.Const{V: p.leaf(eval.Bool(false).T, []bit{c})},
			true, nil
	case "active", "last_event", "last_active", "last_value", "driving",
		"driving_value", "stable", "quiet", "transaction", "delayed":
		if _, err := p.placeOf(e.Prefix); err != nil {
			return nil, false, nil
		}
		return nil, true, errors.New("the signal attribute '" +
			string(e.Attr))
	}
	return nil, false, nil
}

// clockEdge returns an edge of the signal bit b, looking through an
// inverter.
func (p *proc) clockEdge(b bit, k edgeKind) bit {
	if d := p.g.defs[b]; d.op == gNot && k != edgeEvent {
		k = edgeRise + edgeFall - k
		b = d.a
	}
	return p.g.edge(edge{k, b, b1})
}

// edgeCall recognises rising_edge and falling_edge of a bundled package,
// or predefined for bit and boolean.
func edgeCall(x *sema.Decl) (edgeKind, bool) {
	u := x.Unit
	bundled := u != nil && u.File != nil && u.File.Bundled
	if !bundled && !x.Implicit ||
		len(x.Params) != 1 || x.Params[0].Class != sema.ClassSignal {
		return 0, false
	}
	switch x.Name {
	case "rising_edge":
		return edgeRise, true
	case "falling_edge":
		return edgeFall, true
	}
	return 0, false
}

func (p *proc) lowerCall(ev *sema.Evaluator, e *sema.Expr,
	b *eval.Budget,
) (eval.Expr, bool, error) {
	if e.Decl == nil {
		return nil, false, nil
	}
	x := e.Decl.Denotes()
	if x.Kind != sema.DeclFunction || x.Implicit && x.Op != 0 {
		return nil, false, nil
	}
	signals := false
	for _, q := range x.Params {
		signals = signals || q.Class == sema.ClassSignal
		if q.Class == sema.ClassFile {
			return nil, true, errors.New("a file")
		}
	}
	if x.Parent != nil && x.Parent.Kind == sema.RegionProtected {
		return nil, true, errShared
	}
	if sema.Pure(x) && !signals {
		return nil, false, nil // see Call
	}
	_, edge := edgeCall(x)
	if x.Implicit && !edge || !x.Implicit && ev.Body(x) == nil {
		return nil, true, errors.New("the function " + x.Text +
			", which only runs in a simulation")
	}
	acts, err := sema.Actuals(e, x)
	if err != nil {
		return nil, true, err
	}
	fn := &callFn{x: x, e: e, places: make([]*place, len(acts))}
	var args []eval.Expr
	for i, a := range acts {
		if x.Params[i].Class == sema.ClassSignal {
			pl, err := p.placeOf(a)
			if err != nil {
				return nil, true, err
			}
			fn.places[i] = &pl
			args = append(args, &eval.Const{})
			continue
		}
		ax, err := ev.Lower(a, b)
		if err != nil {
			return nil, true, err
		}
		args = append(args, ax)
	}
	return &eval.Call{Fn: fn, Args: args}, true, nil
}

// Call implements sema.Dynamic. A function with constant arguments is
// the static evaluator's.
func (p *proc) Call(fn eval.Func, args []eval.Value, b *eval.Budget,
) (eval.Value, bool, error) {
	switch f := fn.(type) {
	case *callFn:
		if k, ok := edgeCall(f.x); ok {
			v, err := p.loadPlace(*f.places[0])
			if err != nil {
				return v, true, err
			}
			c, ok := p.oneBit(v)
			if !ok || c.isEdge() {
				return v, true, errOperands
			}
			if c.isConst() {
				return eval.Bool(false), true, nil
			}
			return p.leaf(eval.Bool(false).T, []bit{p.clockEdge(c, k)}),
				true, nil
		}
		v, err := p.function(f.x, f.e, args, f.places)
		return v, true, err
	case *sema.Decl:
		sym := false
		for i := range args {
			sym = sym || args[i].HasSymbolic() || floating(args[i])
		}
		x := f.Denotes()
		if !sym || x.Kind != sema.DeclFunction {
			return eval.Value{}, false, nil
		}
		if ieeePackage(x) != "" {
			rt, err := p.ev.LayoutIn(x.Type, b)
			if err != nil {
				return eval.Value{}, true, err
			}
			if err := p.arguments(x, args, b); err != nil {
				return eval.Value{}, true, err
			}
			v, ok, err := p.ieee(x, args, rt)
			if ok || err != nil {
				return v, true, err
			}
		}
		v, err := p.function(x, &sema.Expr{Kind: sema.ExprCall, Decl: f},
			args, nil)
		return v, true, err
	}
	return eval.Value{}, false, nil
}

// arguments checks the integers among args against the parameters of x,
// a function of ieee whose body may not be executed: most counts and
// numbers there are NATURAL.
func (p *proc) arguments(x *sema.Decl, args []eval.Value, b *eval.Budget,
) error {
	if p.oblige == nil || len(args) != len(x.Params) {
		return nil
	}
	for i, q := range x.Params {
		if !args[i].HasSymbolic() || args[i].Kind() != eval.KindInteger {
			continue
		}
		t, err := p.ev.LayoutIn(q.Type, b)
		if err != nil {
			return err
		}
		w, err := p.asWord(args[i])
		if err != nil {
			return err
		}
		p.within(w, t)
	}
	return nil
}

// function executes the body of the function x.
func (p *proc) function(x *sema.Decl, e *sema.Expr, args []eval.Value,
	places []*place,
) (eval.Value, error) {
	f, err := p.enter(x, e, args, places)
	if err != nil {
		return eval.Value{}, err
	}
	f.ret = p.local(nil, eval.Value{})
	if err := p.run(f); err != nil {
		return eval.Value{}, err
	}
	v, _ := p.st.get(slot{f.ret, p.m.objs[f.ret].dom})
	if v.T == nil {
		return v, errors.New("function " + x.Text +
			" ends without a return statement")
	}
	return v, nil
}

// run executes the declarations and statements of the frame on top and
// removes it.
func (p *proc) run(f *frame) error {
	n := len(p.frames) - 1
	defer func() { p.frames = p.frames[:n] }()
	if err := p.declare(f.sub.Region); err != nil {
		return err
	}
	return p.list(f.sub.Seq)
}

// enter pushes the frame of a call of x. A signal parameter is its
// actual, the others are objects.
func (p *proc) enter(x *sema.Decl, e *sema.Expr, args []eval.Value,
	places []*place,
) (*frame, error) {
	if len(p.frames) > maxFrames {
		return nil, errCalls
	}
	body := p.ev.Body(x)
	if body == nil {
		return nil, errors.New("the subprogram " + x.Text +
			", which has no body")
	}
	var in *sema.Instance
	if sema.InstanceOf(x) != nil {
		var err error
		if in, err = p.ev.Instance(x, p.b); err != nil {
			return nil, err
		}
	}
	f := &frame{sub: body, call: e, file: body.File, ret: -1,
		vars: map[*sema.Decl]binding{}}
	f.done = p.flag()
	f.flags = []int{f.done}
	p.frames = append(p.frames, f)
	fail := func(err error) (*frame, error) {
		p.frames = p.frames[:len(p.frames)-1]
		return nil, err
	}
	if in != nil {
		for _, g := range in.Generics {
			f.vars[g.Decl] = binding{obj: p.local(g.Decl, g.Value),
				t: g.Layout}
		}
	}
	for i, q := range body.Params {
		if i >= len(args) {
			break
		}
		t, err := p.ev.LayoutIn(q.Type, p.b)
		if err != nil {
			return fail(err)
		}
		if i < len(places) && places[i] != nil {
			pl := *places[i]
			if t.Constrained() && pl.shape.Kind() == eval.KindArray {
				pl.shape.B = t.Bounds
			}
			f.vars[q] = binding{place: &pl}
			continue
		}
		v := args[i]
		if v.F == symMem {
			f.vars[q] = binding{obj: int(v.I)}
			continue
		}
		if !t.Constrained() && v.Kind() == eval.KindArray {
			t = t.ArraySubtype(v.B...)
		}
		if v, err = p.subtype(v, t); err != nil {
			return fail(errors.New("parameter " + q.Text + ": " +
				err.Error()))
		}
		f.vars[q] = binding{obj: p.local(q, v), t: t}
	}
	return f, nil
}

// procedure executes a procedure call.
func (p *proc) procedure(e *sema.Expr) error {
	if e == nil || e.Decl == nil {
		return errors.New("a call of an unknown procedure")
	}
	e, err := p.ev.Dispatch(e)
	if err != nil {
		return err
	}
	x := e.Decl.Denotes()
	if x.Parent != nil && x.Parent.Kind == sema.RegionProtected {
		return errShared
	}
	if x.Implicit || p.ev.Body(x) == nil {
		return errors.New("the procedure " + x.Text +
			", which only runs in a simulation")
	}
	acts, err := sema.Actuals(e, x)
	if err != nil {
		return err
	}
	args := make([]eval.Value, len(x.Params))
	places := make([]*place, len(x.Params))
	type out struct {
		i  int
		to place
	}
	var outs []out
	for i, q := range x.Params {
		a := acts[i]
		if a == nil || a.Kind == sema.ExprOpen {
			if q.Mode == sema.ModeIn || q.Mode == sema.ModeNone {
				return errors.New("parameter " + q.Text +
					" has no value")
			}
			t, err := p.ev.LayoutIn(q.Type, p.b)
			if err != nil {
				return err
			}
			if args[i], err = eval.Default(p.b, t); err != nil {
				return err
			}
			continue
		}
		switch {
		case q.Class == sema.ClassFile:
			return errors.New("a file")
		case q.Class == sema.ClassSignal:
			pl, err := p.placeOf(a)
			if err != nil {
				return p.located(err, a.Node)
			}
			places[i] = &pl
		case q.Mode == sema.ModeOut || q.Mode == sema.ModeInout ||
			q.Mode == sema.ModeBuffer:
			pl, err := p.placeOf(a)
			if err != nil {
				return p.located(err, a.Node)
			}
			outs = append(outs, out{i, pl})
			if q.Mode != sema.ModeOut {
				if args[i], err = p.loadPlace(pl); err != nil {
					return err
				}
				continue
			}
			t, err := p.ev.LayoutIn(q.Type, p.b)
			if err != nil {
				return err
			}
			if !t.Constrained() && pl.shape.Kind() == eval.KindArray {
				t = t.ArraySubtype(pl.shape.B...)
			}
			if args[i], err = eval.Default(p.b, t); err != nil {
				return err
			}
		default:
			if args[i], err = p.value(a); err != nil {
				return err
			}
		}
	}
	f, err := p.enter(x, e, args, places)
	if err != nil {
		return err
	}
	if err := p.run(f); err != nil {
		return err
	}
	for _, o := range outs {
		v, err := p.load(f.vars[f.sub.Params[o.i]].obj)
		if err != nil {
			return err
		}
		if err := p.store(o.to, v, e.Node); err != nil {
			return err
		}
	}
	return nil
}

// GenericLayout implements sema.GenericDynamic.
func (p *proc) GenericLayout(d *sema.Decl) (*eval.Type, bool) {
	for i := len(p.frames) - 1; i >= 0; i-- {
		if b, ok := p.frames[i].vars[d]; ok {
			return b.t, b.t != nil
		}
	}
	return nil, false
}

// GenericSubprogram implements sema.GenericDynamic.
func (p *proc) GenericSubprogram(d *sema.Decl) (*sema.Decl, bool) {
	for i := len(p.frames) - 1; i >= 0; i-- {
		f := p.frames[i]
		if _, ok := f.vars[d]; !ok {
			continue
		}
		if f.call == nil || f.call.Decl == nil {
			return nil, false
		}
		a := p.ev.InstanceSubprogram(f.call.Decl.Denotes(), d)
		return a, a != nil
	}
	return nil, false
}

// signalOf finds the signal d seen from the instance in.
func (m *lowering) signalOf(in *hier.Instance, d *sema.Decl) (int, bool) {
	for ; in != nil; in = in.Parent() {
		if id, ok := m.sigs[sigKey{in, d}]; ok {
			return id, true
		}
		if in.Kind == hier.KindEntity {
			break
		}
	}
	return 0, false
}

type sigKey struct {
	in *hier.Instance
	d  *sema.Decl
}

func intWidth(n int) int { return rtl.IntWidth(0, int64(max(n-1, 0))) }
