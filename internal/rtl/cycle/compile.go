package cycle

import (
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Options changes how a design is compiled.
type Options struct {
	// Models gives the behaviour of a black box or primitive instance
	// as a module with a body and the same ports. It returns nil for an
	// instance without one: its outputs are then x until Set.
	Models func(inst *rtl.Instance) (*rtl.Module, error)
	// FreeInit starts registers and memories whose power-up value comes
	// only from a declaration at x (docs/semantics.md, Q3).
	FreeInit bool
	// FreeReset does the same for a register whose power-up value is
	// that of its reset: no reset has been active yet.
	FreeReset bool
	// Limit bounds the nets and cells of the flat design, and the
	// 64-bit words its nets and memories take; 0 is 1<<24.
	Limit int
}

// A Program is a compiled design. It is immutable: any number of
// Machines can run it.
type Program struct {
	des   *rtl.Design
	flat  *rtl.Module
	names map[string]rtl.NetID
	res   *rtl.Resolver
	slots []slot
	slot  []int32 // per net, -1 if it has no storage of its own
	vals  []word  // power-up values, with the constants at the end
	pool  map[word]int32
	ops   []op
	group []group // the cyclic groups
	regs  []reg
	mems  []memory
	doms  []domain
	clkOf [][]int32 // per slot, the domains whose clock it can change
	props []rtl.CellID
	latch []int32 // the ops that compute latches
	wide  int     // words of the widest operand
	// rounds bounds Settle. A register loading itself shifted can take
	// one round per bit, so the bits of loaded registers count.
	rounds int
}

// group is a set of ops that depend on each other.
type group struct {
	ops    []op
	passes int // bound on the times they are evaluated in one go
}

// word is up to 64 bits: 0 is (0,0), 1 is (1,0), x is (0,1), z is (1,1).
type word struct{ v, x uint64 }

// slot is the storage of one driven net.
type slot struct {
	off   int32 // first word
	width int32
	fan   []int32 // the ops that read it, ascending
	ext   int32   // tri nets: the slot of the port's outside driver
	input bool    // may be Set
}

// piece copies (vals[src]>>sh & mask) << dsh to word dst.
type piece struct {
	src, dst int32
	sh, dsh  uint8
	mask     uint64
}

type operand struct {
	w int32
	p []piece
}

// Op kinds beyond those of the cells.
const (
	opGroup rtl.Kind = 200 + iota
	opTri
	opRead
	opAsync
)

type op struct {
	kind   rtl.Kind
	signed bool
	sub    bool
	wide   bool  // some operand or the output has more than 64 bits
	y      int32 // the output slot; opGroup: the op's own index
	w      int32
	// idx is the group, memory or register of the op.
	idx        int32
	a, b, c, s operand
	cases      []operand // Pmux, Bmux, and pairs (data, enable) of opTri
	at         []int32   // opTri: the position of each pair
}

type reg struct {
	y       int32
	w       int32
	d, load operand
	en, rst operand
	value   operand
	kind    rtl.ResetKind
	low     bool
	gated   bool
}

type memory struct {
	cell   rtl.CellID
	depth  int
	width  int
	words  int // per entry
	init   []word
	reads  []readPort
	writes []writePort
	asyncs []int32 // the ops of its asynchronous reads
}

type readPort struct {
	y         int32
	addr      operand
	en, rst   operand
	value     operand
	collide   []rtl.Collision
	hasEn     bool
	hasReset  bool
	domain    int32
	syncClock bool
}

type writePort struct {
	addr, data, en operand
	domain         int32
}

// domain is the state clocked by one edge of one net.
type domain struct {
	src    int32 // the word holding the clock
	sh     uint8
	neg    bool
	direct bool // the clock is an input or a register, not logic
	always bool // the clock depends on a memory
	slot   int32
	regs   []int32
	mems   []int32 // memories with a port in the domain
}

// Compile flattens and compiles the module top of d, which must be
// valid.
func Compile(d *rtl.Design, top string, o Options) (*Program, error) {
	if o.Limit == 0 {
		o.Limit = 1 << 24
	}
	d, err := withModels(d, o.Models)
	if err != nil {
		return nil, err
	}
	flat, err := rtl.Flatten(d, top, o.Limit)
	if err != nil {
		return nil, err
	}
	if err := fits(flat.Modules[0], o.Limit); err != nil {
		return nil, err
	}
	c := compiler{
		Program: &Program{
			des: flat, flat: flat.Modules[0], names: map[string]rtl.NetID{},
			pool: map[word]int32{}, wide: 1,
		},
		o: o, domains: map[domainKey]int32{},
	}
	c.compile()
	return c.Program, nil
}

// fits checks the storage m needs: a short text can ask for much (P6).
func fits(m *rtl.Module, limit int) error {
	words := 0
	add := func(name string, n int) error {
		if words += n; words > limit {
			return fmt.Errorf("%s: the design needs more than %d words of "+
				"storage", name, limit)
		}
		return nil
	}
	for i := range m.Nets {
		n := &m.Nets[i]
		if err := add(n.Name, (n.Width+63)/64); err != nil {
			return err
		}
	}
	for i := range m.Cells {
		if x := m.Cells[i].Mem; x != nil {
			err := add(m.Cells[i].Name, x.Depth*((x.Width+63)/64))
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// withModels returns d with every instance that has a model bound to a
// copy of it.
func withModels(
	d *rtl.Design, models func(*rtl.Instance) (*rtl.Module, error),
) (*rtl.Design, error) {
	if models == nil {
		return d, nil
	}
	kinds := map[string]rtl.ModuleKind{}
	for _, m := range d.Modules {
		kinds[m.Name] = m.Kind
	}
	out := *d
	out.Modules = nil
	var added []*rtl.Module
	names := map[*rtl.Module]string{}
	for _, m := range d.Modules {
		n := *m
		n.Cells = slices.Clone(m.Cells)
		for i := range n.Cells {
			inst := n.Cells[i].Inst
			if inst == nil || kinds[inst.Of] == rtl.Logic {
				continue
			}
			model, err := models(inst)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", n.Cells[i].Name, err)
			}
			if model == nil {
				continue
			}
			if names[model] == "" {
				copied := *model
				copied.Name = fmt.Sprintf("$model$%d", len(added))
				copied.Kind = rtl.Logic
				names[model] = copied.Name
				added = append(added, &copied)
			}
			x := *inst
			x.Of, x.Params = names[model], nil
			n.Cells[i].Inst = &x
		}
		out.Modules = append(out.Modules, &n)
	}
	out.Modules = append(out.Modules, added...)
	if err := rtl.Validate(&out); err != nil {
		return nil, fmt.Errorf("a model does not fit: %w", err)
	}
	return &out, nil
}

type domainKey struct {
	bit rtl.SigBit
	neg bool
}

type compiler struct {
	*Program
	o       Options
	domains map[domainKey]int32
	drivers [][]rtl.CellID
	triLeft map[rtl.NetID]int // tribufs still to come
}

func (c *compiler) compile() {
	m := c.flat
	c.res = rtl.NewResolver(m)
	c.slot = make([]int32, len(m.Nets))
	c.triLeft = map[rtl.NetID]int{}
	c.drivers = m.Drivers()
	inputs := map[rtl.NetID]bool{}
	for i := 1; i < len(m.Cells); i++ {
		if n := &m.Cells[i]; n.Inst != nil {
			n.Outputs(func(_ string, id rtl.NetID) { inputs[id] = true })
		}
	}
	for i := range m.Nets {
		n := &m.Nets[i]
		c.slot[i] = -1
		if n.Name == "" {
			continue
		}
		c.names[n.Name] = rtl.NetID(i)
		if len(n.Assign) == 0 {
			c.slot[i] = c.newSlot(n.Width, rtl.X)
			c.slots[c.slot[i]].input = inputs[rtl.NetID(i)]
		}
		if n.Tri {
			c.triLeft[rtl.NetID(i)] = len(c.drivers[i])
		}
	}
	for _, p := range m.Ports {
		s := c.slot[p.Net]
		switch p.Dir {
		case rtl.In:
			c.slots[s].input = true
		case rtl.InOut:
			e := c.newSlot(m.Nets[p.Net].Width, rtl.Z)
			c.slots[e].input = true
			c.slots[s].ext = e
		}
	}
	c.registers()
	for i := 1; i < len(m.Nets); i++ {
		// Tri nets nothing drives from inside.
		if m.Nets[i].Tri && len(c.drivers[i]) == 0 {
			c.ops = append(c.ops, c.tri(rtl.NetID(i)))
		}
	}
	for _, g := range m.Order(c.res) {
		if !g.Cyclic {
			c.ops = c.cell(c.ops, g.Cells[0])
			continue
		}
		var body []op
		for _, id := range g.Cells {
			body = c.cell(body, id)
		}
		c.group = append(c.group, group{body, c.passes(body)})
		c.ops = append(c.ops,
			op{
				kind: opGroup, y: int32(len(c.ops)),
				idx: int32(len(c.group) - 1),
			})
	}
	for i := range c.regs {
		if k := c.regs[i].kind; k == rtl.ResetAsync || k == rtl.ResetLoad {
			c.ops = append(c.ops, op{kind: opAsync, idx: int32(i)})
		}
	}
	c.fanout()
	c.clocks()
	c.rounds = 4*(len(c.doms)+len(c.regs)) + 16
	for i := range c.regs {
		if c.regs[i].kind == rtl.ResetLoad {
			c.rounds += int(c.regs[i].w)
		}
	}
}

// groupWork bounds the words read and written to settle one group once.
const groupWork = 1 << 27

// passes returns how often a group is evaluated at most: once per bit
// it computes, within groupWork.
func (c *compiler) passes(body []op) int {
	bits, words := 2, 1
	for i := range body {
		x := &body[i]
		bits += int(x.w)
		words += int(x.w+63) / 64
		c.operands(x, func(o *operand) { words += len(o.p) })
	}
	return min(bits, max(2, groupWork/words))
}

func (c *compiler) newSlot(width int, b rtl.Bit) int32 {
	s := slot{off: int32(len(c.vals)), width: int32(width), ext: -1}
	for n := width; n > 0; n -= 64 {
		c.vals = append(c.vals, fillWord(min(n, 64), b))
	}
	c.slots = append(c.slots, s)
	c.wide = max(c.wide, (width+63)/64)
	return int32(len(c.slots) - 1)
}

func fillWord(n int, b rtl.Bit) word {
	m := mask(n)
	switch b {
	case rtl.Zero:
		return word{}
	case rtl.One:
		return word{v: m}
	case rtl.Z:
		return word{m, m}
	}
	return word{x: m}
}

func mask(n int) uint64 {
	if n >= 64 {
		return ^uint64(0)
	}
	return 1<<n - 1
}

// constWords converts a constant to words.
func constWords(k rtl.Const) []word {
	out := make([]word, (len(k)+63)/64)
	for i := range len(k) {
		w := fillWord(1, k.Bit(i))
		out[i/64].v |= w.v << (i % 64)
		out[i/64].x |= w.x << (i % 64)
	}
	return out
}

// stateWords is constWords for the value of a register or memory, which
// cannot hold a z: it is x.
func stateWords(k rtl.Const) []word {
	out := constWords(k)
	for i := range out {
		out[i].v &^= out[i].x
	}
	return out
}

// constant returns the index of a word holding w.
func (c *compiler) constant(w word) int32 {
	i, ok := c.pool[w]
	if !ok {
		i = int32(len(c.vals))
		c.vals = append(c.vals, w)
		c.pool[w] = i
	}
	return i
}

func (c *compiler) operand(s rtl.Sig) operand {
	return c.resolved(c.res.Sig(s))
}

func (c *compiler) resolved(s rtl.Sig) operand {
	o := operand{w: int32(s.Width())}
	c.wide = max(c.wide, int(o.w+63)/64)
	at := 0
	for _, x := range s {
		for done := 0; done < x.Width; {
			n := min(64-at%64, x.Width-done)
			p := piece{dst: int32(at / 64), dsh: uint8(at % 64)}
			if x.Net == 0 {
				p.src = c.constant(constWords(x.Const.Slice(done, n))[0])
			} else {
				bit := x.Lo + done
				n = min(n, 64-bit%64)
				p.src = c.slots[c.slot[x.Net]].off + int32(bit/64)
				p.sh = uint8(bit % 64)
			}
			p.mask = mask(n)
			o.p = append(o.p, p)
			done, at = done+n, at+n
		}
	}
	return o
}

// parts cuts a resolved signal into operands of w bits.
func (c *compiler) parts(s rtl.Sig, w int) []operand {
	s = c.res.Sig(s)
	out := make([]operand, 0, s.Width()/w)
	// Cutting from the front keeps this linear in the chunks.
	var part rtl.Sig
	need := w
	for _, x := range s {
		for x.Width > 0 {
			n := min(need, x.Width)
			part = append(part, rtl.Sig{x}.Slice(0, n)...)
			x = head(rtl.Sig{x}.Slice(n, x.Width-n))
			if need -= n; need == 0 {
				out = append(out, c.resolved(part))
				part, need = nil, w
			}
		}
	}
	return out
}

func head(s rtl.Sig) rtl.Chunk {
	if len(s) == 0 {
		return rtl.Chunk{}
	}
	return s[0]
}

func (c *compiler) init(at int32, k rtl.Const, from rtl.InitFrom) {
	if from == rtl.InitDecl && c.o.FreeInit ||
		from == rtl.InitReset && c.o.FreeReset {
		return
	}
	for i, w := range stateWords(k) {
		c.vals[int(at)+i] = w
	}
}

// domain returns the domain of a clock, or -1 if the clock is constant.
func (c *compiler) domain(clock rtl.Sig, neg bool) int32 {
	b := c.res.Bit(clock.Bits()[0])
	if b.Net == 0 {
		return -1
	}
	key := domainKey{b, neg}
	if i, ok := c.domains[key]; ok {
		return i
	}
	i := int32(len(c.doms))
	s := c.slot[b.Net]
	c.doms = append(c.doms, domain{
		src: c.slots[s].off + int32(b.Bit/64), sh: uint8(b.Bit % 64),
		neg: neg, slot: s,
	})
	c.domains[key] = i
	return i
}

func (c *compiler) registers() {
	m := c.flat
	for i := 1; i < len(m.Cells); i++ {
		n := &m.Cells[i]
		switch {
		case n.Kind.Property():
			c.props = append(c.props, rtl.CellID(i))
		case n.Kind == rtl.Latch:
			c.init(c.slots[c.slot[n.Y]].off, n.Reg.Init, n.Reg.InitFrom)
		case n.Kind == rtl.Dff:
			r := n.Reg
			c.init(c.slots[c.slot[n.Y]].off, r.Init, r.InitFrom)
			x := reg{
				y: c.slot[n.Y], w: int32(m.Nets[n.Y].Width),
				d: c.operand(r.D), load: c.operand(r.Load),
				en: c.operand(r.En), rst: c.operand(r.Rst),
				value: c.operand(rtl.C(r.Value)),
				kind:  r.Reset, low: r.RstLow, gated: r.EnGatesReset,
			}
			if d := c.domain(r.Clock, r.ClockNeg); d >= 0 {
				c.doms[d].regs = append(c.doms[d].regs, int32(len(c.regs)))
			}
			c.regs = append(c.regs, x)
		case n.Kind == rtl.Mem:
			c.memory(rtl.CellID(i), n.Mem)
		}
	}
}

func (c *compiler) memory(id rtl.CellID, m *rtl.Memory) {
	x := memory{
		cell: id, depth: m.Depth, width: m.Width, words: (m.Width + 63) / 64,
	}
	x.init = make([]word, m.Depth*x.words)
	for i := range x.init {
		x.init[i] = fillWord(min(64, m.Width-i%x.words*64), rtl.X)
	}
	if m.InitFrom != rtl.InitDecl || !c.o.FreeInit {
		for _, w := range m.Init {
			copy(x.init[w.Addr*x.words:], stateWords(w.Data))
		}
	}
	idx := int32(len(c.mems))
	join := func(clock rtl.Sig, neg bool) int32 {
		d := c.domain(clock, neg)
		if d >= 0 && !slices.Contains(c.doms[d].mems, idx) {
			c.doms[d].mems = append(c.doms[d].mems, idx)
		}
		return d
	}
	for i := range m.Reads {
		r := &m.Reads[i]
		p := readPort{
			y: c.slot[r.Data], addr: c.operand(r.Addr),
			en: c.operand(r.En), rst: c.operand(r.Rst),
			value: c.operand(rtl.C(r.Value)), collide: r.Collide,
			hasEn: len(r.En) > 0, hasReset: len(r.Rst) > 0,
			domain: -1, syncClock: len(r.Clock) > 0,
		}
		if p.syncClock {
			p.domain = join(r.Clock, r.ClockNeg)
			if r.Init != "" {
				c.init(c.slots[p.y].off, r.Init, r.InitFrom())
			}
		}
		x.reads = append(x.reads, p)
	}
	for i := range m.Writes {
		w := &m.Writes[i]
		x.writes = append(x.writes, writePort{
			addr: c.operand(w.Addr), data: c.operand(w.Data),
			en: c.operand(w.En), domain: join(w.Clock, w.ClockNeg),
		})
	}
	c.mems = append(c.mems, x)
}

// cell appends the ops of a cell to ops.
func (c *compiler) cell(ops []op, id rtl.CellID) []op {
	m := c.flat
	n := &m.Cells[id]
	x := op{kind: n.Kind, signed: n.Signed, sub: n.Sub}
	if n.Y != 0 {
		x.y, x.w = c.slot[n.Y], int32(m.Nets[n.Y].Width)
	}
	switch {
	case n.Kind == rtl.Mem:
		for i := range c.mems {
			if c.mems[i].cell != id {
				continue
			}
			for j := range c.mems[i].reads {
				r := &c.mems[i].reads[j]
				if !r.syncClock {
					ops = append(ops, op{
						kind: opRead, y: r.y, idx: int32(i), a: r.addr,
						w: int32(c.mems[i].width),
					})
				}
			}
		}
		return ops
	case n.Kind == rtl.Latch:
		x.a, x.s = c.operand(n.Reg.D), c.operand(n.Reg.En)
		x.sub = n.Reg.RstLow
		if n.Reg.Reset == rtl.ResetAsync {
			x.b = c.operand(rtl.C(n.Reg.Value))
			x.c = c.operand(n.Reg.Rst)
		}
	case n.Kind == rtl.Pmux:
		x.a, x.s = c.operand(n.A), c.operand(n.S)
		x.cases = c.parts(n.B, int(x.w))
	case n.Kind == rtl.Bmux:
		x.s = c.operand(n.S)
		x.cases = c.parts(n.A, int(x.w))
	case n.Kind.Comb():
		x.a, x.b = c.operand(n.A), c.operand(n.B)
		x.c, x.s = c.operand(n.C), c.operand(n.S)
	default: // tribufs, properties and instances
		seen := map[rtl.NetID]bool{}
		n.Buses(func(_ string, s *rtl.Sig) {
			for _, b := range *s {
				if seen[b.Net] {
					continue
				}
				seen[b.Net] = true
				if c.triLeft[b.Net]--; c.triLeft[b.Net] == 0 {
					ops = append(ops, c.tri(b.Net))
				}
			}
		})
		return ops
	}
	x.wide = x.w > 64 || x.a.w > 64 || x.b.w > 64 || x.c.w > 64 ||
		x.s.w > 64
	return append(ops, x)
}

// tri returns the op that resolves all drivers of a tri net.
func (c *compiler) tri(id rtl.NetID) op {
	m := c.flat
	s := c.slot[id]
	x := op{kind: opTri, y: s, w: int32(m.Nets[id].Width)}
	add := func(at int, data rtl.Sig, en rtl.Sig) {
		x.at = append(x.at, int32(at))
		x.cases = append(x.cases, c.operand(data), c.operand(en))
	}
	for _, d := range c.drivers[id] {
		n := &m.Cells[d]
		n.Buses(func(_ string, bus *rtl.Sig) {
			at := 0
			for _, b := range *bus {
				if b.Net == id && n.Kind == rtl.Tribuf {
					add(b.Lo, n.A.Slice(at, b.Width), n.S)
				} else if b.Net == id {
					// An instance without a model may drive anything.
					add(b.Lo, rtl.C(rtl.Fill(b.Width, rtl.X)), rtl.C("1"))
				}
				at += b.Width
			}
		})
	}
	return x
}

// operands calls f for everything an op reads.
func (p *Program) operands(x *op, f func(*operand)) {
	for _, o := range []*operand{&x.a, &x.b, &x.c, &x.s} {
		f(o)
	}
	for i := range x.cases {
		f(&x.cases[i])
	}
	if x.kind == opAsync {
		f(&p.regs[x.idx].rst)
		f(&p.regs[x.idx].load)
	}
}

func (c *compiler) fanout() {
	owner := make([]int32, len(c.vals)) // slot of each word, -1 constant
	for i := range owner {
		owner[i] = -1
	}
	for i, s := range c.slots {
		for j := range (s.width + 63) / 64 {
			owner[s.off+j] = int32(i)
		}
	}
	for i := range c.ops {
		add := func(s int32) {
			o := &c.slots[s]
			if n := len(o.fan); n == 0 || o.fan[n-1] != int32(i) {
				o.fan = append(o.fan, int32(i))
			}
		}
		reads := func(x *op) {
			c.operands(x, func(o *operand) {
				for _, p := range o.p {
					if s := owner[p.src]; s >= 0 {
						add(s)
					}
				}
			})
			if x.kind == opTri && c.slots[x.y].ext >= 0 {
				add(c.slots[x.y].ext)
			}
			if x.kind == opRead {
				m := &c.mems[x.idx]
				if !slices.Contains(m.asyncs, int32(i)) {
					m.asyncs = append(m.asyncs, int32(i))
				}
			}
		}
		if x := &c.ops[i]; x.kind == opGroup {
			for j := range c.group[x.idx].ops {
				reads(&c.group[x.idx].ops[j])
			}
		} else {
			reads(x)
		}
	}
}

// clocks finds which slots can change each clock.
func (c *compiler) clocks() {
	writer := make([]int32, len(c.slots)) // op driving each slot, or -1
	drives := func(x *op, i int) {
		writer[x.y] = int32(i)
		if x.kind == rtl.Latch {
			c.latch = append(c.latch, int32(i))
		}
	}
	for i := range writer {
		writer[i] = -1
	}
	for i := range c.ops {
		x := &c.ops[i]
		switch x.kind {
		case opGroup:
			for j := range c.group[x.idx].ops {
				drives(&c.group[x.idx].ops[j], i)
			}
		case opAsync:
		default:
			drives(x, i)
		}
	}
	reads := make([][]int32, len(c.ops)) // slots per op
	for s := range c.slots {
		for _, i := range c.slots[s].fan {
			reads[i] = append(reads[i], int32(s))
		}
	}
	c.clkOf = make([][]int32, len(c.slots))
	for i := range c.doms {
		d := &c.doms[i]
		if writer[d.slot] < 0 {
			d.direct = true
			c.clkOf[d.slot] = append(c.clkOf[d.slot], int32(i))
			continue
		}
		seen := map[int32]bool{d.slot: true}
		for todo := []int32{d.slot}; len(todo) > 0; {
			s := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			w := writer[s]
			if w < 0 {
				c.clkOf[s] = append(c.clkOf[s], int32(i))
				continue
			}
			for j := range c.mems {
				if slices.Contains(c.mems[j].asyncs, w) {
					d.always = true
				}
			}
			for _, r := range reads[w] {
				if !seen[r] {
					seen[r] = true
					todo = append(todo, r)
				}
			}
		}
	}
}

// Module returns the flat module the program runs; the NetIDs and
// CellIDs of this package are its. It must not be modified.
func (p *Program) Module() *rtl.Module { return p.flat }

// Design returns the design that holds just Module, with its types.
func (p *Program) Design() *rtl.Design { return p.des }

// Net returns the net with a hierarchical name, or 0.
func (p *Program) Net(name string) rtl.NetID { return p.names[name] }

// Properties returns the assert, assume and cover cells.
func (p *Program) Properties() []rtl.CellID { return slices.Clone(p.props) }

// ErrUnsettled is returned when registers keep changing each other
// through their clocks or asynchronous resets.
var ErrUnsettled = errors.New("the design does not settle: " +
	"registers clock or reset each other in a loop")
