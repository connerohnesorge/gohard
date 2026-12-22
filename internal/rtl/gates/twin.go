package gates

import (
	"errors"
	"maps"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Twins are the registers and memories of a design and their copies.
type Twins struct {
	Nets  map[rtl.NetID]rtl.NetID   // copy to original
	Cells map[rtl.CellID]rtl.CellID // of memories
}

// ErrTwin says that Twin cannot follow a register everywhere.
var ErrTwin = errors.New("it reaches a clock, a three-state bus or a " +
	"unit without a body")

// Clone returns the flat design d with a module that can be added to.
func Clone(d *rtl.Design) *rtl.Design {
	out, m := *d, *d.Modules[0]
	m.Nets, m.Cells = slices.Clone(m.Nets), slices.Clone(m.Cells)
	out.Modules = slices.Clone(d.Modules)
	out.Modules[0] = &m
	return &out
}

// Twin copies everything that the register behind q has a part in, with
// a copy of the register that starts at any value, and returns whether
// each output port of the module of b, a flat design, has the same
// value in both. The copies of the other registers must start at the
// values of theirs: only the model can say that, so they are added to t.
// The copy meets no assumption of its own; assumed says that one reads
// something copied. left bounds the cells copied and is counted down.
func Twin(b *rtl.Builder, q rtl.NetID, t *Twins, left *int) (
	same rtl.Sig, assumed bool, err error,
) {
	m := b.M
	r := rtl.NewResolver(m)
	readers := map[rtl.NetID][]rtl.CellID{}
	for i := 1; i < len(m.Cells); i++ {
		seen := map[rtl.NetID]bool{}
		m.Cells[i].Inputs(func(_ string, s *rtl.Sig) {
			for _, x := range r.Sig(*s).Bits() {
				if x.Net != 0 && !seen[x.Net] {
					seen[x.Net] = true
					readers[x.Net] = append(readers[x.Net], rtl.CellID(i))
				}
			}
		})
	}
	var root rtl.CellID
	for i := 1; i < len(m.Cells); i++ {
		if m.Cells[i].Kind == rtl.Dff && m.Cells[i].Y == q {
			root = rtl.CellID(i)
		}
	}
	if root == 0 {
		return nil, false, ErrTwin
	}
	in := map[rtl.CellID]bool{root: true}
	differ := map[rtl.NetID]bool{}
	for work := []rtl.CellID{root}; len(work) > 0; {
		id := work[len(work)-1]
		work = work[:len(work)-1]
		m.Cells[id].Outputs(func(_ string, n rtl.NetID) {
			differ[n] = true
			for _, x := range readers[n] {
				if !in[x] {
					in[x] = true
					work = append(work, x)
				}
			}
		})
	}
	reads := func(s rtl.Sig) bool {
		return slices.ContainsFunc(r.Sig(s).Bits(),
			func(x rtl.SigBit) bool { return differ[x.Net] })
	}
	order := slices.Sorted(maps.Keys(in))
	for _, id := range order {
		c := &m.Cells[id]
		switch {
		case c.Kind == rtl.Assume:
			assumed = true
		case c.Kind == rtl.Tribuf || c.Kind == rtl.Inst:
			return nil, false, ErrTwin
		}
		clocked := c.Reg != nil && reads(c.Reg.Clock)
		if c.Mem != nil {
			for i := range c.Mem.Reads {
				clocked = clocked || reads(c.Mem.Reads[i].Clock)
			}
			for i := range c.Mem.Writes {
				clocked = clocked || reads(c.Mem.Writes[i].Clock)
			}
		}
		if clocked {
			return nil, false, ErrTwin
		}
	}
	if *left -= len(order); *left < 0 {
		return nil, false, errors.New("too much of the design reads it")
	}
	to := map[rtl.NetID]rtl.NetID{}
	for _, id := range order {
		m.Cells[id].Outputs(func(_ string, n rtl.NetID) {
			x := m.Nets[n]
			x.Name, x.Assign = b.Name(x.Name+"$twin"), nil
			to[n] = m.AddNet(x)
		})
	}
	other := func(s rtl.Sig) rtl.Sig {
		bs := r.Sig(s).Bits()
		for i, x := range bs {
			if n, ok := to[x.Net]; ok {
				bs[i].Net = n
			}
		}
		return rtl.FromBits(bs)
	}
	for _, id := range order {
		c := m.Cells[id]
		switch c.Kind {
		case rtl.Assume, rtl.Assert, rtl.Cover:
			continue
		}
		c.Name = b.Name(c.Name + "$twin")
		if c.Y != 0 {
			c.Y = to[c.Y]
		}
		if c.Reg != nil {
			x := *c.Reg
			if c.Reg = &x; id == root {
				x.Init, x.InitFrom = "", rtl.InitNone
			} else {
				t.Nets[c.Y] = m.Cells[id].Y
			}
		}
		if c.Mem != nil {
			x := *c.Mem
			c.Mem = &x
			x.Reads, x.Writes = slices.Clone(x.Reads), slices.Clone(x.Writes)
			for i := range x.Reads {
				old := x.Reads[i].Data
				x.Reads[i].Data = to[old]
				t.Nets[to[old]] = old
			}
		}
		c.Inputs(func(_ string, s *rtl.Sig) { *s = other(*s) })
		n := m.AddCell(c)
		if c.Mem != nil {
			t.Cells[n] = id
		}
	}
	same = rtl.C("1")
	for _, p := range m.Ports {
		if s := m.Sig(p.Net); p.Dir != rtl.In && reads(s) {
			same = b.And(same, b.Eq(s, other(s)))
		}
	}
	return same, assumed, nil
}
