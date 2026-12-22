package techmap

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

// An emitter writes a netlist and its cover as primitives.
type emitter struct {
	n   *netlist
	c   *cover
	lib *library40
	b   *rtl.Builder
	out *rtl.Module
	// pos and neg are the nets that carry a node and its inverse.
	pos, neg []rtl.SigBit
	hard     []uint8 // 1: something that is no LUT reads it, 2: inverted
	name     []lit   // what the names below stand for
	names    []string
	nets     []rtl.NetID // that have the names
	next     []uint32    // the carry node that goes on from this one
	made     map[lit]bool
	leave    []bool // the last carry of a chain needs a LUT to leave it
}

var noBit = rtl.SigBit{Net: -1}

func bitSig(b rtl.SigBit) rtl.Sig { return rtl.FromBits([]rtl.SigBit{b}) }

func bitName(n *rtl.Net, k int) string {
	if n.Width == 1 {
		return n.Name
	}
	return n.Name + "[" + strconv.Itoa(k) + "]"
}

func emit(n *netlist, c *cover, lib *library40) *rtl.Design {
	m := n.m
	out := rtl.NewModule(m.Name)
	out.Library, out.Entity, out.Arch = m.Library, m.Entity, m.Arch
	out.Generics, out.Meta = m.Generics, m.Meta
	out.Nets = slices.Clone(m.Nets)
	out.Ports = slices.Clone(m.Ports)
	d := &rtl.Design{
		Top: n.d.Top, Files: n.d.Files, Types: n.d.Types,
		Modules: []*rtl.Module{out},
	}
	e := emitter{
		n: n, c: c, lib: lib, out: out,
		b:    rtl.NewBuilder(d, out),
		pos:  slices.Repeat([]rtl.SigBit{noBit}, len(n.g.n)),
		neg:  slices.Repeat([]rtl.SigBit{noBit}, len(n.g.n)),
		made: map[lit]bool{},
	}
	e.pos[0] = rtl.SigBit{Const: rtl.Zero}
	e.neg[0] = rtl.SigBit{Const: rtl.One}
	e.demand()
	e.exits()
	e.label()
	e.inputs()
	e.logic()
	e.state()
	e.finish(d)
	return d
}

// demand finds which polarities the cells other than LUTs read.
func (e *emitter) demand() {
	g := e.n.g
	e.hard = make([]uint8, len(g.n))
	e.next = make([]uint32, len(g.n))
	need := func(l lit) { e.hard[l>>1] |= 1 << (l & 1) }
	e.n.roots(func(l *lit) { need(*l) })
	for i := range g.n {
		if n := &g.n[i]; n.kind == kCarry && e.c.ref[i] > 0 {
			need(n.a)
			need(n.b)
			need(n.c)
			e.next[n.c>>1] = uint32(i)
		}
	}
}

// exits finds the chain ends that a LUT of their own must bring out: a
// carry reaches only one LUT, at I3. nextpnr would add it too, but its
// net would have no source.
func (e *emitter) exits() {
	g := e.n.g
	e.leave = make([]bool, len(g.n))
	direct := make([]bool, len(g.n))
	for i := range g.n {
		if e.c.ref[i] == 0 || g.n[i].kind != kAnd {
			continue
		}
		at3 := false
		for _, l := range e.c.cuts[i][e.c.best[i]].leaves() {
			if g.n[l].kind != kCarry {
				continue
			}
			e.leave[l] = e.leave[l] || at3 || direct[l]
			direct[l], at3 = true, true
		}
	}
	for i := range e.leave {
		if g.n[i].kind == kCarry {
			e.leave[i] = e.next[i] == 0 && (e.leave[i] ||
				e.hard[i]&1 != 0 || e.hard[i] != 0 && direct[i])
		}
	}
}

// label gives nodes the names of the nets of the design that they carry.
func (e *emitter) label() {
	e.names = make([]string, len(e.n.g.n))
	e.name = make([]lit, len(e.n.g.n))
	e.nets = make([]rtl.NetID, len(e.n.g.n))
	better := func(a, b string) bool {
		ga, gb := strings.Contains(a, "$"), strings.Contains(b, "$")
		if ga != gb {
			return gb
		}
		return len(a) < len(b) || len(a) == len(b) && a < b
	}
	for i := range e.n.val {
		n := &e.n.m.Nets[i]
		for k, l := range e.n.val[i] {
			if l == none || l.constant() || !l.known() {
				continue
			}
			s := bitName(n, k)
			if at := l.node(); e.names[at] == "" ||
				better(s, e.names[at]) {
				e.names[at], e.name[at] = s, l
				e.nets[at] = rtl.NetID(i)
			}
		}
	}
}

// at sets the builder to node i, made from the given cells, and returns
// a name for it.
func (e *emitter) at(i uint32, orgs []int32) string {
	m := e.n.m
	e.b.Srcs, e.b.Scope = nil, ""
	for k, o := range orgs {
		c := &m.Cells[o]
		if k == 0 {
			e.b.Scope = c.Scope
		}
		e.b.Srcs = rtl.MergeSrcs(e.b.Srcs, c.Srcs)
	}
	if e.names[i] != "" {
		if len(e.b.Srcs) == 0 {
			// An inverter: where the net is declared.
			e.b.Srcs = m.Nets[e.nets[i]].Srcs
		}
		return e.names[i]
	}
	if len(orgs) > 0 && m.Cells[orgs[0]].Name != "" {
		return strings.TrimPrefix(m.Cells[orgs[0]].Name, "$")
	}
	return "n"
}

// cell adds a primitive; the first connection is its output. It returns
// the bit that this drives.
func (e *emitter) cell(of, kind, name string, orgs []int32,
	params []rtl.Param, conns ...rtl.Conn,
) rtl.SigBit {
	q := e.b.Net("$"+kind+"$"+name, 1)
	conns[0].Dir, conns[0].Sig = rtl.Out, e.out.Sig(q)
	e.fill(of, "$cell$"+kind+"$"+name, orgs, params, conns)
	return rtl.SigBit{Net: q}
}

func (e *emitter) fill(of, name string, orgs []int32, params []rtl.Param,
	conns []rtl.Conn,
) {
	slices.SortFunc(conns, func(a, b rtl.Conn) int {
		return strings.Compare(a.Port, b.Port)
	})
	id := e.b.Instance(name, rtl.Instance{
		Of: e.lib.use(of), Params: params, Conns: conns,
	})
	var scopes []string
	for _, o := range orgs {
		if s := e.n.m.Cells[o].Scope; !slices.Contains(scopes, s) {
			scopes = append(scopes, s)
		}
	}
	if len(scopes) > 1 {
		slices.Sort(scopes)
		e.out.Cells[id].SetAttr("paths", strings.Join(scopes, " "))
	}
}

func (e *emitter) inputs() {
	for _, p := range e.n.m.Ports {
		if p.Dir == rtl.In {
			for k, l := range e.n.val[p.Net] {
				if l != none {
					e.pos[l>>1] = rtl.SigBit{Net: p.Net, Bit: k}
				}
			}
		}
	}
	for i := range e.n.blocks {
		b := &e.n.blocks[i]
		c := &e.n.m.Cells[b.cell]
		for _, p := range b.pins {
			if p.dir != rtl.Out {
				continue
			}
			net, _ := e.n.m.Whole(conn(c.Inst, p.name))
			for k, l := range p.bits {
				if l != none {
					e.pos[l>>1] = rtl.SigBit{Net: net, Bit: k}
				}
			}
		}
	}
	for i := range e.n.regs {
		r := &e.n.regs[i]
		if r.dead {
			continue
		}
		q := r.q.node()
		name := e.at(q, []int32{int32(r.cell)})
		if e.names[q] != "" && e.name[q].neg() {
			name += "$n"
		}
		e.pos[q] = rtl.SigBit{Net: e.b.Net("$q$"+name, 1)}
	}
}

func conn(n *rtl.Instance, port string) rtl.Sig {
	for _, c := range n.Conns {
		if c.Port == port {
			return c.Sig
		}
	}
	return nil
}

// get returns a net that carries l, with an inverter if there must be
// one.
func (e *emitter) get(l lit) rtl.SigBit {
	i := l.node()
	of, other := e.pos, e.neg
	if l.neg() {
		of, other = other, of
	}
	if of[i] == noBit {
		if other[i] == noBit {
			// Nothing drives it: a dead output of a block.
			return rtl.SigBit{Const: rtl.Zero}
		}
		orgs := []int32{e.n.g.n[i].org}
		name := e.at(i, orgs) + "$n"
		of[i] = e.cell("SB_LUT4", "lut", name, orgs, lutInit(0x00ff),
			rtl.Conn{Port: "O"}, zeroPin("I0"), zeroPin("I1"),
			zeroPin("I2"),
			rtl.Conn{Port: "I3", Sig: bitSig(other[i])})
	}
	return of[i]
}

func zeroPin(p string) rtl.Conn { return rtl.Conn{Port: p, Sig: rtl.C("0")} }

func lutInit(t table) []rtl.Param {
	return []rtl.Param{{
		Name: "LUT_INIT", Kind: rtl.ParamBits,
		Bits: rtl.Uint(16, uint64(t)),
	}}
}

func (e *emitter) logic() {
	g := e.n.g
	for i := range g.n {
		if e.c.ref[i] == 0 {
			continue
		}
		switch g.n[i].kind {
		case kAnd:
			e.lut(uint32(i))
		case kCarry:
			e.carry(uint32(i))
		}
	}
}

// covered returns the cells whose logic the LUT of node i holds, that of
// its output first.
func (e *emitter) covered(i uint32, k *cut) []int32 {
	g := e.n.g
	out := []int32{g.n[i].org}
	stack, seen := []uint32{i}, map[uint32]bool{}
	for len(stack) > 0 {
		x := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[x] || k.has(x) || g.n[x].kind != kAnd {
			continue
		}
		seen[x] = true
		if o := g.n[x].org; !slices.Contains(out, o) {
			out = append(out, o)
		}
		stack = append(stack, g.n[x].b.node(), g.n[x].a.node())
	}
	slices.SortFunc(out[1:], func(a, b int32) int {
		return strings.Compare(e.n.m.Cells[a].Name, e.n.m.Cells[b].Name)
	})
	return out
}

func (e *emitter) lut(i uint32) {
	k := &e.c.cuts[i][e.c.best[i]]
	orgs := e.covered(i, k)
	inv := e.hard[i] == 2
	if e.hard[i] == 0 && e.names[i] != "" {
		inv = e.name[i].neg()
	}
	var pin [4]int // the leaf at each pin, -1: none, -2: a constant
	var from [4]lit
	e.place(k, &pin, &from)
	t := table(0)
	for v := range 16 {
		at := 0
		for p, leaf := range pin {
			if leaf >= 0 && (v>>p&1 != 0) != from[p].neg() {
				at |= 1 << leaf
			}
		}
		if k.t>>at&1 != 0 {
			t |= 1 << v
		}
	}
	conns := []rtl.Conn{{Port: "O"}}
	for p := range pin {
		port := "I" + string(rune('0'+p))
		if pin[p] == -1 {
			conns = append(conns, zeroPin(port))
			continue
		}
		conns = append(conns, rtl.Conn{
			Port: port, Sig: bitSig(e.get(from[p])),
		})
	}
	name := e.at(i, orgs)
	if e.names[i] != "" && e.name[i].neg() != inv {
		name += "$n"
	}
	bit := e.cell("SB_LUT4", "lut", name, orgs, lutInit(t.notIf(inv)),
		conns...)
	if inv {
		e.neg[i] = bit
	} else {
		e.pos[i] = bit
	}
}

// place chooses the pin of each leaf: beside a carry cell those that
// they share, else the last arrival at the fastest pin, I3.
func (e *emitter) place(k *cut, pin *[4]int, from *[4]lit) {
	g := e.n.g
	*pin = [4]int{-1, -1, -1, -1}
	ls := k.leaves()
	source := func(j int) lit {
		// A leaf that exists only inverted is read so.
		l := mk(ls[j])
		if e.pos[ls[j]] == noBit && e.neg[ls[j]] != noBit {
			return l.not()
		}
		return l
	}
	put := func(p, j int, l lit) { pin[p], from[p] = j, l }
	if c := e.beside(k); c != 0 {
		n := &g.n[c]
		for p, l := range [2]lit{n.a, n.b} {
			if l.constant() {
				pin[p+1], from[p+1] = -2, l
			}
		}
		for j, l := range ls {
			switch l {
			case n.c.node():
				put(3, j, mk(l))
			case n.a.node():
				put(1, j, n.a)
			case n.b.node():
				put(2, j, n.b)
			default:
				put(0, j, source(j))
			}
		}
		return
	}
	order := make([]int, len(ls))
	for j := range order {
		order[j] = j
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return int(e.c.from(ls[a]) - e.c.from(ls[b]))
	})
	// A carry reaches a LUT only at I3.
	for j, l := range ls {
		if g.n[l].kind == kCarry {
			k := slices.Index(order, j)
			order = append(slices.Delete(order, k, k+1), j)
			break
		}
	}
	for p, j := range order {
		put(4-len(order)+p, j, source(j))
	}
}

// beside returns a carry node whose cell can share its inputs with a LUT
// with this cut, 0 if there is none.
func (e *emitter) beside(k *cut) uint32 {
	for _, l := range k.leaves() {
		if e.n.g.n[l].kind == kCarry && e.next[l] != 0 &&
			e.n.g.fits(k, e.next[l]) {
			return e.next[l]
		}
	}
	return 0
}

// carry adds the SB_CARRY of node i. A carry output reaches only the
// next cell of its chain, so a node with two of them needs the whole
// chain twice.
func (e *emitter) carry(i uint32) {
	g := e.n.g
	n := &g.n[i]
	ci := e.pos[n.c>>1]
	if g.n[n.c>>1].kind != kCarry {
		ci = e.get(n.c)
	} else {
		if e.made[n.c] {
			ci = e.chain(n.c.node())
		}
		e.made[n.c] = true
	}
	e.pos[i] = e.oneCarry(i, ci)
	if e.leave[i] {
		orgs := []int32{n.org}
		e.pos[i] = e.cell("SB_LUT4", "lut", e.at(i, orgs), orgs,
			lutInit(0xff00), rtl.Conn{Port: "O"}, zeroPin("I0"),
			zeroPin("I1"), zeroPin("I2"),
			rtl.Conn{Port: "I3", Sig: bitSig(e.pos[i])})
	}
}

func (e *emitter) oneCarry(i uint32, ci rtl.SigBit) rtl.SigBit {
	n := &e.n.g.n[i]
	orgs := []int32{n.org}
	i0, i1 := e.get(n.a), e.get(n.b)
	return e.cell("SB_CARRY", "carry", e.at(i, orgs), orgs, nil,
		rtl.Conn{Port: "CO"}, rtl.Conn{Port: "I0", Sig: bitSig(i0)},
		rtl.Conn{Port: "I1", Sig: bitSig(i1)},
		rtl.Conn{Port: "CI", Sig: bitSig(ci)})
}

// chain builds the carries up to node i once more.
func (e *emitter) chain(i uint32) rtl.SigBit {
	g := e.n.g
	var up []uint32
	for g.n[i].kind == kCarry {
		up = append(up, i)
		i = g.n[i].c.node()
	}
	ci := e.get(g.n[up[len(up)-1]].c)
	for _, k := range slices.Backward(up) {
		ci = e.oneCarry(k, ci)
	}
	return ci
}

func (e *emitter) state() {
	in := func(port string, l lit) rtl.Conn {
		return rtl.Conn{Port: port, Sig: bitSig(e.get(l))}
	}
	for i := range e.n.regs {
		r := &e.n.regs[i]
		if r.dead {
			continue
		}
		orgs := []int32{int32(r.cell)}
		q := e.pos[r.q>>1]
		name := strings.TrimPrefix(e.out.Nets[q.Net].Name, "$q$")
		var conns []rtl.Conn
		of, kind := "SB_LUT4", "$cell$latch$"
		var params []rtl.Param
		if r.latch {
			// q = I3 ? value : I2 ? I1 : q
			t := varTable[2]&varTable[1] | ^varTable[2]&varTable[0]
			t &^= varTable[3]
			if r.value {
				t |= varTable[3]
			}
			params = lutInit(t)
			conns = []rtl.Conn{
				{Port: "O", Dir: rtl.Out, Sig: bitSig(q)},
				{Port: "I0", Sig: bitSig(q)},
				in("I1", r.d), in("I2", r.en), in("I3", r.rst),
			}
		} else {
			kind = "$cell$dff$"
			of = ice40.DFF(r.clk.neg(), r.en != lit1, r.kind, r.value)
			conns = []rtl.Conn{
				{Port: "Q", Dir: rtl.Out, Sig: bitSig(q)},
				in("C", r.clk&^1), in("D", r.d),
			}
			if r.en != lit1 {
				conns = append(conns, in("E", r.en))
			}
			if r.kind != rtl.ResetNone {
				pin := "R"
				if r.value {
					pin = "S"
				}
				conns = append(conns, in(pin, r.rst))
			}
		}
		// The inverters above moved the builder.
		e.at(r.q.node(), orgs)
		e.fill(of, kind+name, orgs, params, conns)
	}
	for i := range e.n.blocks {
		e.block(&e.n.blocks[i])
	}
}

// bits returns the nets that carry w, if they all exist.
func (e *emitter) bits(w word) (rtl.Sig, bool) {
	out := make([]rtl.SigBit, len(w))
	for i, l := range w {
		if l == none || !l.known() {
			return nil, false
		}
		of := e.pos
		if l.neg() {
			of = e.neg
		}
		if out[i] = of[l>>1]; out[i] == noBit {
			return nil, false
		}
	}
	return rtl.FromBits(out), true
}

func (e *emitter) block(b *block) {
	old := e.n.m.Cells[b.cell]
	n := *old.Inst
	n.Conns = slices.Clone(n.Conns)
	for i := range n.Conns {
		if n.Conns[i].Dir != rtl.In {
			continue
		}
		for _, p := range b.pins {
			if p.name != n.Conns[i].Port {
				continue
			}
			s := make([]rtl.SigBit, len(p.bits))
			for k, l := range p.bits {
				s[k] = e.get(l)
			}
			n.Conns[i].Sig = rtl.FromBits(s)
		}
	}
	old.Inst, old.Name = &n, e.b.Name(old.Name)
	e.lib.use(n.Of)
	e.out.AddCell(old)
}

// finish joins the nets of the design to what drives them now.
func (e *emitter) finish(d *rtl.Design) {
	m, out := e.n.m, e.out
	driven := make([]bool, len(m.Nets))
	for i, p := range m.Ports {
		driven[p.Net] = true
		if p.Dir != rtl.Out {
			continue
		}
		s := make([]rtl.SigBit, 0, m.Nets[p.Net].Width)
		for _, l := range e.n.outs[i] {
			s = append(s, e.get(l))
		}
		if v := rtl.FromBits(s); !v.Same(m.Sig(p.Net)) {
			out.Nets[p.Net].Assign = v
		} // else a cell of the design drives the port itself
	}
	for i := range e.n.blocks {
		for _, c := range m.Cells[e.n.blocks[i].cell].Inst.Conns {
			if c.Dir != rtl.In {
				for _, x := range c.Sig {
					driven[x.Net] = true
				}
			}
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		if driven[i] || m.Nets[i].Name == "" {
			continue
		}
		out.Nets[i].Assign, out.Nets[i].Tri = nil, false
		s, ok := e.bits(e.n.val[i])
		if !ok || len(e.n.val[i]) == 0 {
			out.RemoveNet(rtl.NetID(i))
			continue
		}
		out.Nets[i].Assign = s
	}
	for _, a := range m.Aliases {
		ok := true
		for _, x := range a.Sig {
			ok = ok && (x.Net == 0 || out.Nets[x.Net].Name != "")
		}
		if ok {
			out.Aliases = append(out.Aliases, a)
		}
	}
	have := map[string]bool{}
	for i := range out.Cells {
		if out.Cells[i].Inst != nil {
			have[out.Cells[i].Inst.Of] = true
		}
	}
	var used []string
	for n := range have {
		used = append(used, n)
	}
	slices.Sort(used)
	for _, n := range used {
		if o := e.n.d.Module(n); o != nil {
			d.Modules = append(d.Modules, o)
		} else if p := ice40.Primitive(n); p != nil {
			if n == "SB_IO" {
				// The pads of the mapper leave the unused pins open.
				p = ice40.Pad()
			}
			d.Modules = append(d.Modules, p)
		}
	}
}
