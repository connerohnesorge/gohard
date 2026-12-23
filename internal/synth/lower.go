package synth

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/elab/psl"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// lowering builds one module.
type lowering struct {
	d    *design
	in   *hier.Instance
	g    *gates
	vs   *values
	objs []*object
	sigs map[sigKey]int
	// order lists the signals in declaration order.
	order   []int
	domains []domain
	claims  map[int][]claim
	latches map[string]claim
	regs    map[string]*object // by cell
	// registers names the arrays that are no memory, wanted those a
	// restart adds.
	registers map[string]bool
	// keep are nets that are read by nothing but still wanted.
	keep   []rtl.NetID
	wanted bool
	failed bool
	// What drivers found so far (checks.go).
	cellOf              map[rtl.NetID]rtl.CellID
	signalOfNet         map[rtl.NetID]int
	cellsSeen, objsSeen int
	mems                []int // the objects that became memories
}

type domain struct {
	clk bit
	neg bool
}

func (m *lowering) domain(clk bit, neg bool) int {
	for i, d := range m.domains {
		if d.clk == clk && d.neg == neg {
			return i + 1
		}
	}
	m.domains = append(m.domains, domain{clk, neg})
	return len(m.domains)
}

// A claim is a driver of bits lo and up of a signal or of a variable's
// net.
type claim struct {
	lo, w int
	bits  []bit
	oe    []bit    // nil: always driven
	reg   *rtl.Reg // drives the bits instead
	latch bool
	open  []arm         // the branches that make it a latch
	bus   func(rtl.Sig) // an inout port takes the bits' net
	// inst connects an output port to the net it drives.
	inst  func(rtl.NetID)
	by    int // the process or instance
	src   site
	scope string
}

// fatal reports whether err ends the lowering of the module.
func (m *lowering) fatal(err error) bool {
	var l *limitError
	return eval.CodeOf(err) == eval.ErrCodeBudget || errors.As(err, &l)
}

// report records the error of a statement: a memory that is none makes
// the module start over, anything else is a diagnostic.
func (m *lowering) report(err error, at site) {
	if w, ok := errors.AsType[wholeMemError](err); ok {
		m.registers[m.objs[w.obj].name] = true
		m.wanted = true
		return
	}
	m.failed = true
	if s, ok := errors.AsType[*siteError](err); ok {
		at = s.at
		err = s.err
	}
	m.d.unsupported(err, at)
}

func (m *lowering) declSpan(o *object) []rtl.Span {
	if o.decl == nil || o.decl.File == nil || o.decl.File.Bundled {
		return nil
	}
	return []rtl.Span{m.d.span(o.decl.File, o.decl.Span)}
}

// signals declares the signals of the instance in and of the blocks
// and generates in it.
func (m *lowering) signals(in *hier.Instance, prefix string) {
	var regions []*sema.Region
	switch in.Kind {
	case hier.KindEntity:
		regions = append(regions, in.Entity.Region)
		if in.Arch != nil {
			regions = append(regions, in.Arch.Region)
		}
	case hier.KindBlock:
		regions = append(regions, in.Stmt.Region)
	case hier.KindGenerate:
		if in.Alt != nil {
			regions = append(regions, in.Alt.Region)
		} else {
			regions = append(regions, in.Stmt.Region)
		}
	}
	for _, r := range regions {
		if r == nil {
			continue
		}
		for _, x := range r.Decls {
			if x.Kind == sema.DeclSignal || x.Kind == sema.DeclPort {
				m.signal(in, x, prefix)
			}
			if x.Kind == sema.DeclSharedVariable {
				m.shared(in, x, prefix)
			}
		}
	}
	for _, c := range in.Children {
		if c.Kind == hier.KindBlock || c.Kind == hier.KindGenerate {
			m.signals(c, strings.TrimPrefix(c.Path, m.in.Path+".")+".")
		}
	}
}

func (m *lowering) signal(in *hier.Instance, x *sema.Decl,
	prefix string,
) {
	at := site{x.File, x.Node}
	if x.Kind == sema.DeclPort && (x.Class == sema.ClassVariable ||
		x.Class == sema.ClassFile) {
		m.report(errShared, at)
		return
	}
	_, v, ok := m.d.d.Shape(in, x)
	if !ok {
		return
	}
	if id, ok := m.sharesNet(in, x, v); ok {
		m.sigs[sigKey{in, x}] = id
		return
	}
	o := &object{name: prefix + string(x.Name), decl: x, file: x.File,
		shape: v, signal: true, given: x.Value != nil}
	id := len(m.objs)
	m.objs = append(m.objs, o)
	m.sigs[sigKey{in, x}] = id
	if x.Kind == sema.DeclSignal {
		if m.memoryFor(o); o.mem != nil {
			return
		}
	}
	w, err := widthOf(v)
	if err == nil && w > maxBits {
		err = errWide
	}
	if err != nil {
		m.report(err, at)
		o.cur = v
		return
	}
	o.width = w
	if w == 0 {
		o.cur = v
		return
	}
	m.order = append(m.order, id)
	m.g.Srcs = m.declSpan(o)
	if x.Kind == sema.DeclPort && in == m.in && in.Kind ==
		hier.KindEntity {
		o.port = true
		switch x.Mode {
		case sema.ModeIn, sema.ModeNone:
			o.dir = rtl.In
		case sema.ModeOut, sema.ModeBuffer:
			o.dir = rtl.Out
		case sema.ModeInout:
			o.dir = rtl.InOut
		default:
			m.report(errors.New("a port of mode linkage or view"), at)
		}
		o.net = m.g.Port(o.name, o.dir, w)
	} else {
		o.net = m.g.Net(o.name, w)
	}
	m.g.M.Net(o.net).Type = m.d.typeOf(x.Type, v)
	m.annotate(in, x, m.g.M.Net(o.net))
	m.g.Srcs = nil
}

// shared declares a shared variable without a protected type. Processes
// that write it at clock edges see each other's values in no defined
// order, unless it is a memory whose words they do not share: so it must
// be a memory.
func (m *lowering) shared(in *hier.Instance, x *sema.Decl,
	prefix string,
) {
	at := site{x.File, x.Node}
	if x.Type.Base().Class == sema.TypeProtected {
		return // an error where it is used
	}
	p := m.newProc(in, "", x.File)
	_, v, err := p.object(x)
	if err != nil {
		m.report(p.located(err, x.Node), at)
		return
	}
	o := &object{name: prefix + string(x.Name), decl: x, file: x.File,
		shape: v, shared: true, given: x.Value != nil}
	if m.memoryFor(o); o.mem == nil {
		m.report(errShared, at)
		return
	}
	m.sigs[sigKey{in, x}] = len(m.objs)
	m.objs = append(m.objs, o)
}

// variable returns the object of a variable of the process p.
func (m *lowering) variable(p *proc, d *sema.Decl, v eval.Value,
) (int, error) {
	o := &object{name: p.path + "." + string(d.Name), decl: d,
		file: d.File, shape: v, given: d.Value != nil}
	id := len(m.objs)
	m.objs = append(m.objs, o)
	if m.memoryFor(o); o.mem != nil {
		return id, nil
	}
	w, err := widthOf(v)
	if err == nil && w > maxBits {
		err = errWide
	}
	o.width = w
	return id, err
}

// process lowers a process or concurrent statement.
func (m *lowering) process(ep *elab.Proc, by int) {
	path := strings.TrimPrefix(ep.Path, m.in.Path+".")
	p := m.newProc(ep.Inst, path, ep.File)
	at := site{ep.File, ep.Stmt.Node}
	m.g.Scope, m.g.Hint = path, path
	defer func() { m.g.Scope, m.g.Hint = "", "" }()
	if psl.IsDirective(ep.Stmt.Node) {
		if m.d.o.Properties {
			m.directive(ep, p)
		}
		return
	}
	defer p.watchChecks()()
	// Logic between the statements comes from the process.
	defer p.enterStmt(ep.Stmt.Node)()
	ss := ep.Stmt.Seq
	if ep.Stmt.Kind == sema.StmtProcess {
		if idle(ss) {
			if m.d.o.Properties {
				m.passive(ep, p)
			}
			return
		}
		if err := p.declare(ep.Stmt.Region); err != nil {
			m.report(err, at)
			if m.fatal(err) || !m.wanted {
				return
			}
		}
	} else {
		s, err := m.d.stmts.Concurrent(ep)
		if err != nil {
			m.report(err, at)
			return
		}
		if s == nil {
			return
		}
		ss = []*sema.SeqStmt{s}
	}
	if err := p.body(ep, ss); err != nil {
		m.report(err, at)
		return
	}
	if m.wanted {
		return
	}
	if err := p.finish(by); err != nil {
		m.report(err, at)
		return
	}
	m.finishChecks(ep, p)
	if m.listCheck(ep, p, by) && ep.Stmt.Kind == sema.StmtProcess {
		s := m.d.span(ep.File, ep.Stmt.Node.Span())
		if !slices.Contains(m.d.out.Processes, s) {
			m.d.out.Processes = append(m.d.out.Processes, s)
		}
	}
}

func (p *proc) body(ep *elab.Proc, ss []*sema.SeqStmt) error {
	if ep.Stmt.Kind != sema.StmtProcess ||
		!(cst.ProcessStmt{Node: ep.Stmt.Node}).Sensitivity().IsZero() {
		return p.list(ss)
	}
	w := ss[0]
	if w.Kind != sema.SeqWait || w.Cond == nil || w.Value != nil ||
		!(cst.WaitStmt{Node: w.Node}).Sensitivity().IsZero() {
		if len(ss) == 1 && w.Kind != sema.SeqWait {
			return errors.New("a process without a sensitivity list " +
				"or wait statement")
		}
		n := findWait(ss)
		if n.IsZero() {
			return errors.New("a process without a sensitivity list " +
				"or wait statement")
		}
		return p.located(errWait, n)
	}
	defer p.enterStmt(w.Node)()
	c, err := p.cond(w.Cond)
	if err != nil {
		return err
	}
	if c.isNet() {
		// wait until clk = '1' resumes at an event of clk only.
		k, clk := edgeRise, c
		if d := p.g.defs[c]; d.op == gNot {
			k, clk = edgeFall, d.a
		}
		if p.g.defs[clk].op != 0 {
			return p.located(errWait, w.Node)
		}
		c = p.g.edge(edge{k, clk, b1})
	}
	if !c.isEdge() {
		return p.located(errWait, w.Node)
	}
	return p.located(p.clocked(c, func() error {
		return p.list(ss[1:])
	}), w.Node)
}

// findWait returns the first wait statement of ss.
func findWait(ss []*sema.SeqStmt) cst.Node {
	for _, s := range ss {
		if s.Kind == sema.SeqWait {
			return s.Node
		}
		bodies := [][]*sema.SeqStmt{s.Else, s.Body}
		for _, b := range s.Branches {
			bodies = append(bodies, b.Body)
		}
		for _, a := range s.Alts {
			bodies = append(bodies, a.Body)
		}
		for _, b := range bodies {
			if n := findWait(b); !n.IsZero() {
				return n
			}
		}
	}
	return cst.Node{}
}

// finish turns the state at the end of the process into registers,
// latches and logic.
func (p *proc) finish(by int) error {
	var objs []int
	seen := map[int]bool{}
	for _, k := range p.st.keys {
		if !p.m.objs[k.obj].local && !seen[k.obj] {
			seen[k.obj] = true
			objs = append(objs, k.obj)
		}
	}
	for _, id := range objs {
		if err := p.finishObject(id, by); err != nil {
			return err
		}
	}
	if err := p.finishMems(); err != nil {
		return err
	}
	if p.g.bad {
		p.g.bad = false
		return errEdgeData
	}
	return nil
}

// control says how a bit is stored.
type control struct {
	dom      int
	en, oe   bit // at the edge
	len, loe bit // level-sensitive
	constant bool
}

func (p *proc) finishObject(id, by int) error {
	o := p.m.objs[id]
	if o.width == 0 {
		return nil
	}
	// Most processes assign a small part of a large array: only the
	// bits from base to top matter.
	base, top := o.width, 0
	type leaf struct {
		p     part
		lo, w int
	}
	get := func(dom int) ([]leaf, error) {
		v, ok := p.st.get(slot{id, dom})
		if !ok {
			return nil, nil
		}
		var out []leaf
		_, err := p.eachLeaf(v, o.shape, o.unassigned(), o.width,
			func(p part, lo, w int) error {
				out = append(out, leaf{p, lo, w})
				base, top = min(base, lo), max(top, lo+w)
				return nil
			})
		return out, err
	}
	leaves := make([][]leaf, len(p.m.domains)+1)
	first := write{}
	at := 0 // a clock edge that assigns the object
	for d := range leaves {
		var err error
		if leaves[d], err = get(d); err != nil {
			return err
		}
		if at == 0 && d > 0 && p.wrote[slot{id, d}].seq != 0 {
			at = d
		}
		if w := p.wrote[slot{id, d}]; leaves[d] != nil &&
			(first.seq == 0 || d > 0 && w.seq < first.seq) {
			first = w
		}
	}
	if base >= top {
		return nil
	}
	width := top - base
	set := func(ls []leaf) (leafSet, error) {
		s := newLeafSet(width)
		for _, l := range ls {
			if err := p.split1(s, l.p, l.lo-base, l.w); err != nil {
				return s, err
			}
		}
		return s, nil
	}
	lvl, err := set(leaves[0])
	if err != nil {
		return err
	}
	type domSet struct {
		dom int
		s   leafSet
	}
	var doms []domSet
	for d := 1; d < len(leaves); d++ {
		if leaves[d] == nil {
			continue
		}
		s, err := set(leaves[d])
		if err != nil {
			return err
		}
		doms = append(doms, domSet{d, s})
	}
	for i := range lvl.en {
		if lvl.en[i].isEdge() {
			return &siteError{first.src, errEdgeData}
		}
	}
	fail := func(err error) error { return &siteError{first.src, err} }
	sig := make([]control, width)
	clk := newLeafSet(width)
	for i := range sig {
		c := control{len: lvl.en[i], loe: lvl.oe[i], oe: b1}
		for _, d := range doms {
			if d.s.en[i] == b0 {
				continue
			}
			if c.dom != 0 {
				return fail(errEdges)
			}
			c.dom, c.en, c.oe = d.dom, d.s.en[i], d.s.oe[i]
			clk.val[i] = d.s.val[i]
		}
		if c.dom == 0 && at != 0 && c.len != b0 && c.len != b1 {
			// A register with a reset whose value never changes at the
			// edge is no latch.
			c.dom, c.en = at, b0
		}
		if c.dom != 0 && c.len != b0 {
			c.constant = lvl.val[i].isConst()
			after := p.wrote[slot{id, 0}].seq >
				p.wrote[slot{id, c.dom}].last
			if !after && !p.g.never(c.en, c.len) {
				return fail(errors.New("an assignment that a clock " +
					"edge overrides"))
			}
			if c.len == b1 {
				return fail(errors.New("an assignment that overrides " +
					"the one at a clock edge"))
			}
			c.en = p.g.assume(c.en, c.len, false)
		}
		sig[i] = c
	}
	for lo := 0; lo < width; {
		hi := lo + 1
		for hi < width && sig[hi] == sig[lo] {
			hi++
		}
		err := p.finishBits(o, id, by, sig[lo], base, lo, hi, lvl, clk,
			first.src)
		if err != nil {
			return err
		}
		lo = hi
	}
	return nil
}

// finishBits makes the logic of bits lo to hi-1 above base of o, which
// share c.
func (p *proc) finishBits(o *object, id, by int, c control,
	base, lo, hi int, lvl, clk leafSet, src site,
) error {
	g, w := p.g, hi-lo
	cl := claim{lo: base + lo, w: w, by: by, src: src, scope: g.Scope}
	add := func() { p.m.claims[id] = append(p.m.claims[id], cl) }
	if c.dom == 0 {
		switch c.len {
		case b0:
			return nil
		case b1:
			cl.bits = lvl.val[lo:hi]
			if c.loe != b1 {
				cl.oe = fill(c.loe, w)
			}
			add()
			return nil
		}
		if c.loe != b1 {
			return &siteError{src, errors.New("a latch that drives 'Z'")}
		}
		if g.bad {
			return nil
		}
		cl.latch, cl.open = true, p.open[id]
		cl.reg = &rtl.Reg{D: g.sig(lvl.val[lo:hi]), En: g.sig([]bit{c.len})}
		p.m.initial(o, base+lo, w, cl.reg)
		add()
		return nil
	}
	d := p.m.domains[c.dom-1]
	reg := func(val, lv []bit) *rtl.Reg {
		r := &rtl.Reg{Clock: g.sig([]bit{d.clk}), ClockNeg: d.neg,
			D: g.sig(val)}
		if c.en != b1 {
			r.En = g.sig([]bit{c.en})
		}
		if c.len == b0 {
			return r
		}
		rst := c.len
		if x := g.defs[rst]; x.op == gNot {
			rst, r.RstLow = x.a, true
		}
		r.Rst = g.sig([]bit{rst})
		if c.constant {
			r.Reset, r.Value = rtl.ResetAsync, constOf(lv)
		} else {
			r.Reset, r.Load = rtl.ResetLoad, g.sig(lv)
		}
		return r
	}
	r := reg(clk.val[lo:hi], lvl.val[lo:hi])
	p.m.initial(o, base+lo, w, r)
	if c.oe == b1 && c.loe == b1 {
		cl.reg = r
		add()
		return nil
	}
	// The register also remembers whether it drives.
	old := g.Srcs
	g.Srcs = p.m.srcs(src)
	q := g.Net(o.name+"$q", w)
	g.Dff(q, *r)
	p.m.implied(o, q)
	e := reg([]bit{c.oe}, []bit{c.loe})
	qe := g.Net(o.name+"$oe", 1)
	g.Dff(qe, *e)
	g.Srcs = old
	cl.bits, cl.oe = netBits(q, w), fill(netBit(qe, 0), w)
	add()
	return nil
}

func (m *lowering) srcs(s site) []rtl.Span {
	if s.file == nil || s.file.Bundled || s.node.IsZero() {
		return nil
	}
	return []rtl.Span{m.d.span(s.file, s.node.Span())}
}

// initial sets the power-up value of a register of the w bits from lo
// of o from its declaration.
func (m *lowering) initial(o *object, lo, w int, r *rtl.Reg) {
	if o.init == nil {
		var err error
		if o.init, err = m.vs.flat(o.shape, o.shape); err != nil {
			return
		}
	}
	c := constOf(o.init[lo : lo+w])
	if unknown(c) {
		return
	}
	r.Init, r.InitFrom = c, rtl.InitDecl
	if r.Reset == rtl.ResetAsync && r.Value == c {
		r.InitFrom = rtl.InitReset
	}
}

// implied marks the register n of an object without a written initial
// value for the formal model.
func (m *lowering) implied(o *object, n rtl.NetID) {
	if m.d.o.Properties && !o.given {
		m.g.M.Net(n).SetAttr(rtl.AttrImplied, "1")
	}
}

// starts marks a signal that logic drives with the value that its
// declaration writes, for the formal model. What a register or an instance
// drives is x in it.
func (m *lowering) starts(o *object, cs []claim) {
	if !m.d.o.Properties || !o.given || o.net == 0 {
		return
	}
	bits, err := m.vs.flat(o.shape, o.shape)
	if err != nil {
		return
	}
	c, some := []byte(rtl.Fill(o.width, rtl.X)), false
	for _, x := range cs {
		if x.reg != nil || x.inst != nil {
			continue
		}
		for i := x.lo; i < x.lo+x.w; i++ {
			v := constOf(bits[i : i+1])
			if v.Defined() && (x.bits == nil || x.oe != nil ||
				x.bits[i-x.lo] != bits[i]) {
				c[o.width-1-i], some = v[0], true
			}
		}
	}
	if some {
		m.g.M.Net(o.net).SetAttr(rtl.AttrStarts, string(c))
	}
}

// connect gives every signal its drivers.
func (m *lowering) connect() {
	for id, o := range m.objs {
		if o.width == 0 || o.mem != nil {
			continue
		}
		if o.signal || o.net != 0 {
			m.drive(o, m.claims[id])
		}
	}
}

func (m *lowering) drive(o *object, cs []claim) {
	g := m.g
	// A driver that is always 'Z' drives nothing.
	cs = slices.DeleteFunc(cs, func(c claim) bool {
		return c.oe != nil && !slices.ContainsFunc(c.oe,
			func(b bit) bool { return b != b0 })
	})
	tri := o.port && o.dir == rtl.InOut
	for _, c := range cs {
		tri = tri || c.oe != nil || c.bus != nil
	}
	if o.port && o.dir == rtl.In {
		if len(cs) > 0 {
			m.report(errors.New("an assignment to an input"), cs[0].src)
		}
		return
	}
	m.starts(o, cs)
	if tri {
		if o.kept {
			m.report(errors.New("a shared bus that is assigned to "+
				"itself"), cs[0].src)
			return
		}
		m.bus(o, cs)
		return
	}
	slices.SortStableFunc(cs, func(a, b claim) int {
		return cmp.Compare(a.lo, b.lo)
	})
	// Drivers that are the same logic agree.
	cs = slices.CompactFunc(cs, func(a, b claim) bool {
		return a.lo == b.lo && a.bits != nil &&
			slices.Equal(a.bits, b.bits)
	})
	end, last := 0, claim{}
	for _, c := range cs {
		if c.lo < end {
			m.failed = true
			m.d.multiDriver(o, last.src, c.src)
			return
		}
		end, last = c.lo+c.w, c
	}
	whole := len(cs) == 1 && cs[0].w == o.width
	if whole && (cs[0].reg != nil || cs[0].inst != nil) {
		m.output(o, cs[0], o.net)
		return
	}
	// Bits nobody drives keep the initial value.
	bits, err := m.vs.flat(o.shape, o.shape)
	if err != nil {
		return
	}
	for _, c := range cs {
		switch {
		case c.reg != nil, c.inst != nil:
			name := o.name + "$part"
			if c.inst != nil {
				name = o.name + "$inst"
			}
			g.Srcs = m.srcs(c.src)
			n := g.Net(name, c.w)
			m.output(o, c, n)
			copy(bits[c.lo:], netBits(n, c.w))
		default:
			copy(bits[c.lo:], c.bits)
		}
	}
	g.Srcs = nil
	g.Assign(o.net, g.sig(bits))
}

// output makes the register or instance port of c drive net n.
func (m *lowering) output(o *object, c claim, n rtl.NetID) {
	if c.inst != nil {
		c.inst(n)
		return
	}
	g := m.g
	g.Srcs, g.Scope = m.srcs(c.src), c.scope
	m.implied(o, n)
	if c.latch {
		id := g.Latch(n, *c.reg)
		m.latches[g.M.Cell(id).Name] = c
		m.d.latchName[m.latchKey(id)] = o.name
	} else {
		m.regs[g.M.Cell(g.Dff(n, *c.reg)).Name] = o
	}
	g.Srcs, g.Scope = nil, ""
}

func (m *lowering) latchKey(id rtl.CellID) string {
	return m.g.M.Name + "\x00" + m.g.M.Cell(id).Name
}

// bus drives a net that several drivers share.
func (m *lowering) bus(o *object, cs []claim) {
	g := m.g
	net := g.M.Net(o.net)
	net.Tri = true
	if o.port {
		o.dir = rtl.InOut
		for i := range g.M.Ports {
			if g.M.Ports[i].Net == o.net {
				g.M.Ports[i].Dir = rtl.InOut
			}
		}
	}
	slice := func(lo, w int) rtl.Sig {
		return rtl.Sig{{Net: o.net, Lo: lo, Width: w}}
	}
	for _, c := range cs {
		if c.bus != nil {
			c.bus(slice(c.lo, c.w))
			continue
		}
		bits, oe := c.bits, c.oe
		if bits == nil {
			g.Srcs = m.srcs(c.src)
			n := g.Net(o.name+"$drv", c.w)
			m.output(o, c, n)
			bits = netBits(n, c.w)
		}
		if oe == nil {
			oe = fill(b1, c.w)
		}
		g.Srcs, g.Scope = m.srcs(c.src), c.scope
		for i := 0; i < c.w; {
			j := i + 1
			for j < c.w && oe[j] == oe[i] {
				j++
			}
			if oe[i] != b0 {
				g.Tribuf(slice(c.lo+i, j-i), g.sig(bits[i:j]),
					g.sig(oe[i:i+1]))
			}
			i = j
		}
		g.Srcs, g.Scope = nil, ""
	}
}
