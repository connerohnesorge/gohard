package synth

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/elab/psl"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// This file lowers assertions and PSL directives (Options.Properties,
// #85). An assertion that a process executes at a clock edge gets a
// register that is 0 after an edge at which it failed; the property is
// that the register is 1. An assertion outside a clock edge is a
// property of the settled values. A PSL directive becomes the automaton
// of psl.Compile with one register for each state.
//
// An assertion with the severity note or warning is no property, as it
// fails no simulation. What cannot be lowered leaves a note
// (rtl.NoteUnchecked) and never an error, and so does what a model
// without U, X and Z cannot answer.

var errMeta = errors.New("it asks whether a signal is U, X, Z, W or -, " +
	"and a model of the hardware has only 0 and 1")

// A check is an assertion statement that runs if cond holds, and fails
// unless ok.
type check struct {
	cond, ok bit
	dom      int
	src      site
	name     string
	message  string
	severity trace.Severity
	// code and args are of a finding that the check decides (checks.go),
	// not of an assertion.
	code diag.Code
	args string
}

// unchecked notes that the property at a place is not in the design.
func (m *lowering) unchecked(name string, err error, at site) {
	if s, ok := errors.AsType[*siteError](err); ok {
		err = s.err
	}
	reason := err.Error()
	if what, ok := sema.UnsupportedWhat(err); ok {
		reason = what
	}
	n := rtl.Note{Kind: rtl.NoteUnchecked, Subject: name}
	n.Srcs = m.srcs(at)
	n.SetAttr(rtl.AttrSafety, reason)
	m.g.M.Notes = append(m.g.M.Notes, n)
}

// severe returns the severity of an assertion or report statement, and
// whether it is a property.
func (p *proc) severe(s *sema.SeqStmt) (trace.Severity, bool) {
	f := p.top()
	if !p.m.d.o.Properties || p.quiet || f.file == nil ||
		f.file.Bundled {
		return trace.Note, false
	}
	sev := trace.Note
	if s.Kind == sema.SeqAssert {
		sev = trace.Error
	}
	if s.Severity != nil {
		v, err := p.value(s.Severity)
		sev = trace.Error
		if err == nil && !v.HasSymbolic() {
			sev = trace.Severity(v.I + 1)
		}
	}
	return sev, sev >= trace.Error
}

// nameOf is the name of the property of an assertion.
func (p *proc) nameOf(s *sema.SeqStmt) string {
	if p.path != "" && s.Label != nil {
		return p.path + "." + string(s.Label.Name)
	}
	return p.path
}

// elsewhere notes that the idle statement s runs when there is no clock
// edge.
func (p *proc) elsewhere(s *sema.SeqStmt) {
	if s.Kind == sema.SeqNull {
		return
	}
	if _, ok := p.severe(s); ok {
		p.m.unchecked(p.nameOf(s), errElse, site{p.top().file, s.Node})
	}
}

// assertion executes an assertion or report statement.
func (p *proc) assertion(s *sema.SeqStmt) {
	sev, ok := p.severe(s)
	if !ok {
		return
	}
	c := check{cond: b1, ok: b0, dom: p.dom, severity: sev,
		src: site{p.top().file, s.Node}, name: p.path}
	if len(p.at) > 0 {
		c.name = p.nameOf(s)
	}
	if s.Kind == sema.SeqAssert {
		ok, err := p.cond(s.Cond)
		if err == nil {
			err = p.observable(ok)
		}
		if err != nil {
			p.m.unchecked(c.name, err, c.src)
			return
		}
		c.ok = ok
	} else if p.values.meta {
		p.m.unchecked(c.name, errMeta, c.src)
		return
	}
	for _, f := range p.frames {
		if f.ret >= 0 && c.ok != b1 {
			// Both sides of a short-circuit operator run here.
			p.m.unchecked(c.name, errors.New("it is in a function"),
				c.src)
			return
		}
	}
	c.message = p.text(s.Report)
	p.st.checks = append(p.st.checks, c)
}

// observable returns why a condition that evaluated to b, and what the
// process did before, is nothing that hardware can tell.
func (p *proc) observable(b bit) error {
	switch {
	case b.isEdge() || p.g.bad:
		p.g.bad = false
		return errEdgeData
	case p.values.meta:
		return errMeta
	}
	return nil
}

// text returns a report text that is a constant.
func (p *proc) text(e *sema.Expr) string {
	if e == nil {
		return ""
	}
	bad, meta, quiet := p.g.bad, p.values.meta, p.quiet
	defer func() {
		p.g.bad, p.values.meta, p.quiet = bad, meta, quiet
	}()
	p.quiet = true
	v, err := p.value(e)
	if err != nil || v.HasSymbolic() || v.Kind() != eval.KindArray {
		return ""
	}
	b := make([]byte, len(v.E))
	for i, x := range v.E {
		b[i] = byte(x.I)
	}
	return string(b)
}

// passive lowers a process that only has assertions. One that is no
// hardware is no error: it is no hardware without them either.
func (m *lowering) passive(ep *elab.Proc, p *proc) {
	if len(ep.Stmt.Seq) == 0 || onlyNull(ep.Stmt.Seq) {
		return
	}
	at := site{ep.File, ep.Stmt.Node}
	err := p.declare(ep.Stmt.Region)
	if err == nil {
		err = p.body(ep, ep.Stmt.Seq)
	}
	if err != nil {
		m.unchecked(p.path, err, at)
		return
	}
	m.finishChecks(ep, p)
}

func onlyNull(ss []*sema.SeqStmt) bool {
	return !slices.ContainsFunc(ss, func(s *sema.SeqStmt) bool {
		return s.Kind != sema.SeqNull
	})
}

// finishChecks makes the properties of the assertions that the process
// executed. A statement that ran several times, in a loop or in a
// procedure, is one property. ep is nil for a port map.
func (m *lowering) finishChecks(ep *elab.Proc, p *proc) {
	if len(p.st.checks) == 0 {
		return
	}
	if ep != nil {
		p.sensitivity(ep)
	}
	type key struct {
		s    site
		dom  int
		code diag.Code
		args string
	}
	var order []key
	first, fails := map[key]check{}, map[key]bit{}
	for _, c := range p.st.checks {
		k := key{c.src, c.dom, c.code, c.args}
		if _, ok := first[k]; !ok {
			order = append(order, k)
			first[k] = c
		}
		fails[k] = p.g.or(fails[k], p.g.and(c.cond, p.g.not(c.ok)))
	}
	for _, k := range order {
		c, fail := first[k], fails[k]
		if c.code != "" && (fail == b0 || fail.isEdge()) {
			continue
		}
		if fail.isEdge() || p.g.bad {
			p.g.bad = false
			p.m.unchecked(c.name, errEdgeData, c.src)
			continue
		}
		if k.dom == 0 && c.code == "" && !p.resumes(fail) {
			p.m.unchecked(c.name, errors.New("the process does not "+
				"run whenever a signal that matters changes"), c.src)
			continue
		}
		old := p.g.Srcs
		p.g.Srcs = p.m.srcs(c.src)
		name, ok := c.name+"$assert", p.g.not(fail)
		if c.code != "" {
			_, kind, _ := strings.Cut(string(c.code), "/")
			name = c.name + "$" + kind + "$assert"
		}
		if k.dom != 0 {
			d := p.m.domains[k.dom-1]
			ok = p.watch(name+"$ok", b1, ok,
				edge{kind: edgeKindOf(d.neg), clk: d.clk, en: b1})
		}
		x := p.m.property(rtl.Assert, name, ok)
		if c.code != "" {
			decides(x, c.code, strings.Split(c.args, rtl.ArgSep), c.name)
			p.g.Srcs = old
			continue
		}
		x.SetAttr(rtl.AttrMessage, c.message)
		x.SetAttr(rtl.AttrSeverity, c.severity.String())
		p.g.Srcs = old
	}
}

// sensitivity finds the sensitivity list of the process.
func (p *proc) sensitivity(ep *elab.Proc) {
	es, listed, err := p.m.d.stmts.Sensitivity(ep)
	if !listed {
		return
	}
	p.sens = map[int]bool{}
	if err != nil {
		return
	}
	for _, e := range es {
		pl, err := p.placeOf(e)
		if err == nil && len(pl.path) == 0 {
			p.sens[pl.obj] = true
		}
	}
}

// resumes reports whether every signal that x depends on is in the
// sensitivity list, so that the process sees x whenever it changes.
func (p *proc) resumes(x bit) bool {
	if p.sens == nil {
		return true
	}
	object := map[rtl.NetID]int{}
	for i, o := range p.m.objs {
		if o.net != 0 {
			object[o.net] = i
		}
	}
	driver := map[rtl.NetID]*rtl.Cell{}
	mod := p.g.M
	for i := 1; i < len(mod.Cells); i++ {
		if c := &mod.Cells[i]; c.Y != 0 {
			driver[c.Y] = c
		}
	}
	seen := map[rtl.NetID]bool{}
	var work []rtl.NetID
	add := func(s rtl.Sig) {
		for _, c := range s {
			if c.Net != 0 && !seen[c.Net] {
				seen[c.Net] = true
				work = append(work, c.Net)
			}
		}
	}
	add(p.g.sig([]bit{x}))
	for len(work) > 0 {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		if i, ok := object[n]; ok {
			if !p.sens[i] {
				return false
			}
			continue
		}
		c := driver[n]
		if c == nil || !c.Kind.Comb() {
			return false
		}
		c.Inputs(func(_ string, s *rtl.Sig) { add(*s) })
	}
	return true
}

func edgeKindOf(neg bool) edgeKind {
	if neg {
		return edgeFall
	}
	return edgeRise
}

func (m *lowering) property(k rtl.Kind, name string, a bit) *rtl.Cell {
	return m.g.M.Cell(m.g.Property(k, name, m.g.sig([]bit{a}),
		rtl.C("1")))
}

// watch adds a register of a monitor that starts at init and returns
// its output.
func (p *proc) watch(name string, init, next bit, e edge) bit {
	n := p.g.Net(name, 1)
	p.g.M.Net(n).SetAttr(rtl.AttrMonitor, "1")
	p.watchReg(n, init, next, e)
	return netBit(n, 0)
}

func (p *proc) watchReg(n rtl.NetID, init, next bit, e edge) {
	p.register(n, constOf([]bit{init}), []bit{next}, e)
}

// register drives n with a register that starts at init, or at any
// value if that is not all 0 and 1. A reset that is never active makes
// init count: a declared value need not be what hardware has.
func (p *proc) register(n rtl.NetID, init rtl.Const, next []bit,
	e edge,
) {
	r := rtl.Reg{Clock: p.g.sig([]bit{e.clk}),
		ClockNeg: e.kind == edgeFall, D: p.g.sig(next)}
	if init != "" && init.Defined() {
		r.Init, r.InitFrom = init, rtl.InitReset
		r.Reset, r.Rst, r.Value = rtl.ResetSync, rtl.C("0"), init
		p.g.M.Net(n).SetAttr(rtl.AttrExact, "1")
	}
	if e.en != b1 {
		r.En = p.g.sig([]bit{e.en})
	}
	p.g.Dff(n, r)
}

// directive lowers a PSL directive.
func (m *lowering) directive(ep *elab.Proc, p *proc) {
	at := site{ep.File, ep.Stmt.Node}
	d, err := psl.Compile(m.d.d, ep)
	if err == nil {
		defer p.enterStmt(ep.Stmt.Node)()
		err = p.psl(d)
	}
	p.values.meta, p.g.bad = false, false
	if err != nil {
		if d != nil && d.Kind != psl.Assert && d.Kind != psl.Cover {
			err = errors.New("an assumption without which other " +
				"properties may fail: " + err.Error())
		}
		m.unchecked(p.path, err, at)
	}
}

func (p *proc) psl(d *psl.Directive) error {
	if d.Severity < trace.Error && d.Kind == psl.Assert {
		return errors.New("its severity is " + d.Severity.String())
	}
	c, err := p.cond(d.Clock)
	if err != nil {
		return err
	}
	if !c.isEdge() || p.values.meta {
		return errors.New("a clock that is not the edge of a signal")
	}
	e := p.g.edgeOf(c)
	if e.kind != edgeRise && e.kind != edgeFall || e.en.isEdge() {
		return errors.New("a clock that is not the edge of a signal")
	}
	if err := p.samples(d, e); err != nil {
		return err
	}
	letter := make([]bit, len(d.Bools))
	for i, x := range d.Bools {
		if letter[i], err = p.cond(x); err != nil {
			return err
		}
		if err := p.observable(letter[i]); err != nil {
			return err
		}
	}
	p.automaton(d, letter, e, "")
	if d.Antecedent != nil && p.m.d.o.Antecedents {
		p.automaton(&psl.Directive{Kind: psl.Cover,
			Monitor: d.Antecedent}, letter, e, rtl.AntecedentSuffix)
	}
	return nil
}

// samples works out the built-in calls of a directive.
func (p *proc) samples(d *psl.Directive, e edge) error {
	p.calls = map[*sema.Expr]eval.Value{}
	for i, b := range d.Builtins {
		v, err := p.value(b.Arg)
		if err != nil {
			return err
		}
		if err := p.observable(b0); err != nil {
			return err
		}
		if b.Depth > 0 && nested(d, b) {
			return errors.New("a built-in function of the earlier " +
				"values of another one")
		}
		now, err := p.flat(v, v)
		if err != nil {
			return err
		}
		if len(now) > maxBits/max(b.Depth, 1) {
			return errWide
		}
		first, err := psl.Default(v)
		if err != nil {
			return err
		}
		initial, err := p.flat(first, v)
		if err != nil {
			return err
		}
		old := now
		for k := range b.Depth {
			if len(now) == 0 {
				break
			}
			n := p.g.Net(p.path+"$"+b.Name+strconv.Itoa(i+1),
				len(now))
			if k == 0 {
				p.g.M.Net(n).SetAttr(rtl.AttrSample, "1")
				p.register(n, "", old, e)
			} else {
				p.register(n, constOf(initial), old, e)
			}
			old = netBits(n, len(now))
		}
		var out bit
		switch b.Name {
		case "prev":
			if p.calls[b.Call], err = p.build(v, old); err != nil {
				return err
			}
			continue
		case "stable":
			out = p.g.eq(now, old)
		case "rose", "fell":
			x, err := p.truth(v)
			if err != nil {
				return err
			}
			w, err := p.build(v, old)
			if err != nil {
				return err
			}
			y, err := p.truth(w)
			if err != nil {
				return err
			}
			if b.Name == "fell" {
				x, y = y, x
			}
			out = p.g.and(x, p.g.not(y))
		case "onehot", "onehot0":
			one, two := b0, b0
			es := []eval.Value{v}
			if v.Kind() == eval.KindArray {
				es = v.E
			}
			for _, x := range es {
				b, err := p.truth(x)
				if err != nil {
					return err
				}
				two = p.g.or(two, p.g.and(one, b))
				one = p.g.or(one, b)
			}
			out = p.g.not(two)
			if b.Name == "onehot" {
				out = p.g.and(one, out)
			}
		default:
			return errMeta
		}
		p.calls[b.Call] = p.leaf(eval.Bool(false).T, []bit{out})
	}
	return nil
}

// nested reports whether the argument of b calls a function that has
// earlier samples too.
func nested(d *psl.Directive, b psl.Builtin) bool {
	arg := b.Arg.Node.Span()
	return slices.ContainsFunc(d.Builtins, func(x psl.Builtin) bool {
		s := x.Call.Node.Span()
		return x.Depth > 0 && s.Start >= arg.Start && s.End <= arg.End
	})
}

// truth reads a boolean, bit or std_ulogic.
func (p *proc) truth(v eval.Value) (bit, error) {
	b, ok := p.oneBit(v)
	if !ok || b.isEdge() {
		return b0, errOperands
	}
	return norm(b), nil
}

// automaton builds the registers and the property of a directive. The
// name of the property ends with extra.
func (p *proc) automaton(d *psl.Directive, letter []bit, e edge,
	extra string,
) {
	g, m := p.g, d.Monitor
	kind, suffix := rtl.Assert, "$assert"
	switch d.Kind {
	case psl.Assume:
		kind, suffix = rtl.Assume, "$assume"
	case psl.Restrict:
		kind, suffix = rtl.Assume, "$restrict"
	case psl.Cover:
		kind, suffix = rtl.Cover, "$cover"
	}
	// The cell comes first: its name is the prefix of the others.
	id := g.Property(kind, p.path+extra+suffix, rtl.C("1"), rtl.C("1"))
	name := g.M.Cell(id).Name
	active := make([]rtl.NetID, len(m.States))
	for i := range m.States {
		active[i] = g.Net(name+"$s"+strconv.Itoa(i), 1)
		g.M.Net(active[i]).SetAttr(rtl.AttrMonitor, "1")
	}
	fail, next := b0, make([]bit, len(m.States))
	outcome := make([]map[int]bit, len(m.States))
	for i := range m.States {
		on := netBit(active[i], 0)
		outcome[i] = p.decide(m.States[i].Next, letter)
		for _, t := range targets(outcome[i]) {
			c := g.and(on, outcome[i][t])
			if t < 0 {
				fail = g.or(fail, c)
			} else {
				next[t] = g.or(next[t], c)
			}
		}
	}
	for i, s := range m.States {
		p.watchReg(active[i], boolBit(s.Init), next[i], e)
	}
	var ok bit
	if d.Kind == psl.Cover {
		ok = p.watch(name+"$hit", b0, fail, e)
	} else {
		ok = p.watch(name+"$ok", b1, g.not(fail), e)
	}
	x := g.M.Cell(id)
	x.A = g.sig([]bit{ok})
	x.SetAttr(rtl.AttrPSL, "1")
	x.SetAttr(rtl.AttrMessage, d.Message)
	if d.Kind == psl.Restrict {
		x.SetAttr(rtl.AttrRestrict, "1")
	}
	if d.Kind != psl.Assert {
		return
	}
	if m.First {
		x.SetAttr(rtl.AttrFirst, "1")
	}
	x.SetAttr(rtl.AttrSeverity, d.Severity.String())
	strong := slices.ContainsFunc(m.States,
		func(s psl.MonitorState) bool { return s.Strong })
	switch {
	case m.Liveness != "":
		x.SetAttr(rtl.AttrSafety, m.Liveness)
	case strong:
		x.SetAttr(rtl.AttrStrong, "1")
		p.alive(name, m, active, outcome, e)
	}
}

// decide returns the condition of each next state (-1: of the failure)
// for the letter.
func (p *proc) decide(b *psl.Branch, letter []bit) map[int]bit {
	out := map[int]bit{}
	if b.Bool < 0 {
		if b.Fail {
			out[-1] = b1
		}
		for _, t := range b.To {
			out[t] = b1
		}
		return out
	}
	yes, no := p.decide(b.Yes, letter), p.decide(b.No, letter)
	ts := append(targets(yes), targets(no)...)
	slices.Sort(ts)
	for _, t := range slices.Compact(ts) {
		out[t] = p.g.mux(letter[b.Bool], yes[t], no[t])
	}
	return out
}

func targets(m map[int]bit) []int {
	out := make([]int, 0, len(m))
	for t := range m {
		out = append(out, t)
	}
	slices.Sort(out)
	return out
}

// alive watches for a violation that no clock edge shows: at a moment
// that is free, it takes the strong obligations that are open, and
// follows what strong obligations they leave. If some are open for ever,
// one obligation is never met.
func (p *proc) alive(name string, m *psl.Monitor, active []rtl.NetID,
	outcome []map[int]bit, e edge,
) {
	g := p.g
	free := g.Net(name+"$begin", 1)
	g.Assign(free, rtl.C("x"))
	begin := netBit(free, 0)
	begun := g.Net(name+"$begun", 1)
	g.M.Net(begun).SetAttr(rtl.AttrMonitor, "1")
	followed := make([]rtl.NetID, len(m.States))
	for i, s := range m.States {
		if s.Strong {
			followed[i] = g.Net(name+"$f"+strconv.Itoa(i), 1)
			g.M.Net(followed[i]).SetAttr(rtl.AttrMonitor, "1")
		}
	}
	take := g.and(begin, g.not(netBit(begun, 0)))
	next, alive := make([]bit, len(m.States)), b0
	for i, s := range m.States {
		if !s.Strong {
			continue
		}
		f := netBit(followed[i], 0)
		alive = g.or(alive, f)
		on := g.or(f, g.and(take, netBit(active[i], 0)))
		for _, t := range targets(outcome[i]) {
			if t >= 0 && m.States[t].Strong {
				next[t] = g.or(next[t], g.and(on, outcome[i][t]))
			}
		}
	}
	for i, s := range m.States {
		if s.Strong {
			p.watchReg(followed[i], b0, next[i], e)
		}
	}
	p.watchReg(begun, b0, g.or(netBit(begun, 0), take), e)
	n := g.Net(name+rtl.AliveSuffix, 1)
	g.M.Net(n).SetAttr(rtl.AttrAlive, "1")
	g.Assign(n, g.sig([]bit{alive}))
	p.m.keep = append(p.m.keep, n)
}
