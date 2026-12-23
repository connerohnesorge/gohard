package synth

import "github.com/connerohnesorge/gohard/v2/internal/rtl"

// sweep removes the logic that nothing uses: neither a port, nor a
// net of keep, nor an instance, nor a used memory.
func sweep(m *rtl.Module, keep []rtl.NetID) {
	driver := make([]rtl.CellID, len(m.Nets))
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if c.Y != 0 {
			driver[c.Y] = rtl.CellID(i)
		}
		if c.Mem != nil {
			for _, r := range c.Mem.Reads {
				driver[r.Data] = rtl.CellID(i)
			}
		}
		if c.Inst != nil {
			for _, x := range c.Inst.Conns {
				if x.Dir == rtl.Out && len(x.Sig) == 1 {
					driver[x.Sig[0].Net] = rtl.CellID(i)
				}
			}
		}
	}
	nets := make([]bool, len(m.Nets))
	cells := make([]bool, len(m.Cells))
	reads := map[rtl.NetID]bool{}
	var work []rtl.NetID
	net := func(n rtl.NetID) {
		if n != 0 && !nets[n] {
			nets[n] = true
			work = append(work, n)
		}
	}
	sig := func(s rtl.Sig) {
		for _, c := range s {
			net(c.Net)
		}
	}
	cell := func(id rtl.CellID) {
		c := &m.Cells[id]
		if id == 0 || cells[id] {
			return
		}
		cells[id] = true
		sig(c.A)
		sig(c.B)
		sig(c.C)
		sig(c.S)
		sig(c.Bus)
		if r := c.Reg; r != nil {
			sig(r.Clock)
			sig(r.D)
			sig(r.En)
			sig(r.Rst)
			sig(r.Load)
		}
		if c.Mem != nil {
			for _, w := range c.Mem.Writes {
				sig(w.Addr)
				sig(w.Data)
				sig(w.En)
				sig(w.Clock)
			}
		}
		if c.Inst != nil {
			for _, x := range c.Inst.Conns {
				sig(x.Sig)
			}
		}
	}
	for _, p := range m.Ports {
		net(p.Net)
	}
	for _, n := range keep {
		net(n)
	}
	for i := 1; i < len(m.Cells); i++ {
		if k := m.Cells[i].Kind; k == rtl.Inst || k == rtl.Tribuf ||
			k.Property() {
			cell(rtl.CellID(i))
		}
	}
	for len(work) > 0 {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		sig(m.Nets[n].Assign)
		id := driver[n]
		cell(id)
		if id != 0 && m.Cells[id].Mem != nil && !reads[n] {
			reads[n] = true
			for _, r := range m.Cells[id].Mem.Reads {
				if r.Data == n {
					sig(r.Addr)
					sig(r.Clock)
					sig(r.En)
					sig(r.Rst)
				}
			}
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		if !cells[i] {
			m.RemoveCell(rtl.CellID(i))
			continue
		}
		if mem := m.Cells[i].Mem; mem != nil {
			used := mem.Reads[:0]
			for _, r := range mem.Reads {
				if reads[r.Data] {
					used = append(used, r)
				}
			}
			mem.Reads = used
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		if !nets[i] {
			m.RemoveNet(rtl.NetID(i))
		}
	}
}
