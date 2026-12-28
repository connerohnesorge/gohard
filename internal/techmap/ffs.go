package techmap

import (
	"cmp"
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// replace puts a literal in the place of some inputs: an input or a
// constant, perhaps one that is replaced itself.
func (n *netlist) replace(sub map[uint32]lit) {
	g := n.g
	h := newGraph(g.limit)
	m := make([]lit, len(g.n))
	m[0] = lit0
	for i := range g.n {
		m[i] = none
		if _, gone := sub[uint32(i)]; g.n[i].kind == kIn && !gone {
			h.org = g.n[i].org
			m[i] = h.input()
		}
	}
	m[0] = lit0
	for i := range g.n {
		if _, gone := sub[uint32(i)]; gone {
			l := mk(uint32(i))
			for range len(sub) + 1 {
				t, ok := sub[l.node()]
				if !ok {
					break
				}
				l = t ^ l&1
			}
			m[i] = l.onto(m)
		}
	}
	on := g.live(n.rootList())
	for i := range g.n {
		if on[i] && g.n[i].kind >= kAnd {
			m[i] = g.copyNode(h, m, i)
		}
	}
	n.move(h, m)
}

// hold makes a register keep its value for ever.
func (r *reg) hold() {
	r.d, r.en = r.q, lit1
	if r.kind == rtl.ResetSync {
		r.kind, r.rst = rtl.ResetNone, lit0
	}
}

// settle simplifies the controls of a register that are constant.
func (r *reg) settle() {
	if r.rst == lit0 {
		r.kind, r.gated, r.value, r.load = rtl.ResetNone, false, false, lit0
	}
	val := lit0.notIf(r.value)
	if r.kind == rtl.ResetSync && r.rst == lit1 {
		if !r.gated {
			r.en = lit1
		}
		r.d, r.rst, r.kind = val, lit0, rtl.ResetNone
		r.settle()
		return
	}
	stuck := !r.latch && r.clk.constant() || r.en == lit0 &&
		(r.kind != rtl.ResetSync || r.gated)
	if stuck {
		r.hold()
	}
	if r.kind == rtl.ResetLoad && r.load.constant() {
		r.kind, r.value, r.load = rtl.ResetAsync, r.load == lit1, lit0
	}
}

// constant returns the value a register always has. An unknown bit may
// take any.
func (r *reg) constant() (lit, bool) {
	v := none
	same := func(l lit) bool {
		if v == none {
			v = l
		}
		return v == l
	}
	switch r.init {
	case rtl.One:
		v = lit1
	case rtl.Zero:
		v = lit0
	}
	if r.d != r.q && (!r.d.constant() || !same(r.d)) {
		return 0, false
	}
	switch r.kind {
	case rtl.ResetLoad:
		return 0, false
	case rtl.ResetAsync, rtl.ResetSync:
		if !same(lit0.notIf(r.value)) {
			return 0, false
		}
	}
	if v == none {
		v = lit0
	}
	return v, true
}

// tidy removes the registers that are constant, equal to another or not
// used, until none is left.
func (n *netlist) tidy() {
	for {
		sub := map[uint32]lit{}
		seen := map[reg]lit{}
		for i := range n.regs {
			r := &n.regs[i]
			if r.dead {
				continue
			}
			r.settle()
			if v, ok := r.constant(); ok {
				r.dead = true
				sub[r.q.node()] = v
				continue
			}
			key := *r
			key.cell, key.bit, key.q = 0, 0, 0
			if r.d == r.q || r.latch {
				continue
			}
			if q, ok := seen[key]; ok {
				r.dead = true
				sub[r.q.node()] = q
				continue
			}
			seen[key] = r.q
		}
		n.replace(sub)
		if !n.unused() && len(sub) == 0 {
			return
		}
	}
}

// unused marks the registers and memory blocks that no output or other
// block needs.
func (n *netlist) unused() bool {
	g := n.g
	owner := map[uint32]int{} // regs from 0, blocks from -1 down
	for i := range n.regs {
		if !n.regs[i].dead {
			owner[n.regs[i].q.node()] = i
		}
	}
	keep := make([]bool, len(n.blocks))
	var work []lit
	for _, o := range n.outs {
		work = append(work, o...)
	}
	need := func(i int) {
		if keep[i] {
			return
		}
		keep[i] = true
		for _, p := range n.blocks[i].pins {
			if p.dir == rtl.In {
				work = append(work, p.bits...)
			}
		}
	}
	for i, b := range n.blocks {
		pure := n.pure(b.of)
		if !pure {
			need(i)
			continue
		}
		for _, p := range b.pins {
			if p.dir != rtl.Out {
				continue
			}
			for _, l := range p.bits {
				if l != none {
					owner[l.node()] = -1 - i
				}
			}
		}
	}
	on := make([]bool, len(g.n))
	used := make([]bool, len(n.regs))
	for len(work) > 0 {
		l := work[len(work)-1]
		work = work[:len(work)-1]
		if on[l>>1] {
			continue
		}
		on[l>>1] = true
		x := &g.n[l>>1]
		switch x.kind {
		case kCarry:
			work = append(work, x.a, x.b, x.c)
		case kAnd:
			work = append(work, x.a, x.b)
		case kIn:
			i, ok := owner[l.node()]
			if ok && i < 0 {
				need(-1 - i)
			} else if ok {
				used[i] = true
				r := &n.regs[i]
				work = append(work, r.d, r.en, r.rst)
				if !r.latch {
					work = append(work, r.clk)
				}
				if r.kind == rtl.ResetLoad {
					work = append(work, r.load)
				}
			}
		}
	}
	gone := false
	for i := range n.regs {
		if r := &n.regs[i]; !r.dead && !used[i] {
			r.dead, gone = true, true
		}
	}
	k := 0
	for i := range n.blocks {
		if keep[i] {
			n.blocks[k] = n.blocks[i]
			k++
		}
	}
	gone = gone || k < len(n.blocks)
	n.blocks = n.blocks[:k]
	return gone
}

// A finder looks for the ways in which a register keeps its value.
type finder struct {
	g    *graph
	q    lit
	left int
}

// path looks for q in the and-or tree under l. cond holds what must be 1
// for the way there to be open, off what must be 0 for nothing else to
// come through. It returns l without q, given that the way is closed.
func (f *finder) path(l lit, cond, off []lit) (
	rest lit, hold []lit, ok bool,
) {
	if f.left--; f.left < 0 {
		return 0, nil, false
	}
	if l == f.q {
		for _, x := range off {
			if !f.zero(x, cond, 6) {
				return 0, nil, false
			}
		}
		return lit0, slices.Clone(cond), true
	}
	if !f.g.isAnd(l) || !f.above(l.node()) {
		return 0, nil, false
	}
	n := f.g.n[l>>1]
	for _, s := range [2][2]lit{{n.a, n.b}, {n.b, n.a}} {
		x, y := s[0], s[1]
		if !l.neg() {
			r, h, ok := f.path(x, append(slices.Clip(cond), y),
				off)
			if ok {
				return f.g.and(r, y), h, true
			}
			continue
		}
		r, h, ok := f.path(x.not(), cond,
			append(slices.Clip(off), y.not()))
		if !ok {
			continue
		}
		y = y.not()
		if r == lit0 {
			// Where the way was open any value will do: y need not say
			// that it is closed.
			y = f.open(y, h[len(cond):], cond)
		}
		return f.g.or(r, y), h, true
	}
	return 0, nil, false
}

// above reports whether q can be under node i: it comes before it.
func (f *finder) above(i uint32) bool { return i > f.q.node() }

// open drops from the conjunction y a factor that only says that not all
// of way are 1.
func (f *finder) open(y lit, way, _ []lit) lit {
	ys := f.factors(y, nil)
	for i, x := range ys {
		if !slices.Contains(way, x.not()) {
			continue
		}
		others := true
		for _, w := range way {
			// x itself does not count, as it goes: a way that needs both
			// x and its inverse is never open.
			others = others && (w == x.not() ||
				w != x && slices.Contains(ys, w))
		}
		if others {
			r := lit1
			for k, z := range ys {
				if k != i {
					r = f.g.and(r, z)
				}
			}
			return r
		}
	}
	return y
}

func (f *finder) factors(l lit, out []lit) []lit {
	if l.neg() || !f.g.isAnd(l) || len(out) > 16 {
		return append(out, l)
	}
	n := f.g.n[l>>1]
	return f.factors(n.b, f.factors(n.a, out))
}

// zero reports whether l must be 0 if all of cond are 1.
func (f *finder) zero(l lit, cond []lit, depth int) bool {
	if f.left--; f.left < 0 || depth == 0 {
		return false
	}
	for _, c := range cond {
		if f.implies(c, l.not(), 4) {
			return true
		}
	}
	if !f.g.isAnd(l) {
		return false
	}
	n := f.g.n[l>>1]
	if l.neg() {
		return f.zero(n.a.not(), cond, depth-1) &&
			f.zero(n.b.not(), cond, depth-1)
	}
	return f.zero(n.a, cond, depth-1) || f.zero(n.b, cond, depth-1)
}

// implies reports whether l is a factor of c.
func (f *finder) implies(c, l lit, depth int) bool {
	if c == l {
		return true
	}
	if f.left--; f.left < 0 || depth == 0 || c.neg() || !f.g.isAnd(c) {
		return false
	}
	n := f.g.n[c>>1]
	return f.implies(n.a, l, depth-1) || f.implies(n.b, l, depth-1)
}

// enables gives registers that sometimes load their own value a clock
// enable instead, if at least few of them can share it.
func (n *netlist) enables(few int) {
	type key struct{ clk, en, rst, hold lit }
	type change struct {
		reg  int
		d    lit
		hold lit
	}
	by := map[key][]change{}
	var keys []key
	for i := range n.regs {
		r := &n.regs[i]
		if r.dead || r.latch {
			continue
		}
		hold, d := lit0, r.d
		for range 8 {
			f := finder{g: n.g, q: r.q, left: 400}
			rest, h, ok := f.path(d, nil, nil)
			if !ok {
				break
			}
			slices.Sort(h)
			d = rest
			hold = n.g.or(hold, tree(slices.Compact(h), n.g.and, lit1))
		}
		if hold == lit0 {
			continue
		}
		k := key{r.clk, r.en, r.rst, hold}
		if by[k] == nil {
			keys = append(keys, k)
		}
		by[k] = append(by[k], change{i, d, hold})
	}
	for _, k := range keys {
		if len(by[k]) < few {
			continue
		}
		for _, c := range by[k] {
			r := &n.regs[c.reg]
			if r.gated {
				r.rst, r.gated = n.g.and(r.rst, r.en), false
			}
			r.d, r.en = c.d, n.g.and(r.en, c.hold.not())
		}
	}
}

// resets moves a factor that at least few registers share from their
// data to a synchronous reset or set.
func (n *netlist) resets(few int) {
	type key struct{ clk, en, off lit }
	by := map[key][]int{}
	var keys []key
	f := finder{g: n.g}
	factors := func(r *reg) []lit {
		// d is a product, or the inverse of one.
		return f.factors(r.d&^1, nil)
	}
	free := func(r *reg) bool {
		return !r.dead && !r.latch && r.kind == rtl.ResetNone &&
			n.g.isAnd(r.d)
	}
	for i := range n.regs {
		if r := &n.regs[i]; free(r) {
			for _, x := range factors(r) {
				k := key{r.clk, r.en, x}
				if by[k] == nil {
					keys = append(keys, k)
				}
				by[k] = append(by[k], i)
			}
		}
	}
	keys = slices.DeleteFunc(keys, func(k key) bool {
		return len(by[k]) < few
	})
	slices.SortFunc(keys, func(a, b key) int {
		return cmp.Or(cmp.Compare(len(by[b]), len(by[a])),
			cmp.Compare(a.off, b.off), cmp.Compare(a.clk, b.clk),
			cmp.Compare(a.en, b.en))
	})
	for _, k := range keys {
		var on []int
		for _, i := range by[k] {
			if free(&n.regs[i]) &&
				slices.Contains(factors(&n.regs[i]), k.off) {
				on = append(on, i)
			}
		}
		if len(on) < few {
			continue
		}
		for _, i := range on {
			r := &n.regs[i]
			d := lit1
			for _, x := range factors(r) {
				if x != k.off {
					d = n.g.and(d, x)
				}
			}
			r.value = r.d.neg()
			r.d = d.notIf(r.value)
			r.rst, r.kind, r.gated = k.off.not(), rtl.ResetSync, true
		}
	}
}

// legalize rewrites the registers into what the cells can do.
func (n *netlist) legalize() {
	flip := map[uint32]lit{}
	i := 0
	for i < len(n.regs) { // asyncLoad adds registers
		n.legalizeReg(i)
		i++
	}
	// The cells start at 0: a register that must start at 1 holds the
	// inverse.
	for i := range n.regs {
		r := &n.regs[i]
		if r.dead || r.latch || r.init != rtl.One {
			continue
		}
		n.g.org = int32(r.cell)
		q := n.g.input()
		flip[r.q.node()] = q.not()
		r.q, r.init, r.inv = q, rtl.Zero, true
		r.d, r.value = r.d.not(), !r.value
	}
	if len(flip) > 0 {
		n.replace(flip)
	}
}

// legalizeReg gives register i a reset that the cells have.
func (n *netlist) legalizeReg(i int) {
	r := &n.regs[i]
	if r.dead {
		return
	}
	if r.latch {
		if r.kind == rtl.ResetLoad {
			r.d = n.g.mux(r.rst, r.d, r.load)
			r.en = n.g.or(r.en, r.rst)
			r.kind, r.rst, r.load = rtl.ResetNone, lit0, lit0
		}
		return
	}
	if r.kind == rtl.ResetLoad {
		n.asyncLoad(i)
		r = &n.regs[i]
	}
	if r.kind == rtl.ResetSync && !r.gated && r.en != lit1 {
		r.en = n.g.or(r.en, r.rst)
	}
	r.gated = r.kind == rtl.ResetSync
}

// asyncLoad makes a register with an asynchronous load of two with a
// reset and a set, and a latch that knows which of them acted last.
func (n *netlist) asyncLoad(i int) {
	r := n.regs[i]
	g := n.g
	g.org = int32(r.cell)
	set, clr := g.and(r.rst, r.load), g.and(r.rst, r.load.not())
	one, sel := r, r
	r.kind, r.rst, r.value, r.load = rtl.ResetAsync, clr, false, lit0
	r.q = g.input()
	one.kind, one.rst, one.value, one.load = r.kind, set, true, lit0
	one.q = g.input()
	sel.latch, sel.q, sel.clk = true, g.input(), lit0
	sel.d, sel.en = set, g.or(set, clr)
	sel.kind, sel.rst, sel.load, sel.gated = rtl.ResetNone, lit0, lit0, false
	sel.init = rtl.X
	old := n.regs[i].q
	n.regs[i] = r
	n.regs = append(n.regs, one, sel)
	n.subst(old, g.mux(sel.q, r.q, one.q))
}

// subst replaces the input old by the literal l, which may be logic but
// must not depend on old.
func (n *netlist) subst(old, l lit) {
	n.defs = map[uint32]lit{old.node(): l}
	if err := n.close(); err != nil && n.err == nil {
		n.err = err
	}
}

// A regBit names a register before the logic is optimized.
type regBit struct {
	cell rtl.CellID
	bit  int
}

// fold gives registers of legalize that have an enable, those of which
// or all, logic that loads the old value instead.
func (n *netlist) fold(which map[regBit]bool, all bool) {
	for i := range n.regs {
		r := &n.regs[i]
		if en, ok := n.foldable(r); ok &&
			(all || which[regBit{r.cell, r.bit}]) {
			r.d, r.en = n.g.mux(en, r.q, r.d), lit1
		}
	}
}

// foldable returns when r loads its data, not counting a reset. ok is
// false for a register that has no enable or one that a reset needs too:
// without it the reset would act at more times.
func (n *netlist) foldable(r *reg) (en lit, ok bool) {
	if r.dead || r.latch || r.en == lit1 {
		return 0, false
	}
	if r.kind != rtl.ResetSync {
		return r.en, true
	}
	if r.en == r.rst {
		return lit0, true
	}
	f := finder{g: n.g}
	off := lit1
	for _, x := range f.factors(r.en.not(), nil) {
		if x == r.rst.not() {
			ok = true
		} else {
			off = n.g.and(off, x)
		}
	}
	return off.not(), ok
}

// late returns the registers whose enables are the latest nets of all
// that registers and blocks read.
func (n *netlist) late(c *cover) [][]regBit {
	by := map[lit][]regBit{}
	var keys []lit
	t := c.latest()
	for i := range n.regs {
		r := &n.regs[i]
		if r.dead || r.latch || r.en.constant() ||
			c.arr[r.en.node()] < t {
			continue
		}
		if by[r.en] == nil {
			keys = append(keys, r.en)
		}
		by[r.en] = append(by[r.en], regBit{r.cell, r.bit})
	}
	var out [][]regBit
	for _, k := range keys {
		out = append(out, by[k])
	}
	return out
}
