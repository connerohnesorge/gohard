package infer

import (
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// This file finds the synchronous resets that no register shows. The
// lowering joins the constants of
//
//	if rst = '1' then s <= idle; else case s is ... end case; end if;
//
// with the others that s gets: rst ends up in the enable and in each bit
// of the data, like any other gate. It still is a reset if the register
// gets a constant whenever it has one of its two values.

// foldedSteps bounds the search in one module.
const foldedSteps = 1 << 22

// next returns the value that the register id has after an edge, and
// false if some bit of it is not a constant under what c assumes.
func (c *cofactor) next(id rtl.CellID) (rtl.Const, bool) {
	r := c.x.m.Cell(id).Reg
	d := r.D
	en := tri1
	if len(r.En) > 0 {
		en = c.sig(r.En)[0].v
	}
	if r.Reset == rtl.ResetSync {
		on := c.sig(r.Rst)[0].v
		if on > tri1 {
			// Whether it is reset does not matter if it loads the same.
			v, ok := c.constant(d)
			return v, ok && en == tri1 && v == r.Value
		}
		if (on == tri1) != r.RstLow {
			if !r.EnGatesReset {
				en = tri1
			}
			d = rtl.C(r.Value)
		}
	}
	if en != tri1 {
		return "", false
	}
	return c.constant(d)
}

// constant returns the value of d, and false if some bit of it is not a
// constant under what c assumes.
func (c *cofactor) constant(d rtl.Sig) (rtl.Const, bool) {
	out := make([]byte, d.Width())
	for i, v := range c.sig(d) {
		if v.v > tri1 {
			return "", false
		}
		out[len(out)-1-i] = '0' + byte(v.v)
	}
	return rtl.Const(out), true
}

// folded reports whether the bit b resets the register id, the level at
// which it does and the value.
func (x *index) folded(id rtl.CellID, b rtl.SigBit, steps *int) (
	level tri, val rtl.Const, ok bool,
) {
	for _, on := range []tri{tri1, tri0} {
		c := &cofactor{x: x, fixed: map[rtl.SigBit]tri{},
			memo: map[rtl.SigBit]value{}, steps: steps}
		c.fix(b, on)
		if v, yes := c.next(id); yes {
			if ok {
				return 0, "", false // it follows b
			}
			level, val, ok = on, v, true
		}
	}
	return level, val, ok
}

// named returns the bits that are called a reset, by the name of a net
// of one bit or of what drives it, without constants.
func (x *index) named() []rtl.SigBit {
	var out []rtl.SigBit
	for i := 1; i < len(x.m.Nets); i++ {
		n := &x.m.Nets[i]
		if n.Name == "" || n.Width != 1 || !rtl.NamesReset(n.Name) {
			continue
		}
		b := x.r.Bit(rtl.SigBit{Net: rtl.NetID(i)})
		if b.Net != 0 && !slices.Contains(out, b) {
			out = append(out, b)
		}
	}
	return out
}

// Resets returns those of the bits that give a register of m a constant
// at its clock edge at one level and not at the other, with that level.
// both has those that do it at either level, each for another register:
// they reset nothing. The registers that watch a property do not count.
func Resets(m *rtl.Module, bits []rtl.SigBit) (level, both map[rtl.SigBit]bool,
) {
	level, both = map[rtl.SigBit]bool{}, map[rtl.SigBit]bool{}
	if len(bits) == 0 {
		return level, both
	}
	x, steps := newIndex(m), foldedSteps
	for _, b := range bits {
		var found [2]bool
		// One cofactor for all registers: they share their logic.
		var on [2]*cofactor
		for v := range on {
			on[v] = &cofactor{x: x, fixed: map[rtl.SigBit]tri{},
				memo: map[rtl.SigBit]value{}, steps: &steps}
			on[v].fix(b, tri(v))
		}
		for i := 1; i < len(m.Cells); i++ {
			c := &m.Cells[i]
			if c.Kind != rtl.Dff || c.Reg.Reset == rtl.ResetAsync ||
				c.Reg.Reset == rtl.ResetLoad || m.Watches(c.Y) {
				continue
			}
			_, low := on[0].next(rtl.CellID(i))
			_, high := on[1].next(rtl.CellID(i))
			if low != high && steps > 0 {
				found[0], found[1] = found[0] || low, found[1] || high
			}
		}
		switch {
		case found[0] && found[1]:
			both[b] = true
		case steps > 0 && found[0] != found[1]:
			level[b] = found[1]
		}
	}
	return level, both
}
