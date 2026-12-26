package gates

import (
	"errors"
	"fmt"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// Memories replaces every memory by one register per word, named like
// the VHDL element, mem(3), with word operators around them. A memory
// without a write port becomes constants. d must be valid; limit bounds
// the bits of all memories; more than rtl.MaxWidth are never allowed.
//
// The words of one memory need one clock, so write ports with different
// clocks are an error, and so is a read port that must see the new data
// of a write port with another clock.
func Memories(d *rtl.Design, limit int) (*rtl.Design, error) {
	limit = min(limit, rtl.MaxWidth) // of the select that reads it
	total := 0
	return rewrite(d, func(b *rtl.Builder, id rtl.CellID) error {
		c := b.M.Cells[id]
		if c.Mem == nil {
			return nil
		}
		m := c.Mem
		if m.Depth > (limit-total)/m.Width {
			return fmt.Errorf("more than %d bits of memory", limit)
		}
		total += m.Depth * m.Width
		b.M.RemoveCell(id)
		return expand(b, m, c.Name)
	})
}

func expand(b *rtl.Builder, m *rtl.Memory, name string) error {
	r := rtl.NewResolver(b.M)
	same := func(s, t rtl.Sig, neg, neg2 bool) bool {
		return neg == neg2 && r.Sig(s).Same(r.Sig(t))
	}
	for i := range m.Writes {
		v, w := &m.Writes[0], &m.Writes[i]
		if !same(v.Clock, w.Clock, v.ClockNeg, w.ClockNeg) {
			return errors.New("write ports with different clocks")
		}
	}
	none := rtl.Fill(m.Width, rtl.X)
	init := map[int]rtl.Const{}
	for _, w := range m.Init {
		init[w.Addr] = w.Data
	}
	// hit is whether write port w writes address a.
	hit := func(w *rtl.WritePort, a int) rtl.Sig {
		n := w.Addr.Width()
		if n < 63 && a>>n != 0 {
			return rtl.C("0")
		}
		return b.Eq(w.Addr, rtl.C(rtl.Uint(n, uint64(a))))
	}
	// write puts the bits port w writes over old, if on is 1.
	write := func(w *rtl.WritePort, on, old rtl.Sig) rtl.Sig {
		var out rtl.Sig
		en := w.En.Bits()
		for lo := 0; lo < m.Width; {
			n := 1
			for lo+n < m.Width && en[lo+n] == en[lo] {
				n++
			}
			sel := b.And(on, w.En.Slice(lo, 1))
			out = rtl.Cat(b.Mux(sel, w.Data.Slice(lo, n),
				old.Slice(lo, n)), out)
			lo += n
		}
		return out
	}
	words := make([]rtl.Sig, m.Depth)
	for a := range words {
		c, ok := init[a]
		if !ok {
			c = none
		}
		if len(m.Writes) == 0 {
			words[a] = rtl.C(c)
			continue
		}
		q := b.Net(fmt.Sprintf("%s(%d)", name, a), m.Width)
		words[a] = b.M.Sig(q)
		reg := rtl.Reg{
			Clock: m.Writes[0].Clock, ClockNeg: m.Writes[0].ClockNeg,
			D: words[a],
		}
		if ok {
			reg.Init, reg.InitFrom = c, rtl.InitDecl
		}
		for i := range m.Writes {
			w := &m.Writes[i]
			reg.D = write(w, hit(w, a), reg.D)
		}
		b.Dff(q, reg)
	}
	abits := rtl.IntWidth(0, int64(m.Depth-1))
	all := make([]rtl.Sig, 1<<abits)
	for i := range all {
		// Highest first, for Cat.
		if all[i] = rtl.C(none); len(all)-1-i < m.Depth {
			all[i] = words[len(all)-1-i]
		}
	}
	array := rtl.Cat(all...)
	for i := range m.Reads {
		p := &m.Reads[i]
		// An address outside the memory reads x: any word will do.
		addr := p.Addr.Extend(abits, false)
		data := b.Bmux(m.Width, array, addr)
		if len(p.Clock) == 0 {
			b.M.Nets[p.Data].Assign = data
			continue
		}
		for j, k := range p.Collide {
			w := &m.Writes[j]
			if k != rtl.ReadNew {
				continue
			}
			if !same(p.Clock, w.Clock, p.ClockNeg, w.ClockNeg) {
				return errors.New("a read port sees the new data of a " +
					"write port with another clock")
			}
			n := max(p.Addr.Width(), w.Addr.Width())
			data = write(w, b.Eq(p.Addr.Extend(n, false),
				w.Addr.Extend(n, false)), data)
		}
		reg := rtl.Reg{
			Clock: p.Clock, ClockNeg: p.ClockNeg, D: data, En: p.En,
		}
		if len(p.Rst) > 0 {
			reg.Reset, reg.Rst, reg.Value = rtl.ResetSync, p.Rst, p.Value
		}
		if p.Init != "" {
			reg.Init, reg.InitFrom = p.Init, rtl.InitDecl
		}
		b.Dff(p.Data, reg)
	}
	return nil
}
