package cycle

import (
	"errors"
	"math/bits"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// A Machine is one run of a Program: the values of its nets and
// memories. It must not be used concurrently.
type Machine struct {
	p     *Program
	vals  []word
	pend  []word // new values of the staged slots, laid out as vals
	next  []word // captured next states, laid out as vals
	stage []int32
	isIn  []bool // per slot, whether it is in stage
	dirty []uint64
	mem   [][]word
	memIn []memInputs
	// memNew holds the memory words to be written with the staged slots.
	memNew []memWrite
	// changed: a memory is to be written, so its asynchronous reads and
	// the clocks behind them must be looked at although nothing is
	// staged.
	changed bool
	cand    []int32 // domains whose edge is not decided yet
	fire    []int32 // domains with an edge at this instant
	isCand  []bool
	fired   []bool
	before  []uint8 // clock value of a candidate before the instant
	buf     [6][]word
	steps   uint64
	// fresh: nothing has been evaluated yet, and latches do not change.
	fresh bool
}

// memInputs holds the captured inputs of one memory's ports.
type memInputs struct {
	reads  []capturedRead
	writes []capturedWrite
}

type capturedRead struct {
	addr    int   // -1 if unknown
	en, rst uint8 // 0, 1 or 2 for x
	data    []word
}

// memWrite is a new value of one machine word of a memory.
type memWrite struct {
	mem, at int
	w       word
}

type capturedWrite struct {
	addr int // -1 if unknown
	any  bool
	data []word
	en   []word
}

// New returns a machine in the power-up state. Inputs are x; nothing
// has been evaluated before the first Settle.
func (p *Program) New() *Machine {
	m := &Machine{
		p:      p,
		vals:   slices.Clone(p.vals),
		pend:   make([]word, len(p.vals)),
		next:   make([]word, len(p.vals)),
		isIn:   make([]bool, len(p.slots)),
		dirty:  make([]uint64, (len(p.ops)+63)/64),
		mem:    make([][]word, len(p.mems)),
		memIn:  make([]memInputs, len(p.mems)),
		isCand: make([]bool, len(p.doms)),
		fired:  make([]bool, len(p.doms)),
		before: make([]uint8, len(p.doms)),
	}
	for i := range m.buf {
		m.buf[i] = make([]word, p.wide)
	}
	for i := range p.mems {
		x := &p.mems[i]
		m.mem[i] = slices.Clone(x.init)
		m.memIn[i].reads = make([]capturedRead, len(x.reads))
		m.memIn[i].writes = make([]capturedWrite, len(x.writes))
		for j := range x.reads {
			m.memIn[i].reads[j].data = make([]word, x.words)
		}
		for j := range x.writes {
			w := &m.memIn[i].writes[j]
			w.data, w.en = make([]word, x.words), make([]word, x.words)
		}
	}
	m.touchAll()
	m.fresh = true
	return m
}

// Clone returns an independent copy of the machine's state.
func (m *Machine) Clone() *Machine {
	c := m.p.New()
	copy(c.vals, m.vals)
	copy(c.pend, m.pend)
	copy(c.isIn, m.isIn)
	copy(c.dirty, m.dirty)
	c.stage = slices.Clone(m.stage)
	c.memNew = slices.Clone(m.memNew)
	c.changed, c.steps, c.fresh = m.changed, m.steps, m.fresh
	for i := range m.mem {
		copy(c.mem[i], m.mem[i])
	}
	return c
}

// Program returns the program m runs.
func (m *Machine) Program() *Program { return m.p }

// Steps returns the number of operators evaluated so far, the
// deterministic measure of work a caller's budget counts (P7).
func (m *Machine) Steps() uint64 { return m.steps }

func (m *Machine) touchAll() {
	for i := range m.p.ops {
		m.dirty[i>>6] |= 1 << (i & 63)
	}
	m.changed = true
}

func (m *Machine) mark(fan []int32) {
	for _, i := range fan {
		m.dirty[i>>6] |= 1 << (i & 63)
	}
}

// input returns the slot that sets net, or -1.
func (m *Machine) input(net rtl.NetID) int32 {
	s := m.p.slot[net]
	if s >= 0 && m.p.slots[s].ext >= 0 {
		s = m.p.slots[s].ext
	}
	if s < 0 || !m.p.slots[s].input {
		return -1
	}
	return s
}

// Set changes an input port, the outside driver of an inout port, or an
// output of an instance without a model. It takes effect at the next
// Settle. ok is false if net is none of these or the width is wrong.
func (m *Machine) Set(net rtl.NetID, c rtl.Const) (ok bool) {
	s := m.input(net)
	if s < 0 || int(m.p.slots[s].width) != len(c) {
		return false
	}
	copy(m.pend[m.p.slots[s].off:], constWords(c))
	m.push(s)
	return true
}

// SetUint is Set with the low bits of v; bits above 64 are 0.
func (m *Machine) SetUint(net rtl.NetID, v uint64) (ok bool) {
	s := m.input(net)
	if s < 0 {
		return false
	}
	x := &m.p.slots[s]
	n := (x.width + 63) / 64
	clear(m.pend[x.off : x.off+n])
	m.pend[x.off].v = v & mask(int(x.width))
	m.push(s)
	return true
}

func (m *Machine) push(s int32) {
	if !m.isIn[s] {
		m.isIn[s] = true
		m.stage = append(m.stage, s)
	}
}

// SetState overwrites the value of a register or latch, for example to
// load the first state of a counterexample. net is its output. The
// change is applied at once, without a clock edge; call Settle next.
func (m *Machine) SetState(net rtl.NetID, c rtl.Const) (ok bool) {
	s := m.p.slot[net]
	if s < 0 || int(m.p.slots[s].width) != len(c) {
		return false
	}
	copy(m.vals[m.p.slots[s].off:], stateWords(c))
	m.touchAll()
	return true
}

// Get returns the value of any net.
func (m *Machine) Get(net rtl.NetID) rtl.Const {
	return m.Probe(m.p.flat.Sig(net))
}

// Probe returns the value of a signal of Program.Module.
func (m *Machine) Probe(s rtl.Sig) rtl.Const {
	w := s.Width()
	out := make([]byte, w)
	for i, b := range s.Bits() {
		b = m.p.res.Bit(b)
		v := b.Const
		if b.Net != 0 {
			x := m.vals[int(m.p.slots[m.p.slot[b.Net]].off)+b.Bit/64]
			v = bitOf(x, b.Bit%64)
		} else if v == rtl.Dash {
			v = rtl.X
		}
		out[w-1-i] = v.String()[0]
	}
	return rtl.Const(out)
}

func bitOf(x word, i int) rtl.Bit {
	v, u := x.v>>i&1, x.x>>i&1
	switch {
	case u == 0:
		return rtl.Bit(v)
	case v == 1:
		return rtl.Z
	}
	return rtl.X
}

// Uint returns the value of a net of up to 64 bits as a number; ok is
// false if a bit is x or z.
func (m *Machine) Uint(net rtl.NetID) (v uint64, ok bool) {
	if s := m.p.slot[net]; s >= 0 && m.p.slots[s].width <= 64 {
		x := m.vals[m.p.slots[s].off]
		return x.v, x.x == 0
	}
	return m.Get(net).Uint64()
}

// memory returns the index of a memory cell, or -1.
func (p *Program) memory(id rtl.CellID) int {
	return slices.IndexFunc(p.mems, func(x memory) bool {
		return x.cell == id
	})
}

// Word returns word addr of the memory cell id, "" if there is none.
func (m *Machine) Word(id rtl.CellID, addr int) rtl.Const {
	i := m.p.memory(id)
	if i < 0 || addr < 0 || addr >= m.p.mems[i].depth {
		return ""
	}
	x := &m.p.mems[i]
	return wordsConst(m.mem[i][addr*x.words:], x.width)
}

// SetWord overwrites a word of a memory, as SetState does a register.
func (m *Machine) SetWord(id rtl.CellID, addr int, c rtl.Const) (ok bool) {
	i := m.p.memory(id)
	if i < 0 || addr < 0 || addr >= m.p.mems[i].depth ||
		len(c) != m.p.mems[i].width {
		return false
	}
	copy(m.mem[i][addr*m.p.mems[i].words:], stateWords(c))
	m.touchAll()
	return true
}

func wordsConst(w []word, width int) rtl.Const {
	out := make([]byte, width)
	for i := range out {
		out[width-1-i] = bitOf(w[i/64], i%64).String()[0]
	}
	return rtl.Const(out)
}

// Property returns the enable and the condition of an assert, assume or
// cover cell in the settled state. An assert fails if en is 1 and holds
// is 0.
func (m *Machine) Property(id rtl.CellID) (en, holds rtl.Bit) {
	c := m.p.flat.Cell(id)
	return m.Probe(c.S).Bit(0), m.Probe(c.A).Bit(0)
}

// Tick sets the net clk to 1, settles, sets it to 0 and settles again:
// one cycle of a rising-edge clock. Set the inputs before it; they are
// settled first, so the edge samples them. A clock that is still x
// starts at 0. It is an error if clk is not one bit that Set can
// change.
func (m *Machine) Tick(clk rtl.NetID) error {
	s := m.input(clk)
	if s < 0 || m.p.slots[s].width != 1 {
		return errors.New("Tick: the net is no clock input")
	}
	at := m.p.slots[s].off
	if !m.isIn[s] && m.vals[at].x != 0 {
		m.SetUint(clk, 0)
	}
	if err := m.Settle(); err != nil {
		return err
	}
	m.SetUint(clk, 1)
	if err := m.Settle(); err != nil {
		return err
	}
	m.SetUint(clk, 0)
	return m.Settle()
}

// Settle applies the changes made by Set at one instant and brings the
// design to rest (see the package documentation).
func (m *Machine) Settle() error {
	if m.fresh {
		// Work the logic out from the power-up state alone first: what
		// it goes through on the way is no clock edge. Asynchronous
		// resets and latches wait for the inputs, which are still x.
		inputs := m.stage
		m.stage = nil
		m.sweep()
		m.drop()
		m.fresh = false
		m.mark(m.p.latch)
		m.stage, m.changed = inputs, true
		for i := range m.p.ops {
			if m.p.ops[i].kind == opAsync {
				m.dirty[i>>6] |= 1 << (i & 63)
			}
		}
	}
	// Every round but the first needs a register that clocks or resets
	// another; a chain through all of them, and back, fits the bound.
	for range m.p.rounds {
		if len(m.stage) == 0 && !m.changed {
			return nil
		}
		m.round()
	}
	m.drop()
	return ErrUnsettled
}

func (m *Machine) drop() {
	for _, s := range m.stage {
		m.isIn[s] = false
	}
	m.stage, m.memNew, m.changed = m.stage[:0], m.memNew[:0], false
}

// level returns 0, 1 or 2 (x or z) for a one-bit operand.
func (m *Machine) level(o *operand) uint8 {
	v, x := m.read(o)
	return uint8(v&1 | x&1<<1)
}

func (m *Machine) clock(d *domain) uint8 {
	w := m.vals[d.src]
	if w.x>>d.sh&1 != 0 {
		return 2
	}
	return uint8(w.v >> d.sh & 1)
}

func edge(d *domain, from, to uint8) bool {
	if d.neg {
		from, to = to, from
	}
	return from == 0 && to == 1
}

// round applies the staged values and everything that follows without
// another register changing; register changes are staged for the next.
func (m *Machine) round() {
	p := m.p
	m.cand, m.fire = m.cand[:0], m.fire[:0]
	candidate := func(i int32) {
		if d := &p.doms[i]; !m.isCand[i] {
			m.isCand[i] = true
			m.before[i] = m.clock(d)
			m.cand = append(m.cand, i)
			m.capture(d)
		}
	}
	for _, s := range m.stage {
		for _, i := range p.clkOf[s] {
			d := &p.doms[i]
			if !d.direct {
				candidate(i)
				continue
			}
			w := m.pend[d.src]
			to := uint8(w.v >> d.sh & 1)
			if w.x>>d.sh&1 != 0 {
				to = 2
			}
			if edge(d, m.clock(d), to) {
				m.capture(d)
				m.fire = append(m.fire, i)
			}
		}
	}
	if m.changed {
		for i := range p.doms {
			if p.doms[i].always {
				candidate(int32(i))
			}
		}
		m.changed = false
	}
	for i, w := range m.memNew {
		m.mem[w.mem][w.at] = w.w
		if i == 0 || m.memNew[i-1].mem != w.mem {
			m.mark(p.mems[w.mem].asyncs)
		}
	}
	m.memNew = m.memNew[:0]
	for _, s := range m.stage {
		x := &p.slots[s]
		n := (x.width + 63) / 64
		m.isIn[s] = false
		if a := m.vals[x.off : x.off+n]; !slices.Equal(
			a, m.pend[x.off:x.off+n]) {
			copy(a, m.pend[x.off:x.off+n])
			m.mark(x.fan)
		}
	}
	m.stage = m.stage[:0]
	m.sweep()
	for _, i := range m.cand {
		m.isCand[i] = false
		if d := &p.doms[i]; edge(d, m.before[i], m.clock(d)) {
			m.fire = append(m.fire, i)
		}
	}
	m.commit()
}

// sweep evaluates the ops that are marked, in topological order.
func (m *Machine) sweep() {
	for i := range m.dirty {
		for m.dirty[i] != 0 {
			b := bits.TrailingZeros64(m.dirty[i])
			m.dirty[i] &^= 1 << b
			m.eval(&m.p.ops[i<<6|b])
		}
	}
}

// capture computes the next state of a domain's registers from the
// settled values before the instant.
func (m *Machine) capture(d *domain) {
	p := m.p
	for _, i := range d.regs {
		r := &p.regs[i]
		y := &p.slots[r.y]
		n := (y.width + 63) / 64
		old, out := m.vals[y.off:y.off+n], m.next[y.off:y.off+n]
		en := uint8(1)
		if r.en.w > 0 {
			en = m.level(&r.en)
		}
		rst := uint8(0)
		if r.kind == rtl.ResetSync {
			rst = m.active(r)
			if r.gated {
				rst = and3(rst, en)
			}
		}
		m.readWords(&r.d, out)
		if en != 1 {
			choose(out, old, en)
		}
		if rst != 0 {
			m.readWords(&r.value, m.buf[0])
			choose(m.buf[0][:n], out, rst)
			copy(out, m.buf[0])
		}
	}
	for _, i := range d.mems {
		m.captureMem(int(i), d)
	}
}

// choose keeps a if sel is 1, makes it b if sel is 0, and merges the
// two if sel is x.
func choose(a, b []word, sel uint8) {
	switch sel {
	case 0:
		copy(a, b)
	case 2:
		for i := range a {
			a[i] = merge(a[i], b[i])
		}
	}
}

// merge keeps the bits on which a and b are the same 0 or 1.
func merge(a, b word) word {
	u := a.x | b.x | (a.v ^ b.v)
	return word{a.v &^ u, u}
}

func and3(a, b uint8) uint8 {
	switch {
	case a == 0 || b == 0:
		return 0
	case a == 1 && b == 1:
		return 1
	}
	return 2
}

// active returns the level of a reset as active high.
func (m *Machine) active(r *reg) uint8 {
	v := m.level(&r.rst)
	if r.low && v < 2 {
		v ^= 1
	}
	return v
}

func (m *Machine) address(o *operand) int {
	var a uint64
	for _, p := range o.p {
		w := m.vals[p.src]
		if w.x>>p.sh&p.mask != 0 {
			return -1
		}
		v := w.v >> p.sh & p.mask
		if p.dst > 0 && v != 0 {
			return 1 << 62 // far outside any memory
		}
		a |= v << p.dsh
	}
	return int(min(a, 1<<62))
}

func (m *Machine) captureMem(i int, d *domain) {
	x, in := &m.p.mems[i], &m.memIn[i]
	for j := range x.reads {
		r, c := &x.reads[j], &in.reads[j]
		if r.domain < 0 || &m.p.doms[r.domain] != d {
			continue
		}
		c.addr, c.en, c.rst = m.address(&r.addr), 1, 0
		if r.hasEn {
			c.en = m.level(&r.en)
		}
		if r.hasReset {
			c.rst = m.level(&r.rst)
		}
		m.load(i, c.addr, c.data)
	}
	for j := range x.writes {
		w, c := &x.writes[j], &in.writes[j]
		if w.domain < 0 || &m.p.doms[w.domain] != d {
			continue
		}
		m.readWords(&w.en, c.en)
		c.any = false
		for _, e := range c.en {
			c.any = c.any || e != word{}
		}
		if c.any {
			c.addr = m.address(&w.addr)
			m.readWords(&w.data, c.data)
		}
	}
}

// commit stages the captured states of the domains that had an edge.
func (m *Machine) commit() {
	p := m.p
	if len(m.fire) == 0 {
		return
	}
	for _, i := range m.fire {
		m.fired[i] = true
	}
	for _, i := range m.fire {
		for _, j := range p.doms[i].regs {
			r := &p.regs[j]
			y := &p.slots[r.y]
			n := (y.width + 63) / 64
			next := m.next[y.off : y.off+n]
			if r.kind == rtl.ResetAsync || r.kind == rtl.ResetLoad {
				if rst := m.active(r); rst != 0 {
					m.override(r, next, rst)
				}
			}
			copy(m.pend[y.off:], next)
			m.push(r.y)
		}
	}
	for i := range p.mems {
		m.commitMem(i)
	}
	for _, i := range m.fire {
		m.fired[i] = false
	}
}

// override applies an active or unknown asynchronous reset to q.
func (m *Machine) override(r *reg, q []word, rst uint8) {
	o := &r.value
	if r.kind == rtl.ResetLoad {
		o = &r.load
	}
	buf := m.buf[0][:len(q)]
	m.readWords(o, buf)
	choose(buf, q, rst)
	copy(q, buf)
}

func (m *Machine) commitMem(i int) {
	x, in := &m.p.mems[i], &m.memIn[i]
	fires := func(d int32) bool { return d >= 0 && m.fired[d] }
	for j := range x.reads {
		r, c := &x.reads[j], &in.reads[j]
		if !fires(r.domain) {
			continue
		}
		y := &m.p.slots[r.y]
		out := m.pend[y.off : int(y.off)+x.words]
		copy(out, c.data)
		for k := range x.writes {
			w := &in.writes[k]
			if r.collide[k] == rtl.ReadOld || !fires(x.writes[k].domain) ||
				!w.any || c.addr >= x.depth || w.addr >= x.depth {
				continue
			}
			if c.addr >= 0 && w.addr >= 0 && c.addr != w.addr {
				continue
			}
			for n := range out {
				e := w.en[n]
				if r.collide[k] == rtl.ReadX || c.addr < 0 || w.addr < 0 {
					u := out[n].x | e.v | e.x
					out[n] = word{out[n].v &^ u, u}
				} else {
					out[n] = muxBits(e, w.data[n], out[n])
				}
			}
		}
		choose(out, m.vals[y.off:int(y.off)+x.words], c.en)
		if c.rst != 0 {
			buf := m.buf[0][:x.words]
			m.readWords(&r.value, buf)
			choose(buf, out, c.rst)
			copy(out, buf)
		}
		m.push(r.y)
	}
	first := len(m.memNew)
	set := func(at int, w word) {
		if old := m.mem[i][at]; old != w {
			m.memNew = append(m.memNew, memWrite{i, at, old})
			m.mem[i][at] = w
		}
	}
	for j := range x.writes {
		w := &in.writes[j]
		if !fires(x.writes[j].domain) || !w.any || w.addr >= x.depth {
			continue
		}
		if w.addr >= 0 {
			at := w.addr * x.words
			for n := range w.en {
				set(at+n, muxBits(w.en[n], w.data[n], m.mem[i][at+n]))
			}
		} else {
			for a := 0; a < len(m.mem[i]); a += x.words {
				for n := range w.en {
					e := word{x: w.en[n].v | w.en[n].x}
					set(a+n, muxBits(e, w.data[n], m.mem[i][a+n]))
				}
			}
		}
		// Ports with different clocks have no order between them.
		for k := range j {
			v := &in.writes[k]
			d := x.writes[k].domain
			if !fires(d) || d == x.writes[j].domain || !v.any ||
				v.addr >= x.depth ||
				v.addr >= 0 && w.addr >= 0 && v.addr != w.addr {
				continue
			}
			lo, hi := 0, x.depth
			if a := max(v.addr, w.addr); a >= 0 {
				lo, hi = a, a+1
			}
			for a := lo; a < hi; a++ {
				for n := range w.en {
					u := (w.en[n].v | w.en[n].x) & (v.en[n].v | v.en[n].x)
					at := a*x.words + n
					old := m.mem[i][at]
					set(at, word{old.v &^ u, old.x | u})
				}
			}
		}
	}
	// The memory changes with the staged registers, in the next round:
	// take the writes back and keep the new values.
	for k := len(m.memNew) - 1; k >= first; k-- {
		w := &m.memNew[k]
		m.mem[i][w.at], w.w = w.w, m.mem[i][w.at]
		m.changed = true
	}
}

// muxBits is a where s is 1, b where it is 0 and their merge where it
// is x.
func muxBits(s, a, b word) word {
	g := merge(a, b)
	one, zero := s.v&^s.x, ^s.v&^s.x
	return word{
		a.v&one | b.v&zero | g.v&s.x, a.x&one | b.x&zero | g.x&s.x,
	}
}

// load reads a word of a memory; x if addr is unknown or outside.
func (m *Machine) load(i, addr int, out []word) {
	x := &m.p.mems[i]
	if addr >= 0 && addr < x.depth {
		copy(out, m.mem[i][addr*x.words:(addr+1)*x.words])
		return
	}
	for n := range out {
		out[n] = fillWord(min(64, x.width-64*n), rtl.X)
	}
}
