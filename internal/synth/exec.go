package synth

import (
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// This file executes one process symbolically: once, from top to
// bottom, both sides of every decision that depends on a signal. The
// state is what each object holds at the end as a function of the
// signals' values at the start.

// An object is a signal, variable, constant, parameter or flag.
type object struct {
	name   string
	decl   *sema.Decl
	file   *sema.File
	shape  eval.Value // the initial value, with the subtypes
	signal bool
	shared bool // a shared variable, which must be a memory
	given  bool // the declaration gives the initial value
	// local objects start at every run of the process with a value of
	// their own; the others keep it from run to run.
	local bool
	dom   int // where a local object was created
	width int
	net   rtl.NetID // a signal's value, or a variable's last one
	cur   eval.Value
	hold  eval.Value // cached holdAll(shape)
	init  []bit      // cached bits of shape
	mem   *memory
	port  bool
	dir   rtl.Dir
	kept  bool // some process assigns the signal to itself
}

// A slot names a value of an object: the level-sensitive one (dom 0) or
// the one it gets at an edge of clock domain dom.
type slot struct{ obj, dom int }

// A state is a set of assignments on top of another state.
type state struct {
	up     *state
	vals   map[slot]eval.Value
	keys   []slot // in order of first assignment
	writes []memWrite
	checks []check
	// objs is the number of objects when the state was forked: later
	// ones are local to it.
	objs int
	// arm is the branch that the state belongs to, for a message.
	arm arm
}

// An arm is a branch of the control flow: the condition or choice that
// leads to it.
type arm struct {
	at   site
	what string
}

const (
	inBranch = "not assigned in this branch"
	noElse   = "not assigned if no condition holds"
	// elseBranch: an else that has no condition to point at.
	elseBranch = "not assigned if this is false"
	inAlt      = "not assigned for this choice"
	others     = "not assigned for the other values"
	skipped    = "not assigned if this is skipped"
)

// arm names the running branch by node n.
func (p *proc) arm(n cst.Node, what string) {
	p.st.arm = arm{p.here(n), what}
}

// here is node n, or the calling statement if n is in a library.
func (p *proc) here(n cst.Node) site {
	s := site{p.top().file, n}
	if s.file == nil || s.file.Bundled || n.IsZero() {
		if len(p.at) == 0 {
			return site{}
		}
		return p.at[len(p.at)-1]
	}
	return s
}

func (s *state) get(k slot) (eval.Value, bool) {
	for ; s != nil; s = s.up {
		if v, ok := s.vals[k]; ok {
			return v, true
		}
	}
	return eval.Value{}, false
}

func (s *state) set(k slot, v eval.Value) {
	if s.vals == nil {
		s.vals = map[slot]eval.Value{}
	}
	if _, ok := s.vals[k]; !ok {
		s.keys = append(s.keys, k)
	}
	s.vals[k] = v
}

// A frame is a running subprogram, or the process.
type frame struct {
	sub   *sema.Decl
	call  *sema.Expr
	file  *sema.File
	vars  map[*sema.Decl]binding
	ret   int // object of the result, -1 without one
	done  int // flag: the subprogram has returned
	flags []int
	// jumps is set once a flag may be true.
	jumps bool
	loops []loopFrame
}

type loopFrame struct {
	label      *sema.Decl
	next, exit int
}

// A binding is an object, or for a signal parameter its actual.
type binding struct {
	obj   int
	t     *eval.Type
	place *place
}

// proc executes a process or evaluates the expressions of an instance.
type proc struct {
	*values
	m      *lowering
	in     *hier.Instance
	ev     *sema.Evaluator
	b      *eval.Budget
	path   string
	frames []*frame
	st     *state
	dom    int
	at     []site // the statements being executed, innermost last
	// wrote are the first assignments of each object.
	wrote map[slot]write
	// calls are the values of the PSL built-in calls (property.go).
	calls map[*sema.Expr]eval.Value
	// sens are the objects in the sensitivity list, nil if there is none
	// or it says all.
	sens map[int]bool
	// quiet switches assertions off.
	quiet bool
	// open are the branches that leave an object unassigned that a
	// branch next to them assigns, without a clock edge.
	open map[int][]arm
	// under are the conditions on which the operand being evaluated is
	// evaluated at all (eval.Guarded).
	under []bit
	n     int
	nest  int // the forks we are in
}

type write struct {
	seq, last int
	src       site
}

// A site is a place in the source.
type site struct {
	file *sema.File
	node cst.Node
}

// A siteError is an error at a place.
type siteError struct {
	at  site
	err error
}

func (e *siteError) Error() string { return e.err.Error() }
func (e *siteError) Unwrap() error { return e.err }

// at adds the place of node n to err unless it has one.
func (p *proc) located(err error, n cst.Node) error {
	var s *siteError
	if err == nil || errors.As(err, &s) || n.IsZero() {
		return err
	}
	f := p.frames[len(p.frames)-1].file
	if f == nil || f.Bundled {
		return err // the caller's place
	}
	return &siteError{site{f, n}, err}
}

func (m *lowering) newProc(in *hier.Instance, path string,
	file *sema.File,
) *proc {
	m.vs.meta = false
	p := &proc{values: m.vs, m: m, in: in, b: m.d.budget, path: path,
		st: &state{}, wrote: map[slot]write{}, open: map[int][]arm{}}
	p.frames = []*frame{{file: file, ret: -1, done: -1,
		vars: map[*sema.Decl]binding{}}}
	p.ev = in.Evaluator().WithDynamic(p)
	return p
}

func (p *proc) top() *frame { return p.frames[len(p.frames)-1] }

// value evaluates e.
func (p *proc) value(e *sema.Expr) (eval.Value, error) {
	v, err := p.ev.Eval(e, p.b)
	if err != nil {
		return v, p.located(err, e.Node)
	}
	return v, nil
}

// cond evaluates a condition to a bit.
func (p *proc) cond(e *sema.Expr) (bit, error) {
	if e == nil {
		return b1, nil
	}
	v, err := p.value(e)
	if err != nil {
		return b0, err
	}
	b, ok := p.oneBit(v)
	if !ok {
		return b0, p.located(errOperands, e.Node)
	}
	return norm(b), nil
}

// local declares an object with the value v.
func (p *proc) local(d *sema.Decl, v eval.Value) int {
	id := len(p.m.objs)
	o := &object{decl: d, shape: v, local: true, dom: p.dom}
	if d != nil {
		o.name = string(d.Name)
	}
	p.m.objs = append(p.m.objs, o)
	p.st.set(slot{id, p.dom}, v)
	return id
}

// flag declares a flag that is false.
func (p *proc) flag() int {
	return p.local(nil, eval.Bool(false))
}

// load returns the value an expression reads.
func (p *proc) load(id int) (eval.Value, error) {
	o := p.m.objs[id]
	switch {
	case o.mem != nil:
		return eval.Value{T: o.shape.T, B: o.shape.B, F: symMem,
			I: int64(id)}, nil
	case o.signal:
		return p.m.current(o)
	case o.local:
		v, ok := p.st.get(slot{id, o.dom})
		if !ok {
			return v, errors.New(o.name + " is not elaborated")
		}
		return v, nil
	}
	v := o.shape
	if l, ok := p.st.get(slot{id, 0}); ok {
		q, err := p.m.current(o)
		if err != nil {
			return v, err
		}
		if v, err = p.over(l, q); err != nil {
			return v, err
		}
	} else {
		var err error
		if v, err = p.m.current(o); err != nil {
			return v, err
		}
	}
	if p.dom != 0 {
		if c, ok := p.st.get(slot{id, p.dom}); ok {
			return p.over(c, v)
		}
	}
	return v, nil
}

// current returns the value of a net-backed object at the start of the
// process: a signal's, or what a variable kept.
func (m *lowering) current(o *object) (eval.Value, error) {
	if o.cur.T != nil {
		return o.cur, nil
	}
	if o.net == 0 && o.width > 0 {
		o.net = m.g.Net(o.name, o.width)
		m.g.M.Nets[o.net].Srcs = m.declSpan(o)
	}
	if o.width == 0 {
		o.cur = o.shape
		return o.cur, nil
	}
	v, err := m.vs.build(o.shape, netBits(o.net, o.width))
	o.cur = v
	return v, err
}

func (o *object) unassigned() eval.Value {
	if o.hold.T == nil {
		o.hold = holdAll(o.shape)
	}
	return o.hold
}

// pending returns the object's value in the state, unassigned parts
// included.
func (p *proc) pending(id int) (slot, eval.Value, error) {
	o := p.m.objs[id]
	k := slot{id, p.dom}
	if o.local && o.dom != p.dom {
		return k, eval.Value{}, errors.New("an assignment of " + o.name +
			" at a clock edge, which is a variable of a subprogram " +
			"called without one")
	}
	if v, ok := p.st.get(k); ok {
		return k, v, nil
	}
	if o.local {
		return k, eval.Value{}, errors.New(o.name + " is not elaborated")
	}
	return k, o.unassigned(), nil
}

// fork runs f on a state of its own.
func (p *proc) fork(f func() error) (*state, error) {
	if p.nest >= maxNest {
		return nil, errNest
	}
	s := &state{up: p.st, objs: len(p.m.objs)}
	p.st = s
	p.nest++
	err := f()
	p.nest--
	p.st = s.up
	return s, err
}

// join makes the state what ss[i] is if conds[i] holds, and what def is
// (nil: nothing changes) if none does. The conditions exclude each
// other.
func (p *proc) join(conds []bit, ss []*state, def *state) error {
	if len(conds) > 0 && conds[0] == b1 {
		def, conds, ss = ss[0], nil, nil
	}
	all := slices.Clone(ss)
	if def != nil {
		all = append(all, def)
	}
	seen := map[slot]bool{}
	for _, s := range all {
		for _, k := range s.keys {
			if seen[k] || k.obj >= s.objs {
				continue
			}
			seen[k] = true
			old, ok := p.st.get(k)
			if !ok {
				old = p.m.objs[k.obj].unassigned()
			}
			if o := p.m.objs[k.obj]; k.dom == 0 && !o.local &&
				(!ok || p.held(old)) {
				p.leaves(k, all, def == nil)
			}
			pick := func(s *state) eval.Value {
				if s != nil {
					if v, ok := s.vals[k]; ok {
						return v
					}
				}
				return old
			}
			vals := make([]eval.Value, len(ss))
			for i, s := range ss {
				vals[i] = pick(s)
			}
			v, err := p.merge(conds, vals, pick(def))
			if err != nil {
				return err
			}
			p.st.set(k, v)
		}
	}
	none := b1
	for i, s := range ss {
		for _, x := range s.checks {
			x.cond = p.g.and(conds[i], x.cond)
			p.st.checks = append(p.st.checks, x)
		}
		for _, w := range s.writes {
			if w.cond = p.g.and(conds[i], w.cond); w.cond != b0 {
				p.st.writes = append(p.st.writes, w)
			}
		}
		none = p.g.and(none, p.g.not(conds[i]))
	}
	if def != nil {
		for _, x := range def.checks {
			x.cond = p.g.and(none, x.cond)
			p.st.checks = append(p.st.checks, x)
		}
		for _, w := range def.writes {
			if w.cond = p.g.and(none, w.cond); w.cond != b0 {
				p.st.writes = append(p.st.writes, w)
			}
		}
	}
	return nil
}

// leaves records the branches of a join that do not assign k.
func (p *proc) leaves(k slot, all []*state, skip bool) {
	add := func(a arm) {
		if a.at.file != nil && !slices.Contains(p.open[k.obj], a) {
			p.open[k.obj] = append(p.open[k.obj], a)
		}
	}
	for _, s := range all {
		if _, ok := s.vals[k]; !ok {
			add(s.arm)
		}
	}
	if skip && len(p.at) > 0 {
		add(arm{p.at[len(p.at)-1], skipped})
	}
}

// when runs f in the case that c holds.
func (p *proc) when(c bit, f func() error) error {
	if c == b1 {
		return f()
	}
	s, err := p.fork(f)
	if err != nil {
		return err
	}
	return p.join([]bit{c}, []*state{s}, nil)
}

// clocked runs f at the clock edge e.
func (p *proc) clocked(c bit, f func() error) error {
	e := p.g.edgeOf(c)
	if e.kind == edgeBad || e.kind == edgeEvent {
		return errEdgeData
	}
	dom := p.m.domain(e.clk, e.kind == edgeFall)
	if p.dom != 0 {
		if p.dom != dom {
			return errEdges
		}
		return p.when(e.en, f)
	}
	return p.when(e.en, func() error {
		p.dom = dom
		defer func() { p.dom = 0 }()
		return f()
	})
}

var (
	errEdgeData = errors.New("a clock edge that is not the condition " +
		"of an if statement or a wait")
	errFormalConversion = errors.New("a conversion of a port in a " +
		"port map")
	errEdges = errors.New("logic at two different clock edges")
	errElse  = errors.New("logic for the case that there is no clock " +
		"edge")
	errWait = errors.New("a wait statement other than one wait until " +
		"a clock edge at the start of the process")
	errInitial = errors.New("an initial value that reads a signal: " +
		"a process computes it only once, at the start")
	errLoop = errors.New("a loop whose number of iterations depends " +
		"on a signal")
)

// stopped is the condition that the statements after a jump do not run.
func (p *proc) stopped() bit {
	f := p.top()
	if !f.jumps {
		return b0
	}
	s := b0
	for _, id := range f.flags {
		v, _ := p.st.get(slot{id, p.m.objs[id].dom})
		b, _ := p.oneBit(v)
		s = p.g.or(s, b)
	}
	return s
}

// unlessStopped runs f if no jump skips it.
func (p *proc) unlessStopped(f func() error) error {
	s := p.stopped()
	switch s {
	case b1:
		return nil
	case b0:
		return f()
	}
	return p.when(p.g.not(s), func() error {
		for _, id := range p.top().flags {
			p.st.set(slot{id, p.m.objs[id].dom}, eval.Bool(false))
		}
		return f()
	})
}

func (p *proc) raise(id int) error {
	k, _, err := p.pending(id)
	if err != nil {
		return errors.New("a jump out of the logic of a clock edge")
	}
	p.st.set(k, eval.Bool(true))
	p.top().jumps = true
	return nil
}

// list executes statements.
func (p *proc) list(ss []*sema.SeqStmt) error {
	for i, s := range ss {
		if err := p.stmt(s); err != nil {
			err = p.located(err, s.Node)
			if len(p.frames) > 1 || p.m.fatal(err) {
				return err
			}
			// The rest of the process may have more to say.
			p.m.report(err, site{p.top().file, s.Node})
		}
		if !p.top().jumps || i == len(ss)-1 {
			continue
		}
		if st := p.stopped(); st != b0 {
			return p.unlessStopped(func() error {
				return p.list(ss[i+1:])
			})
		}
	}
	return nil
}

// enterStmt makes s the origin of the logic built from here on.
func (p *proc) enterStmt(n cst.Node) func() {
	f := p.top().file
	if f == nil || f.Bundled || n.IsZero() {
		return func() {}
	}
	p.at = append(p.at, site{f, n})
	old := p.g.Srcs
	p.g.Srcs = []rtl.Span{p.m.d.span(f, n.Span())}
	return func() {
		p.at = p.at[:len(p.at)-1]
		p.g.Srcs = old
	}
}

func (p *proc) stmt(s *sema.SeqStmt) error {
	if err := p.b.Step(1); err != nil {
		return err
	}
	if len(p.g.M.Cells) > maxCells {
		return errCells
	}
	switch s.Kind {
	case sema.SeqIf, sema.SeqCase, sema.SeqLoop, sema.SeqBlock:
	default:
		defer p.enterStmt(s.Node)()
	}
	p.n++
	switch s.Kind {
	case sema.SeqNull:
		return nil
	case sema.SeqAssert, sema.SeqReport:
		p.assertion(s)
		return nil
	case sema.SeqVarAssign:
		v, err := p.valueFor(s.Value, s.Target)
		if err != nil {
			return err
		}
		return p.assign(s.Target, v, false)
	case sema.SeqCondVarAssign:
		cs, vs := branchesOf(s.Branches)
		return p.conditional(cs, func(i int) error {
			return p.assignIf(s.Target, vs[i], false)
		})
	case sema.SeqSelVarAssign:
		return p.selected(s.Selector, altChoices(s.Alts), s.Matching,
			func(i int) error {
				return p.assignIf(s.Target, s.Alts[i].Value, false)
			})
	case sema.SeqSignal:
		return p.signalStmt(s.Node, s.Target)
	case sema.SeqWait:
		return errWait
	case sema.SeqCall:
		return p.procedure(s.Call)
	case sema.SeqIf:
		cs, _ := branchesOf(s.Branches)
		if idle(s.Else) && !(p.m.d.o.Properties && asserts(s.Else)) {
			return p.conditional(cs, func(i int) error {
				return p.list(s.Branches[i].Body)
			})
		}
		if idle(s.Else) {
			return p.chain(append(cs, nil), 0, func(i int) error {
				if i == len(s.Branches) {
					p.arm(cs[0].Node, noElse)
					return p.list(s.Else)
				}
				return p.list(s.Branches[i].Body)
			}, func() {
				for _, x := range s.Else {
					p.elsewhere(x)
				}
			})
		}
		return p.conditional(append(cs, nil), func(i int) error {
			if i == len(s.Branches) {
				return p.list(s.Else)
			}
			return p.list(s.Branches[i].Body)
		})
	case sema.SeqCase:
		return p.selected(s.Selector, altChoices(s.Alts), s.Matching,
			func(i int) error { return p.list(s.Alts[i].Body) })
	case sema.SeqLoop:
		return p.loop(s)
	case sema.SeqNext, sema.SeqExit:
		c, err := p.cond(s.Cond)
		if err != nil || c == b0 {
			return err
		}
		if c.isEdge() {
			return errEdgeData
		}
		return p.when(c, func() error {
			return p.jump(s.Loop, s.Kind == sema.SeqExit)
		})
	case sema.SeqReturn:
		return p.ret(s.Value)
	case sema.SeqCondReturn:
		cs, vs := branchesOf(s.Branches)
		return p.conditional(cs, func(i int) error {
			if s.Branches[i].Unaffected {
				return nil
			}
			return p.ret(vs[i])
		})
	case sema.SeqBlock:
		if err := p.declare(s.Region); err != nil {
			return err
		}
		return p.list(s.Body)
	}
	return errors.New("this statement")
}

// idle reports whether the statements do nothing.
func idle(ss []*sema.SeqStmt) bool {
	for _, s := range ss {
		switch s.Kind {
		case sema.SeqNull, sema.SeqAssert, sema.SeqReport:
		default:
			return false
		}
	}
	return true
}

// asserts reports whether one of ss, which are idle, says something.
func asserts(ss []*sema.SeqStmt) bool {
	return slices.ContainsFunc(ss, func(s *sema.SeqStmt) bool {
		return s.Kind != sema.SeqNull
	})
}

func branchesOf(bs []sema.SeqBranch) (cs, vs []*sema.Expr) {
	for _, b := range bs {
		cs, vs = append(cs, b.Cond), append(vs, b.Value)
	}
	return cs, vs
}

type choices struct {
	list   []*sema.Expr
	others bool
}

func altChoices(as []sema.SeqAlt) []choices {
	out := make([]choices, len(as))
	for i, a := range as {
		out[i] = choices{a.Choices, a.Others}
	}
	return out
}

// conditional runs body(i) for the first of cs that holds (nil: true).
func (p *proc) conditional(cs []*sema.Expr, body func(int) error) error {
	return p.chain(cs, 0, body, nil)
}

// chain is conditional from i on. If last is not nil, the last of cs is
// an else with nothing but assertions: after a clock edge it is no
// error, and last is called in its place.
func (p *proc) chain(cs []*sema.Expr, i int, body func(int) error,
	last func(),
) error {
	if i >= len(cs) {
		if i > 0 && cs[0] != nil {
			p.arm(cs[0].Node, noElse)
		}
		return nil
	}
	if cs[i] != nil {
		defer p.enterStmt(cs[i].Node)()
	}
	c, err := p.cond(cs[i])
	if err != nil {
		return err
	}
	switch {
	case c == b1:
		return body(i)
	case c == b0:
		return p.chain(cs, i+1, body, last)
	case c.isEdge():
		if last != nil && i+2 == len(cs) {
			last()
		} else if i+1 < len(cs) {
			n := cst.Node{}
			if cs[i] != nil {
				n = cs[i].Node
			}
			return p.located(errElse, n)
		}
		return p.clocked(c, func() error { return body(i) })
	}
	a, err := p.fork(func() error {
		if cs[i] != nil {
			p.arm(cs[i].Node, inBranch)
		}
		return body(i)
	})
	if err != nil {
		return err
	}
	b, err := p.fork(func() error {
		if cs[i] != nil {
			p.arm(cs[i].Node, elseBranch)
		}
		return p.chain(cs, i+1, body, last)
	})
	if err != nil {
		return err
	}
	return p.join([]bit{c}, []*state{a}, b)
}

// selected runs the alternative that the selector's value picks.
func (p *proc) selected(sel *sema.Expr, alts []choices, matching bool,
	body func(int) error,
) error {
	defer p.enterStmt(sel.Node)()
	v, err := p.value(sel)
	if err != nil {
		return err
	}
	if !v.HasSymbolic() {
		for i, a := range alts {
			if a.others {
				return body(i)
			}
			for _, c := range a.list {
				hit, err := p.ev.ChoiceHit(c, v, matching, p.b)
				if err != nil {
					return p.located(err, c.Node)
				}
				if hit {
					return body(i)
				}
			}
		}
		return errors.New("no choice covers the selector value")
	}
	conds := make([]bit, len(alts))
	covered := newCover(p, v)
	for i, a := range alts {
		if a.others {
			continue
		}
		for _, c := range a.list {
			b, err := p.choice(c, v, matching, covered)
			if err != nil {
				return p.located(err, c.Node)
			}
			conds[i] = p.g.or(conds[i], b)
		}
	}
	if p.g.bad {
		return errEdgeData
	}
	var cs []bit
	var ss []*state
	def := -1
	for i, a := range alts {
		if a.others && !covered.all() {
			def = i
		}
	}
	for i := range alts {
		if i != def && conds[i] != b0 {
			if def < 0 && !slices.ContainsFunc(conds[i+1:],
				func(b bit) bool { return b != b0 }) {
				def = i // every value has a choice: the last is left
			}
		}
	}
	var last *state
	for i := range alts {
		if i != def && conds[i] == b0 {
			continue
		}
		s, err := p.fork(func() error {
			if cs := alts[i].list; len(cs) > 0 {
				p.arm(cs[0].Node, inAlt)
			} else {
				p.arm(sel.Node, others)
			}
			return body(i)
		})
		if err != nil {
			return err
		}
		if i == def {
			last = s
			continue
		}
		cs, ss = append(cs, conds[i]), append(ss, s)
	}
	return p.join(cs, ss, last)
}

// choice is the condition that the choice c covers v.
func (p *proc) choice(c *sema.Expr, v eval.Value, matching bool,
	cov *cover,
) (bit, error) {
	var r eval.Range
	var err error
	switch c.Kind {
	case sema.ExprRange:
		r, err = p.ev.EvalRange(c.Range, p.b)
	case sema.ExprTypeMark:
		var t *eval.Type
		if t, err = p.ev.LayoutIn(c.Type, p.b); err == nil {
			r = t.Range
		}
	default:
		w, err := p.value(c)
		if err != nil {
			return b0, err
		}
		if matching {
			cov.wild = true
			return p.match(v, w, false)
		}
		cov.add(w)
		return p.eq(v, w)
	}
	if err != nil || r.Null() {
		return b0, err
	}
	if r.Sym != 0 {
		return b0, errBounds
	}
	w, err := p.asWord(v)
	if err != nil {
		return b0, err
	}
	cov.addRange(r)
	return p.g.and(p.lessWord(number(r.Low()), w, true),
		p.lessWord(w, number(r.High()), true)), nil
}

// cover counts the hardware values of a selector that have a choice.
type cover struct {
	p     *proc
	total uint64 // 0: too many
	seen  uint64
	wild  bool
	// lo and hi bound a number: a choice outside counts for nothing.
	lo, hi int64
}

func newCover(p *proc, v eval.Value) *cover {
	c := &cover{p: p, lo: math.MinInt64, hi: math.MaxInt64}
	if composite(v) {
		if w, err := widthOf(v); err == nil && w < 32 {
			c.total = 1 << w
		}
		return c
	}
	if k := v.Kind(); k == eval.KindEnum && !isStd(v.T) {
		c.total = uint64(len(v.T.BaseType().Literals))
	} else if w, err := p.asWord(v); err == nil {
		c.total, c.lo, c.hi = uint64(w.hi-w.lo)+1, w.lo, w.hi
	}
	return c
}

func (c *cover) add(w eval.Value) {
	var known func(v eval.Value) bool
	known = func(v eval.Value) bool {
		if composite(v) {
			for _, e := range v.E {
				if !known(e) {
					return false
				}
			}
			return true
		}
		b, ok := c.p.oneBit(v)
		return !ok || b.known()
	}
	if known(w) && (composite(w) || w.I >= c.lo && w.I <= c.hi) {
		c.seen++
	}
}

func (c *cover) addRange(r eval.Range) {
	if lo, hi := max(r.Low(), c.lo), min(r.High(), c.hi); lo <= hi {
		c.seen += uint64(hi-lo) + 1
	}
}

// all reports whether every value has a choice, so others stands for
// metavalues only.
func (c *cover) all() bool {
	return !c.wild && c.total != 0 && c.seen >= c.total
}

func (p *proc) loop(s *sema.SeqStmt) error {
	f := p.top()
	l := loopFrame{label: s.Label, next: p.flag(), exit: p.flag()}
	f.loops = append(f.loops, l)
	nf := len(f.flags)
	f.flags = append(f.flags, l.next, l.exit)
	defer func() {
		f.loops = f.loops[:len(f.loops)-1]
		f.flags = f.flags[:nf]
	}()
	if s.Param == nil {
		return p.iterate(s, l, func(i int64) (bool, error) {
			c, err := p.cond(s.Cond)
			if err == nil && !c.known() || p.stopped() != b0 {
				err = errLoop
			}
			return c == b1, err
		})
	}
	r, err := p.ev.EvalRange(s.Range, p.b)
	if err != nil {
		return p.located(err, s.Range.Node)
	}
	t, err := p.ev.LayoutIn(s.Param.Type, p.b)
	if err != nil {
		return err
	}
	if r.Sym != 0 {
		t = t.BaseType()
	}
	return p.iterate(s, l, func(i int64) (bool, error) {
		if i >= r.Len() {
			return false, nil
		}
		v, err := p.Bound(t, r, r.At(i))
		if err != nil {
			return false, p.located(err, s.Range.Node)
		}
		f.vars[s.Param] = binding{obj: p.local(s.Param, v), t: t}
		return true, nil
	})
}

func (p *proc) iterate(s *sema.SeqStmt, l loopFrame,
	more func(int64) (bool, error),
) error {
	var from func(i int64) error
	from = func(i int64) error {
		for ; ; i++ {
			if err := p.b.Step(1); err != nil {
				return err
			}
			ok, err := more(i)
			if err != nil || !ok {
				return err
			}
			if err := p.list(s.Body); err != nil {
				return err
			}
			if !p.top().jumps {
				continue
			}
			p.st.set(slot{l.next, p.m.objs[l.next].dom}, eval.Bool(false))
			if st := p.stopped(); st != b0 {
				if s.Param == nil && st != b1 {
					return errLoop
				}
				return p.unlessStopped(func() error {
					return from(i + 1)
				})
			}
		}
	}
	return from(0)
}

func (p *proc) jump(label *sema.Decl, exit bool) error {
	f := p.top()
	for i := len(f.loops) - 1; i >= 0; i-- {
		l := f.loops[i]
		if label != nil && l.label != label {
			// Leaving an inner loop for good.
			if err := p.raise(l.exit); err != nil {
				return err
			}
			continue
		}
		if exit {
			return p.raise(l.exit)
		}
		return p.raise(l.next)
	}
	return errors.New("next or exit outside its loop")
}

func (p *proc) ret(e *sema.Expr) error {
	f := p.top()
	if f.done < 0 {
		return errors.New("return outside a subprogram")
	}
	if e != nil && f.ret >= 0 {
		v, err := p.value(e)
		if err != nil {
			return err
		}
		t, err := p.ev.LayoutIn(f.sub.Type, p.b)
		if err != nil {
			return err
		}
		if v, err = p.subtype(v, t); err != nil {
			return err
		}
		k, _, err := p.pending(f.ret)
		if err != nil {
			return err
		}
		p.st.set(k, v)
	}
	return p.raise(f.done)
}

// subtype checks v against t and gives it t's bounds.
func (p *proc) subtype(v eval.Value, t *eval.Type) (eval.Value, error) {
	if v.F == symMem {
		return v, nil
	}
	v, err := eval.Check(v, t)
	if err == nil && !composite(v) {
		v = p.clipTo(v, t)
	}
	return v, err
}

// clipTo gives a number the subtype t.
func (p *proc) clipTo(v eval.Value, t *eval.Type) eval.Value {
	if k, id := v.Symbolic(); k == symWord && t != nil &&
		v.Kind() == eval.KindInteger {
		w := p.words[id]
		if c := p.within(w, t); c.lo != w.lo || c.hi != w.hi {
			c.bits = extend(c.bits, rtl.IntWidth(c.lo, c.hi), w.signed())
			return p.word(t, c)
		}
	}
	p.inEnum(v, t)
	v.T = t
	return v
}

// declare elaborates the variables and constants of r.
func (p *proc) declare(r *sema.Region) error {
	if r == nil {
		return nil
	}
	f := p.top()
	for _, d := range r.Decls {
		if err := p.b.Step(1); err != nil {
			return err
		}
		switch d.Kind {
		case sema.DeclVariable, sema.DeclConstant:
		case sema.DeclFile:
			return p.located(errors.New("a file"), d.Node)
		default:
			continue
		}
		t, v, err := p.object(d)
		if err != nil {
			return p.located(fmt.Errorf("%s: %w", d.Text, err), d.Node)
		}
		if len(p.frames) == 1 && v.HasSymbolic() {
			return p.located(errInitial, d.Node)
		}
		if len(p.frames) == 1 && d.Kind == sema.DeclVariable {
			id, err := p.m.variable(p, d, v)
			if err != nil {
				return p.located(err, d.Node)
			}
			f.vars[d] = binding{obj: id, t: t}
			continue
		}
		f.vars[d] = binding{obj: p.local(d, v), t: t}
	}
	return nil
}

func (p *proc) object(d *sema.Decl) (*eval.Type, eval.Value, error) {
	t, err := p.ev.LayoutIn(d.Type, p.b)
	if err != nil {
		return nil, eval.Value{}, err
	}
	if d.Value == nil {
		v, err := eval.Default(p.b, t)
		if err == nil && d.Kind == sema.DeclVariable {
			_, err = widthOf(v)
		}
		return t, v, err
	}
	v, err := p.value(d.Value)
	if err != nil {
		return nil, v, err
	}
	t = eval.InferSubtype(t, v)
	v, err = p.subtype(v, t)
	return t, v, err
}

// valueFor evaluates e for an assignment to target, whose bounds an
// aggregate with others may need.
func (p *proc) valueFor(e, target *sema.Expr) (eval.Value, error) {
	var t *eval.Type
	if e.Kind == sema.ExprAggregate && target != nil {
		if pl, err := p.placeOf(target); err == nil && pl.shape.T != nil &&
			pl.shape.Kind() == eval.KindArray {
			if t = pl.shape.T; !t.Constrained() {
				t = t.ArraySubtype(pl.shape.B...)
			}
		}
	}
	v, err := p.ev.EvalAs(e, t, p.b)
	return v, p.located(err, e.Node)
}

func (p *proc) assignIf(target, e *sema.Expr, signal bool) error {
	if e == nil {
		return nil // unaffected
	}
	v, err := p.valueFor(e, target)
	if err != nil {
		return err
	}
	return p.assign(target, v, signal)
}

func (p *proc) signalStmt(n cst.Node, target *sema.Expr) error {
	s, err := p.m.d.stmts.Signal(p.top().file, n, target)
	if err != nil {
		return err
	}
	if s.Force {
		return errors.New("force and release")
	}
	delayed := false
	for _, v := range s.Values {
		delayed = delayed || v.Delayed
		switch {
		case v.Elements > 1:
			return errors.New("a waveform of several elements")
		case v.Null:
			return errors.New("a guarded signal's null transaction")
		}
	}
	if delayed {
		p.m.d.report(diag.New(diag.SynthDelayIgnored),
			site{p.top().file, n})
	}
	if s.Selector != nil {
		cs := make([]choices, len(s.Values))
		for i, v := range s.Values {
			cs[i] = choices{v.Choices, v.Others}
		}
		return p.selected(s.Selector, cs, s.Matching, func(i int) error {
			return p.assignIf(s.Target, s.Values[i].Value, true)
		})
	}
	cs := make([]*sema.Expr, len(s.Values))
	for i, v := range s.Values {
		cs[i] = v.Cond
	}
	return p.conditional(cs, func(i int) error {
		return p.assignIf(s.Target, s.Values[i].Value, true)
	})
}
