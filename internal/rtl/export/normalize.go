package export

import (
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Normalize returns d in the form that has an exact image in RTLIL. It
// means the same, and Normalize(Normalize(d)) equals Normalize(d):
//
//   - Where several tribufs drive one bit, the net gets a single driver
//     per bit: the data from a pmux, the enable from a reduce_or. Yosys
//     takes several $tribuf cells on one wire for a conflict.
//   - The addresses of a memory have one width, its clocks are traced
//     back to the net that drives them, and a constant enable or reset
//     that does nothing is left out.
//   - A don't care (-) in a signal becomes x: Yosys 0.72 stops with
//     "Unhandled state" when it maps one.
//
// A ReadNew collision between ports with different clocks has no
// counterpart in Yosys and is an error; a ReadX there becomes ReadOld,
// one of the values it allows. d is not changed.
func Normalize(d *rtl.Design) (*rtl.Design, error) {
	out := *d
	out.Modules = make([]*rtl.Module, len(d.Modules))
	for i, m := range d.Modules {
		n, err := normalize(&out, m)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", m.Name, err)
		}
		out.Modules[i] = n
	}
	return &out, nil
}

func normalize(d *rtl.Design, m *rtl.Module) (*rtl.Module, error) {
	n := *m
	n.Nets, n.Cells = slices.Clone(m.Nets), slices.Clone(m.Cells)
	var res *rtl.Resolver
	for i := range n.Cells {
		c := &n.Cells[i]
		if c.Mem == nil {
			continue
		}
		if res == nil {
			res = rtl.NewResolver(m)
		}
		x, err := normMem(c.Mem, res)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name, err)
		}
		c.Mem = x
	}
	noDashes(&n)
	mergeTribufs(d, &n)
	return &n, nil
}

// noDashes makes the - of all signals an x. m has its own nets and
// cells, but shares what they point to.
func noDashes(m *rtl.Module) {
	x := func(s rtl.Sig) rtl.Sig {
		s = slices.Clone(s)
		for i := range s {
			s[i].Const = rtl.Const(
				strings.ReplaceAll(string(s[i].Const), "-", "x"))
		}
		return s.Norm()
	}
	has := func(s rtl.Sig) bool {
		return slices.ContainsFunc(s, func(c rtl.Chunk) bool {
			return strings.Contains(string(c.Const), "-")
		})
	}
	for i := range m.Nets {
		if a := m.Nets[i].Assign; has(a) {
			m.Nets[i].Assign = x(a)
		}
	}
	for i := range m.Cells {
		c, found := &m.Cells[i], false
		c.Inputs(func(_ string, s *rtl.Sig) { found = found || has(*s) })
		if !found {
			continue
		}
		if c.Reg != nil {
			r := *c.Reg
			c.Reg = &r
		}
		if c.Mem != nil {
			r := *c.Mem
			r.Reads, r.Writes = slices.Clone(r.Reads), slices.Clone(r.Writes)
			c.Mem = &r
		}
		if c.Inst != nil {
			r := *c.Inst
			r.Conns = slices.Clone(r.Conns)
			c.Inst = &r
		}
		c.Inputs(func(_ string, s *rtl.Sig) { *s = x(*s) })
	}
}

func normMem(m *rtl.Memory, res *rtl.Resolver) (*rtl.Memory, error) {
	x := *m
	x.Reads, x.Writes = slices.Clone(m.Reads), slices.Clone(m.Writes)
	abits := rtl.IntWidth(0, int64(x.Depth-1))
	for i := range x.Reads {
		abits = max(abits, x.Reads[i].Addr.Width())
	}
	for i := range x.Writes {
		abits = max(abits, x.Writes[i].Addr.Width())
	}
	for i := range x.Writes {
		w := &x.Writes[i]
		w.Addr, w.Clock = w.Addr.Extend(abits, false), res.Sig(w.Clock)
	}
	for i := range x.Reads {
		r := &x.Reads[i]
		r.Addr = r.Addr.Extend(abits, false)
		if len(r.Clock) == 0 {
			continue
		}
		r.Clock = res.Sig(r.Clock)
		if c, ok := r.En.Const(); ok && c == "1" {
			r.En = nil
		}
		if c, ok := r.Rst.Const(); ok && c == "0" {
			r.Rst, r.Value = nil, ""
		}
		r.Collide = slices.Clone(r.Collide)
		for j := range x.Writes {
			w := &x.Writes[j]
			if w.Clock.Same(r.Clock) && w.ClockNeg == r.ClockNeg {
				continue
			}
			if r.Collide[j] == rtl.ReadNew {
				return nil, fmt.Errorf("read port %d sees the new data "+
					"of write port %d, which has another clock; Yosys "+
					"cannot express that", i, j)
			}
			r.Collide[j] = rtl.ReadOld
		}
	}
	return &x, nil
}

// driver is one tribuf at one bit of a net.
type driver struct {
	data, en rtl.SigBit
	cell     rtl.CellID
}

// mergeTribufs rewrites the tribufs of every net that has two at one
// bit.
func mergeTribufs(d *rtl.Design, m *rtl.Module) {
	drivers := map[rtl.NetID][][]driver{}
	var nets []rtl.NetID
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind != rtl.Tribuf {
			continue
		}
		data, en := c.A.Bits(), c.S.Bits()[0]
		for k, b := range c.Bus.Bits() {
			if drivers[b.Net] == nil {
				drivers[b.Net] = make([][]driver, m.Nets[b.Net].Width)
				nets = append(nets, b.Net)
			}
			at := &drivers[b.Net][b.Bit]
			*at = append(*at, driver{data[k], en, rtl.CellID(i)})
		}
	}
	// A cell on a net to rewrite goes, so its other nets go too.
	redo := map[rtl.NetID]bool{}
	var queue []rtl.NetID
	mark := func(n rtl.NetID) {
		if !redo[n] {
			redo[n] = true
			queue = append(queue, n)
		}
	}
	for _, n := range nets {
		if slices.ContainsFunc(drivers[n], func(x []driver) bool {
			return len(x) > 1
		}) {
			mark(n)
		}
	}
	old := map[rtl.CellID]rtl.Cell{}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, bit := range drivers[n] {
			for _, x := range bit {
				if _, ok := old[x.cell]; ok {
					continue
				}
				old[x.cell] = m.Cells[x.cell]
				for _, c := range m.Cells[x.cell].Bus {
					mark(c.Net)
				}
			}
		}
	}
	if len(redo) == 0 {
		return
	}
	for i := range m.Cells {
		if _, ok := old[rtl.CellID(i)]; ok {
			m.RemoveCell(rtl.CellID(i))
		}
	}
	b := rtl.NewBuilder(d, m)
	slices.Sort(nets)
	for _, n := range nets {
		if redo[n] {
			mergeNet(b, n, drivers[n], old)
		}
	}
}

// mergeNet adds one tribuf for every run of bits of n that the same
// cells drive.
func mergeNet(
	b *rtl.Builder, n rtl.NetID, bits [][]driver,
	old map[rtl.CellID]rtl.Cell,
) {
	same := func(x, y []driver) bool {
		return slices.EqualFunc(x, y, func(p, q driver) bool {
			return p.cell == q.cell
		})
	}
	for lo := 0; lo < len(bits); {
		hi := lo + 1
		for hi < len(bits) && same(bits[lo], bits[hi]) {
			hi++
		}
		if len(bits[lo]) > 0 {
			b.Hint, b.Srcs, b.Scope = b.M.Nets[n].Name, nil, ""
			var sel, data []rtl.Sig
			var ens rtl.Sig
			for k, x := range bits[lo] {
				c := old[x.cell]
				b.Srcs = rtl.MergeSrcs(b.Srcs, c.Srcs)
				if k == 0 {
					b.Scope = c.Scope
				} else if b.Scope != c.Scope {
					b.Scope = ""
				}
				var run []rtl.SigBit
				for i := lo; i < hi; i++ {
					run = append(run, bits[i][k].data)
				}
				en := rtl.FromBits([]rtl.SigBit{x.en})
				data = append(data, rtl.FromBits(run))
				sel, ens = append(sel, en), rtl.Cat(en, ens)
			}
			a, en := data[0], ens
			if len(sel) > 1 {
				a = b.Pmux(rtl.C(rtl.Fill(hi-lo, rtl.X)), sel, data)
				en = b.Unary(rtl.ReduceOr, ens)
			}
			b.Tribuf(rtl.Sig{{Net: n, Lo: lo, Width: hi - lo}}, a, en)
		}
		lo = hi
	}
}
