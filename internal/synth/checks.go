package synth

import (
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// This file has the checks of #103 that need the elaborated design.
// Each reports what the structure of the hardware shows. With
// Options.Checks it also adds properties (rtl.AttrCheck) with which the
// model checker decides the finding: internal/formal/check reads them.
// docs/synth-checks.md says what each covers.

// decides marks the property x as one that decides the finding of code
// with the arguments args. group is what x says about them.
func decides(x *rtl.Cell, code diag.Code, args []string, group ...string) {
	x.SetAttr(rtl.AttrCheck, string(code))
	x.SetAttr(rtl.AttrArgs, strings.Join(args, rtl.ArgSep))
	if len(group) > 0 {
		x.SetAttr(rtl.AttrGroup, strings.Join(group, rtl.ArgSep))
	}
}

// watchChecks makes the process p collect the runtime checks of VHDL
// that hardware can violate, and the conversions that a generic makes
// lossy, until done is called.
func (p *proc) watchChecks() (done func()) {
	p.values.lost = p.lossy
	if p.m.d.o.Checks {
		p.values.oblige = func(ok bit, what string) {
			p.obligation(ok, diag.SynthRangeCheck, what)
		}
	}
	return func() { p.values.oblige, p.values.lost = nil, nil }
}

// Under implements eval.Guarded.
func (p *proc) Under(cond eval.Value, holds bool) func() {
	if !p.m.d.o.Checks {
		return func() {}
	}
	b, ok := p.oneBit(cond)
	if b = norm(b); !ok || b.isEdge() {
		b = b1 // checked more often than it runs
	} else if !holds {
		b = p.g.not(b)
	}
	p.under = append(p.under, b)
	return func() { p.under = p.under[:len(p.under)-1] }
}

// obligation adds a check of the statement that runs: ok holds whenever
// it does. A simulation that violates it stops, so it is only asked
// whether it is the first to fail.
func (p *proc) obligation(ok bit, code diag.Code, args ...string) {
	if p.quiet || ok == b1 || ok.isEdge() || len(p.at) == 0 {
		return
	}
	c := check{cond: b1, ok: ok, dom: p.dom, src: p.at[len(p.at)-1],
		name: p.path, code: code, args: strings.Join(args, rtl.ArgSep)}
	for _, u := range p.under {
		c.cond = p.g.and(c.cond, u)
	}
	p.st.checks = append(p.st.checks, c)
}

// lossy reports a conversion that drops bits in a statement that a
// generic has a part in: with another value it might not.
func (p *proc) lossy(ok bit, name string, from, to int) {
	if p.quiet || ok.isEdge() || len(p.at) == 0 || len(p.in.Generics) == 0 &&
		len(p.m.in.Generics) == 0 {
		return
	}
	at := p.at[len(p.at)-1]
	if !p.m.d.generic(at) {
		return
	}
	args := []string{name, strconv.Itoa(from), strconv.Itoa(to)}
	p.m.d.report(diag.New(diag.SynthTruncation, args...), at)
	if p.m.d.o.Checks {
		p.obligation(ok, diag.SynthTruncation, args...)
	}
}

// generic reports whether a name at the place at stands for a generic,
// or for a constant made of one.
func (d *design) generic(at site) bool {
	k := at.file.Path + ":" + strconv.Itoa(at.node.Offset())
	if v, ok := d.generics[k]; ok {
		return v
	}
	seen := map[*sema.Decl]bool{}
	var in func(f *sema.File, r span2) bool
	in = func(f *sema.File, r span2) bool {
		for _, u := range f.Units {
			for _, x := range u.Refs {
				if x.Decl == nil || x.Span.Start < r.Start ||
					x.Span.End > r.End || seen[x.Decl] {
					continue
				}
				seen[x.Decl] = true
				switch x.Decl.Kind {
				case sema.DeclGeneric:
					return true
				case sema.DeclConstant:
					if g := x.Decl.File; g != nil && !g.Bundled &&
						x.Decl.Value != nil &&
						in(g, x.Decl.Value.Node.Span()) {
						return true
					}
				}
			}
		}
		return false
	}
	v := in(at.file, at.nodeSpan())
	d.generics[k] = v
	return v
}

// drivers finds the cell behind each net and the object behind each
// signal's net, of what was added since the last call.
func (m *lowering) drivers() (map[rtl.NetID]rtl.CellID,
	map[rtl.NetID]int,
) {
	if m.cellOf == nil {
		m.cellOf = map[rtl.NetID]rtl.CellID{}
		m.signalOfNet = map[rtl.NetID]int{}
	}
	for ; m.cellsSeen < len(m.g.M.Cells); m.cellsSeen++ {
		if c := &m.g.M.Cells[m.cellsSeen]; c.Y != 0 && c.Kind.Comb() {
			m.cellOf[c.Y] = rtl.CellID(m.cellsSeen)
		}
	}
	for ; m.objsSeen < len(m.objs); m.objsSeen++ {
		if o := m.objs[m.objsSeen]; o.mem != nil {
			m.mems = append(m.mems, m.objsSeen)
		} else if o.signal && o.net != 0 {
			m.signalOfNet[o.net] = m.objsSeen
		}
	}
	return m.cellOf, m.signalOfNet
}

// A wordRead is what a net with a word of a memory comes from.
type wordRead struct {
	obj  int
	addr rtl.Sig
}

// words returns the nets with words that logic reads from memories.
func (m *lowering) words() map[rtl.NetID]wordRead {
	out := map[rtl.NetID]wordRead{}
	for _, id := range m.mems {
		if o := m.objs[id]; o.mem != nil {
			for _, r := range m.g.M.Cell(o.mem.cell).Mem.Reads {
				out[r.Data] = wordRead{id, r.Addr}
			}
		}
	}
	return out
}

// listed returns the bits of the signals in the sensitivity list, and
// the arrays in it that became memories. some is false if there is no
// list, and ok if there is one that is not known.
func (p *proc) listed(ep *elab.Proc) (bits map[bit]bool, mems map[int]bool,
	some, ok bool,
) {
	es, some, err := p.m.d.stmts.Sensitivity(ep)
	if !some || err != nil {
		return nil, nil, some, err == nil
	}
	p.quiet = true
	defer func() { p.quiet = false }()
	bits, mems = map[bit]bool{}, map[int]bool{}
	for _, e := range es {
		v, err := p.value(e)
		if err != nil {
			return nil, nil, true, false
		}
		if v.F == symMem {
			mems[int(v.I)] = true
			continue
		}
		bs, err := p.flat(v, v)
		if err != nil {
			return nil, nil, true, false
		}
		for _, b := range bs {
			bits[b] = true
		}
	}
	return bits, mems, true, true
}

// levels returns the bits that the process ep, number by, makes
// whenever its inputs change: logic, latches, and the asynchronous
// resets and clocks of registers. logic are those that are only logic,
// and driven the signals with them.
func (m *lowering) levels(by int) (all, logic []bit, driven []string) {
	add := func(s rtl.Sig) {
		for _, b := range s.Bits() {
			if b.Net != 0 {
				all = append(all, netBit(b.Net, b.Bit))
			}
		}
	}
	for _, id := range slices.Sorted(maps.Keys(m.claims)) {
		if !m.objs[id].signal {
			continue
		}
		for _, c := range m.claims[id] {
			if c.by != by {
				continue
			}
			for _, bs := range [][]bit{c.bits, c.oe} {
				for _, b := range bs {
					if c.reg == nil && b.isNet() {
						all, logic = append(all, b), append(logic, b)
						if n := m.objs[id].name; !slices.Contains(driven, n) {
							driven = append(driven, n)
						}
					}
				}
			}
			if r := c.reg; r != nil && c.latch {
				add(r.D)
				add(r.En)
			} else if r != nil {
				add(r.Clock)
				add(r.Rst)
				add(r.Load)
			}
		}
	}
	slices.Sort(all)
	slices.Sort(logic)
	slices.Sort(driven)
	return slices.Compact(all), slices.Compact(logic), driven
}

// listCheck is the check of the sensitivity list against the hardware:
// it reports the signals that the logic of a process reads and the list
// omits. The property is that their values do not matter in any state
// the design can be in: then the old result is the right one. It returns
// false if the list cannot be checked.
func (m *lowering) listCheck(ep *elab.Proc, p *proc, by int) bool {
	if ep.File == nil || ep.File.Bundled {
		return false
	}
	listed, arrays, some, ok := p.listed(ep)
	if !some || !ok {
		return ok
	}
	all, logic, driven := m.levels(by)
	cells, signals := m.drivers()
	words := m.words()
	omitted := map[int]bool{}
	free := map[rtl.SigBit]bool{}
	seen := map[rtl.SigBit]bool{}
	var work []rtl.SigBit
	add := func(b rtl.SigBit) {
		if b.Net != 0 && !seen[b] {
			seen[b] = true
			work = append(work, b)
		}
	}
	for _, b := range all {
		add(m.g.sig([]bit{b}).Bits()[0])
	}
	for len(work) > 0 {
		b := work[len(work)-1]
		work = work[:len(work)-1]
		if id, ok := signals[b.Net]; ok {
			if !listed[netBit(b.Net, b.Bit)] {
				omitted[id], free[b] = true, true
			}
		} else if w, ok := words[b.Net]; ok {
			if m.objs[w.obj].signal && !arrays[w.obj] {
				omitted[w.obj], free[b] = true, true
			}
			for _, a := range w.addr.Bits() {
				add(a)
			}
		} else if c := cells[b.Net]; c != 0 {
			m.g.M.BitDeps(m.g.M.Cell(c), b.Net, b.Bit, add)
		}
	}
	if len(omitted) == 0 {
		return true
	}
	ids := slices.Sorted(maps.Keys(omitted))
	list := cst.ProcessStmt{Node: ep.Stmt.Node}.Sensitivity().Span()
	var srcs []rtl.Span
	var names []string
	for _, id := range ids {
		at := m.firstRead(ep, m.objs[id].decl)
		if at == (span2{}) {
			at = list
		}
		name := m.objs[id].name
		m.d.reportSpan(diag.New(diag.SynthSensitivityList, name),
			ep.File, at)
		srcs = append(srcs, m.d.span(ep.File, at))
		names = append(names, name)
	}
	if !m.d.o.Checks {
		return true
	}
	g := m.g
	old := g.Srcs
	defer func() { g.Srcs = old }()
	g.Srcs = srcs
	c := &copier{
		g:     g,
		cells: cells,
		words: words,
		to:    map[rtl.SigBit]rtl.SigBit{},
		done:  map[rtl.CellID]rtl.CellID{},
		free:  free,
	}
	other := make([]bit, len(all))
	for i, b := range all {
		x := c.bit(g.sig([]bit{b}).Bits()[0])
		if other[i] = constBit(x); x.Net != 0 {
			other[i] = netBit(x.Net, x.Bit)
		}
	}
	name := p.path + "$list"
	x := m.property(rtl.Assert, name+"$assert", g.eq(all, other))
	decides(x, diag.SynthSensitivityList, names,
		append([]string{x.Name}, driven...)...)
	if len(logic) == 0 || len(listed) > maxListed {
		return true
	}
	// What the example needs: see package prove.
	net := func(suffix string, bs []bit) {
		n := g.Net(x.Name+suffix, len(bs))
		g.Assign(n, g.sig(bs))
		m.keep = append(m.keep, n)
	}
	in := slices.DeleteFunc(slices.Sorted(maps.Keys(listed)),
		func(b bit) bool { return !b.isNet() })
	if len(in) == 0 {
		return true
	}
	net(rtl.HardwareSuffix, logic)
	net(rtl.ListedSuffix, in)
	return true
}

// maxListed bounds the bits of a sensitivity list for which an example
// is searched.
const maxListed = 4096

func constBit(b rtl.SigBit) bit {
	switch b.Const {
	case rtl.Zero:
		return b0
	case rtl.One:
		return b1
	}
	return bX
}

// firstRead returns the first place in the process ep that names x.
func (m *lowering) firstRead(ep *elab.Proc, x *sema.Decl) span2 {
	body := cst.ProcessStmt{Node: ep.Stmt.Node}.Stmts().Span()
	best := span2{}
	for _, u := range ep.File.Units {
		for _, r := range u.Refs {
			if r.Span.Start < body.Start || r.Span.End > body.End ||
				r.Kind != sema.RefRead && r.Kind != sema.RefSelect ||
				!standsFor(r.Decl, x) {
				continue
			}
			if best == (span2{}) || r.Span.Start < best.Start {
				best = r.Span
			}
		}
	}
	return best
}

// standsFor reports whether d is x or an alias of x or a part of it.
func standsFor(d, x *sema.Decl) bool {
	for range 64 {
		if d == nil || d == x || d.Kind != sema.DeclAlias {
			break
		}
		if d.Value == nil {
			d = d.Target
			continue
		}
		e := d.Value
		for e.Prefix != nil && e.Kind != sema.ExprName {
			e = e.Prefix
		}
		d = e.Decl
	}
	return d == x
}

// A copier copies the logic that reads the bits in free, with other
// values for those.
type copier struct {
	g     *gates
	cells map[rtl.NetID]rtl.CellID
	to    map[rtl.SigBit]rtl.SigBit
	done  map[rtl.CellID]rtl.CellID // to the copy, 0: the same
	free  map[rtl.SigBit]bool
	words map[rtl.NetID]wordRead
}

// any is a value of its own for the bit b.
func (c *copier) any(b rtl.SigBit) rtl.SigBit {
	x, ok := c.to[b]
	if !ok {
		n := c.g.Net(c.g.M.Net(b.Net).Name+"$other", 1)
		c.g.Assign(n, rtl.C("x"))
		x = rtl.SigBit{Net: n}
		c.to[b] = x
	}
	return x
}

func (c *copier) bit(b rtl.SigBit) rtl.SigBit {
	if b.Net == 0 {
		return b
	}
	if c.free[b] {
		return c.any(b)
	}
	if w, ok := c.words[b.Net]; ok {
		// Another address may give any word.
		for _, a := range w.addr.Bits() {
			if c.bit(a) != a {
				return c.any(b)
			}
		}
		return b
	}
	id := c.cells[b.Net]
	if id == 0 {
		return b
	}
	n, ok := c.done[id]
	if !ok {
		old := *c.g.M.Cell(id)
		x := old
		x.Name, x.Srcs = "", old.Srcs
		differ := false
		x.Inputs(func(_ string, s *rtl.Sig) {
			bs := s.Bits()
			for i, b := range bs {
				bs[i] = c.bit(b)
				differ = differ || bs[i] != b
			}
			*s = rtl.FromBits(bs)
		})
		if differ {
			n, _ = c.g.Cell(x, 0, c.g.M.Net(old.Y).Width)
		}
		c.done[id] = n
	}
	if n == 0 {
		return b
	}
	return rtl.SigBit{Net: c.g.M.Cell(n).Y, Bit: b.Bit}
}

// feedback returns the cells whose output has a part in what they are
// next: a register without that forgets its first value by itself.
func feedback(m *rtl.Module) map[rtl.CellID]bool {
	r, drivers := rtl.NewResolver(m), m.Drivers()
	deps := func(id rtl.CellID) []rtl.CellID {
		var out []rtl.CellID
		c := &m.Cells[id]
		if c.Reg != nil && len(c.Reg.En) > 0 {
			out = append(out, id)
		}
		c.Inputs(func(_ string, s *rtl.Sig) {
			last := rtl.NetID(0)
			for _, b := range r.Sig(*s).Bits() {
				if b.Net != 0 && b.Net != last {
					last = b.Net
					out = append(out, drivers[b.Net]...)
				}
			}
		})
		return out
	}
	var roots []rtl.CellID
	for i := 1; i < len(m.Cells); i++ {
		if m.Cells[i].Kind == rtl.Dff {
			roots = append(roots, rtl.CellID(i))
		}
	}
	out := map[rtl.CellID]bool{}
	for _, g := range rtl.Components(len(m.Cells), roots, deps) {
		for _, id := range g {
			if len(g) > 1 || slices.Contains(deps(id), id) {
				out[id] = true
			}
		}
	}
	return out
}

// initialValues reports the registers that only the value in their
// declaration starts and that keep it, in a module where a reset starts
// others.
func (d *design) initialValues(m *lowering) {
	mod := m.g.M
	var regs []rtl.CellID
	some := false
	for i := 1; i < len(mod.Cells); i++ {
		if c := &mod.Cells[i]; c.Kind == rtl.Dff {
			regs = append(regs, rtl.CellID(i))
			o := m.regs[c.Name]
			some = some || o != nil && o.given && c.Reg.Init != ""
		}
	}
	if !some {
		return
	}
	starts := infer.Starts(mod, regs, startSteps)
	if len(starts) == 0 {
		return
	}
	keeps := feedback(mod)
	for _, id := range regs {
		c := mod.Cell(id)
		o := m.regs[c.Name]
		if o == nil || !o.given || c.Reg.Init == "" || starts[id] ||
			!keeps[id] {
			continue
		}
		srcs := m.declSpan(o)
		if len(srcs) == 0 {
			continue
		}
		d.reportSrcs(diag.New(diag.SynthInitialValue, o.name), srcs)
		if d.o.Checks {
			n := mod.Net(c.Y)
			n.SetAttr(rtl.AttrCheck, string(diag.SynthInitialValue))
			n.SetAttr(rtl.AttrArgs, o.name)
			n.Srcs = srcs
		}
	}
}

// startSteps bounds the search for the resets of a module's registers.
const startSteps = 1 << 20

// The questions about a state machine, in AttrGroup before the state
// or the two states of a transition.
const (
	StateQuestion = "state"
	EdgeQuestion  = "edge"
)

// machines adds covers for the states of the state machines and for the
// transitions between them. AttrArgs has the register and the state it
// starts in.
func (d *design) machines() {
	for _, mod := range d.out.Modules {
		if mod.Kind != rtl.Logic {
			continue
		}
		for _, f := range infer.Extract(d.out, mod, 0) {
			d.machine(mod, &f)
		}
	}
}

func (d *design) machine(mod *rtl.Module, f *infer.FSM) {
	r := f.Register(mod)
	if r == nil {
		return
	}
	b := rtl.NewBuilder(d.out, mod)
	b.Hint = f.Name
	b.Srcs = mod.Net(f.Net).Srcs
	reg := b.Srcs
	is := func(s rtl.Sig, i int) rtl.Sig {
		return b.Eq(s, rtl.C(f.States[i].Code))
	}
	start := ""
	if f.Reset >= 0 {
		start = f.States[f.Reset].Name
	}
	add := func(a rtl.Sig, i int, group ...string) {
		b.Srcs = reg
		if x := d.literal(f.Type, f.States[i].Name); x != nil {
			b.Srcs = append([]rtl.Span{d.span(x.File, x.Span)}, reg...)
		}
		id := b.Property(rtl.Cover, f.Name+"$"+
			strings.Join(group, "$")+"$cover", a, rtl.C("1"))
		decides(mod.Cell(id), diag.SynthDeadEndState,
			[]string{f.Name, start}, group...)
		b.Srcs = reg
	}
	for i, s := range f.States {
		add(is(f.Sig, i), i, StateQuestion, s.Name)
	}
	if f.Partial {
		return
	}
	// A transition is what the register loads at a clock edge.
	next, on := r.Next, r.NoReset
	for _, e := range f.Edges {
		if e.From == e.To {
			continue
		}
		hit := b.And(is(f.Sig, e.From), is(next(b), e.To))
		if len(on(b)) > 0 {
			hit = b.And(hit, on(b))
		}
		from, to := f.States[e.From].Name, f.States[e.To].Name
		q := b.Net(f.Name+"$"+from+"$"+to, 1)
		mod.Net(q).SetAttr(rtl.AttrMonitor, "1")
		mod.Net(q).SetAttr(rtl.AttrExact, "1")
		b.Dff(q, rtl.Reg{Clock: r.Clock, ClockNeg: r.ClockNeg, D: hit,
			Init: "0", InitFrom: rtl.InitReset, Reset: rtl.ResetSync,
			Rst: rtl.C("0"), Value: "0"})
		add(mod.Sig(q), e.From, EdgeQuestion, from, to)
	}
}
