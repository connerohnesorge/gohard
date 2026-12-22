package techmap

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/gates"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

var errNoDSP = errors.New("the device has no multiplier blocks")

const (
	macBlocks = 8  // of the UP5K
	macSmall  = 11 // bits of a product that is not worth a block
)

// A dspMapper turns multiplications into SB_MAC16.
type dspMapper struct {
	d    *rtl.Design
	m    *rtl.Module
	b    *rtl.Builder
	lib  *library40
	res  *rtl.Resolver
	by   map[rtl.NetID]rtl.CellID // the cell that drives a net
	uses map[rtl.SigBit]readers
	left int // blocks
}

// readers counts the cells that read a bit; last is the latest one.
type readers struct{ n, last int }

// multipliers maps the multiplications of the flat design d, which it
// changes: the widest first, until the blocks of the device are used.
func multipliers(d *rtl.Design, lib *library40) {
	x := dspMapper{
		d: d, m: d.Module(d.Top), lib: lib, left: macBlocks,
	}
	var ids []rtl.CellID
	for _, id := range gates.ByName(x.m) {
		if k := x.m.Cells[id].Kind; k == rtl.Mul || k == rtl.Macc {
			ids = append(ids, id)
		}
	}
	slices.SortStableFunc(ids, func(a, b rtl.CellID) int {
		return cmp.Compare(x.width(b), x.width(a))
	})
	for _, id := range ids {
		if x.left == 0 || x.width(id) < macSmall {
			break
		}
		x.index()
		x.multiply(id)
	}
}

func (x *dspMapper) width(id rtl.CellID) int {
	c := &x.m.Cells[id]
	return min(x.m.Nets[c.Y].Width, c.A.Width()+c.B.Width())
}

func (x *dspMapper) index() {
	m := x.m
	x.res = rtl.NewResolver(m)
	x.by = map[rtl.NetID]rtl.CellID{}
	x.uses = map[rtl.SigBit]readers{}
	use := func(id int, s rtl.Sig) {
		for _, b := range s.Bits() {
			b = x.res.Bit(b)
			if r := x.uses[b]; r.n == 0 || r.last != id {
				x.uses[b] = readers{r.n + 1, id}
			}
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		c.Inputs(func(_ string, s *rtl.Sig) { use(i, *s) })
		if c.Y != 0 {
			x.by[c.Y] = rtl.CellID(i)
		}
	}
	for _, p := range m.Ports {
		if p.Dir != rtl.In {
			use(-1, m.Sig(p.Net))
		}
	}
}

// A factor is a number that is extended to any width.
type factor struct {
	s      rtl.Sig
	signed bool
}

// shrink drops the bits of s that only extend it.
func (x *dspMapper) shrink(s rtl.Sig, signed bool, w int) factor {
	b := x.res.Sig(s).Bits()
	b = b[:min(len(b), w)]
	zero := rtl.SigBit{Const: rtl.Zero}
	n := len(b)
	for signed && n > 1 && b[n-1] == b[n-2] {
		n--
	}
	if n > 1 && b[n-1] == zero {
		signed = false
	}
	for !signed && n > 1 && b[n-1] == zero {
		n--
	}
	return factor{rtl.FromBits(b[:n]), signed}
}

// need returns the number of blocks of a product of w bits.
func need(a, b, w int) int {
	n := 0
	for i := 0; i < a; i += 16 {
		for j := 0; j < b && i+j < w; j += 16 {
			if worth(min(a-i, 16), min(b-j, 16), w-i-j) {
				n++
			}
		}
	}
	return n
}

func worth(a, b, w int) bool {
	return a > 1 && b > 1 && min(a+b, w) >= macSmall
}

func (x *dspMapper) multiply(id rtl.CellID) {
	c := x.m.Cells[id]
	w := x.m.Nets[c.Y].Width
	x.b = rtl.NewBuilder(x.d, x.m)
	x.b.Scope, x.b.Hint, x.b.Srcs = c.Scope, c.Name, c.Srcs
	p, q := x.shrink(c.A, c.Signed, w), x.shrink(c.B, c.Signed, w)
	n := need(p.s.Width(), q.s.Width(), w)
	if n == 0 || n > x.left {
		return
	}
	x.left -= n
	if p.s.Width() <= 16 && q.s.Width() <= 16 &&
		x.accumulate(id, p, q) {
		return
	}
	x.m.RemoveCell(id)
	y := x.product(p, q, w)
	if c.Kind == rtl.Macc {
		z := c.C
		if zw := z.Width(); zw < w {
			z = z.Extend(w, c.Signed)
		}
		z = z.Slice(0, w)
		if c.Sub {
			y = x.b.Sub(z, y)
		} else {
			y = x.b.Add(z, y)
		}
	}
	x.b.Assign(c.Y, y)
}

// product returns the low w bits of p*q as a sum of blocks.
func (x *dspMapper) product(p, q factor, w int) rtl.Sig {
	part := func(f factor, i int) factor {
		n := f.s.Width()
		if n-i <= 16 {
			return factor{f.s.Slice(i, n-i), f.signed}
		}
		return factor{f.s.Slice(i, 16), false}
	}
	var sum rtl.Sig
	for i := 0; i < p.s.Width(); i += 16 {
		for j := 0; j < q.s.Width() && i+j < w; j += 16 {
			f, g, left := part(p, i), part(q, j), w-i-j
			signed := f.signed || g.signed
			var y rtl.Sig
			if worth(f.s.Width(), g.s.Width(), left) {
				y = x.block(f, g, nil)
			} else {
				y = x.b.MulTo(min(left, 32), f.s.Extend(32, f.signed),
					g.s.Extend(32, g.signed), false)
			}
			y = y.Slice(0, min(left, y.Width())).Extend(left, signed)
			if i+j > 0 {
				y = rtl.Cat(y, rtl.C(rtl.Fill(i+j, rtl.Zero)))
			}
			if sum == nil {
				sum = y
			} else {
				sum = x.b.Add(sum, y)
			}
		}
	}
	return sum
}

// An accumulator is the register that a block has behind its adder.
type accumulator struct {
	reg  *rtl.Reg
	sub  bool
	hold rtl.Sig // conditions, one bit each, nil if never
	load rtl.Sig
	from rtl.Sig // loaded then
}

// block adds one SB_MAC16.
func (x *dspMapper) block(p, q factor, acc *accumulator) rtl.Sig {
	b := x.b
	zero, one := rtl.C("0"), rtl.C("1")
	y := b.Net(b.Hint+"$mac", 32)
	in := map[string]rtl.Sig{
		"A": p.s.Extend(16, p.signed), "B": q.s.Extend(16, q.signed),
		"C":  rtl.C(rtl.Fill(16, rtl.Zero)),
		"D":  rtl.C(rtl.Fill(16, rtl.Zero)),
		"CE": one,
	}
	par := map[string]rtl.Const{
		"A_SIGNED": bit01(p.signed), "B_SIGNED": bit01(q.signed),
		"TOPOUTPUT_SELECT": "11", "BOTOUTPUT_SELECT": "11",
	}
	if acc != nil {
		r := acc.reg
		in["CLK"] = r.Clock
		par["NEG_TRIGGER"] = bit01(r.ClockNeg)
		par["TOPOUTPUT_SELECT"], par["BOTOUTPUT_SELECT"] = "01", "01"
		par["TOPADDSUB_LOWERINPUT"] = "10"
		par["BOTADDSUB_LOWERINPUT"] = "10"
		par["TOPADDSUB_CARRYSELECT"] = "10" // from the lower half
		if acc.sub {
			in["ADDSUBTOP"], in["ADDSUBBOT"] = one, one
		}
		if acc.hold != nil {
			in["CE"] = b.Not(acc.hold)
		}
		if acc.load != nil {
			in["OLOADTOP"], in["OLOADBOT"] = acc.load, acc.load
			v := acc.from.Extend(32, false)
			in["C"], in["D"] = v.Slice(16, 16), v.Slice(0, 16)
		}
		if r.Reset == rtl.ResetAsync {
			rst := r.Rst
			if r.RstLow {
				rst = b.Not(rst)
			}
			in["ORSTTOP"], in["ORSTBOT"] = rst, rst
		}
	}
	kind := x.lib.use("SB_MAC16")
	n := rtl.Instance{Of: kind}
	prim := ice40.Primitive(kind)
	for _, port := range prim.Ports {
		net := &prim.Nets[port.Net]
		c := rtl.Conn{Port: net.Name, Dir: port.Dir}
		switch {
		case net.Name == "O":
			c.Sig = b.M.Sig(y)
		case port.Dir != rtl.In:
			continue // the cascade
		case in[net.Name] != nil:
			c.Sig = in[net.Name]
		default:
			c.Sig = zero
		}
		n.Conns = append(n.Conns, c)
	}
	slices.SortFunc(n.Conns, func(a, b rtl.Conn) int {
		return strings.Compare(a.Port, b.Port)
	})
	for _, name := range []string{
		"A_SIGNED", "BOTADDSUB_LOWERINPUT", "BOTOUTPUT_SELECT",
		"B_SIGNED", "NEG_TRIGGER", "TOPADDSUB_CARRYSELECT",
		"TOPADDSUB_LOWERINPUT", "TOPOUTPUT_SELECT",
	} {
		if v, ok := par[name]; ok {
			n.Params = append(n.Params, rtl.Param{
				Name: name, Kind: rtl.ParamBits, Bits: v,
			})
		}
	}
	b.Instance(b.Hint+"$mac16", n)
	return b.M.Sig(y)
}

func bit01(v bool) rtl.Const {
	if v {
		return "1"
	}
	return "0"
}

// driver returns the cell whose whole output s is, 0 if there is none.
func (x *dspMapper) driver(s rtl.Sig) rtl.CellID {
	b := x.res.Sig(s).Bits()
	if len(b) == 0 || b[0].Net == 0 ||
		len(b) != x.m.Nets[b[0].Net].Width {
		return 0
	}
	for i := range b {
		if b[i].Net != b[0].Net || b[i].Bit != i {
			return 0
		}
	}
	return x.by[b[0].Net]
}

// once reports whether only one cell reads s.
func (x *dspMapper) once(s rtl.Sig) bool {
	for _, b := range x.res.Sig(s).Bits() {
		if b.Net != 0 && x.uses[b].n > 1 {
			return false
		}
	}
	return true
}

// accumulate looks for a register that adds the product id to itself,
// and moves both into one block. Its enable and one value that is loaded
// instead of the sum go along, as controls of the register or as
// multiplexers in front of it. Nothing says what the register of a block
// holds at power-up, so one with an initial value stays outside.
func (x *dspMapper) accumulate(id rtl.CellID, p, q factor) bool {
	for _, r := range gates.ByName(x.m) {
		c := &x.m.Cells[r]
		if c.Kind != rtl.Dff {
			continue
		}
		reg, w := c.Reg, x.m.Nets[c.Y].Width
		if w > 32 || len(reg.Clock) == 0 ||
			reg.Reset == rtl.ResetLoad ||
			reg.Reset == rtl.ResetAsync &&
				reg.Value != rtl.Fill(w, rtl.Zero) ||
			reg.Init != "" {
			continue
		}
		own := x.res.Sig(x.m.Sig(c.Y))
		steps, sub, ok := x.toSum(reg.D, own, id)
		if !ok {
			continue
		}
		acc := x.controls(reg, steps)
		if acc == nil {
			continue
		}
		acc.sub = sub
		// Its own copy: RemoveCell clears the cell.
		y, out := c.Y, x.block(p, q, acc)
		x.m.RemoveCell(r)
		x.b.Assign(y, out.Slice(0, w))
		return true
	}
	return false
}

// A choice is a multiplexer between a register and its sum: if on is
// one (zero with low) the register holds, or loads from.
type choice struct {
	on   rtl.Sig
	low  bool
	from rtl.Sig // nil to hold
}

// toSum follows the data input s of the register own through
// multiplexers to own plus or minus the product mul.
func (x *dspMapper) toSum(s, own rtl.Sig, mul rtl.CellID) (
	steps []choice, sub, ok bool,
) {
	for range 8 {
		id := x.driver(s)
		if id == 0 || !x.once(s) {
			return nil, false, false
		}
		c := &x.m.Cells[id]
		mine := func(s rtl.Sig) bool { return x.res.Sig(s).Same(own) }
		switch c.Kind {
		case rtl.Add:
			ok = mine(c.A) && x.isProduct(c.B, mul) ||
				mine(c.B) && x.isProduct(c.A, mul)
			return steps, false, ok
		case rtl.Sub:
			return steps, true, mine(c.A) && x.isProduct(c.B, mul)
		case rtl.Macc:
			return steps, c.Sub, id == mul && mine(c.C)
		case rtl.Mux:
		default:
			return nil, false, false
		}
		step := choice{on: c.S}
		other, next := c.B, c.A
		if mine(c.A) || !mine(c.B) && x.driver(c.A) == 0 {
			step.low, other, next = true, c.A, c.B
		}
		if !mine(other) {
			step.from = other
		}
		steps, s = append(steps, step), next
	}
	return nil, false, false
}

// isProduct reports whether s is the product, extended as it must be.
func (x *dspMapper) isProduct(s rtl.Sig, mul rtl.CellID) bool {
	c := &x.m.Cells[mul]
	if c.Kind != rtl.Mul || !x.once(x.m.Sig(c.Y)) {
		return false
	}
	have, w := x.m.Nets[c.Y].Width, s.Width()
	bits, y := x.res.Sig(s).Bits(), x.m.Sig(c.Y).Bits()
	for i, b := range bits[:min(have, w)] {
		if b != x.res.Bit(y[i]) {
			return false
		}
	}
	if w <= have {
		return true
	}
	if have < c.A.Width()+c.B.Width() {
		return false // it may have lost bits
	}
	top := rtl.SigBit{Const: rtl.Zero}
	if c.Signed {
		top = bits[have-1]
	}
	for _, b := range bits[have:] {
		if b != top {
			return false
		}
	}
	return true
}

// controls joins the controls of a register and the multiplexers before
// it. The first that applies wins. It returns nil if two values can be
// loaded.
func (x *dspMapper) controls(r *rtl.Reg, steps []choice) *accumulator {
	var first []choice
	if r.Reset == rtl.ResetSync {
		first = append(first, choice{r.Rst, r.RstLow, rtl.C(r.Value)})
	}
	if len(r.En) > 0 {
		hold := choice{on: r.En, low: true}
		if r.EnGatesReset {
			first = slices.Insert(first, 0, hold)
		} else {
			first = append(first, hold)
		}
	}
	steps = append(first, steps...)
	acc := &accumulator{reg: r}
	for _, s := range steps {
		if s.from == nil {
			continue
		}
		if acc.from != nil {
			return nil
		}
		acc.from = s.from
	}
	var before rtl.Sig // no earlier choice applies
	for _, s := range steps {
		on, off := s.on, s.on
		if s.low {
			on = x.b.Not(on)
		} else {
			off = x.b.Not(off)
		}
		if before != nil {
			on, off = x.b.And(before, on), x.b.And(before, off)
		}
		before = off
		switch {
		case s.from != nil:
			acc.load = on
		case acc.hold == nil:
			acc.hold = on
		default:
			acc.hold = x.b.Or(acc.hold, on)
		}
	}
	return acc
}
