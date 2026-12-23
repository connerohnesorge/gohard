package rtl

import (
	"slices"
	"strconv"
)

// watching are the attributes of the registers that only watch
// properties.
var watching = []string{AttrMonitor, AttrSample, AttrExact}

// Watches reports whether n is the net of a register that is there only
// for a property. A pass that changes such a register, or gives its
// value another net, changes what a proof says.
func (m *Module) Watches(n NetID) bool {
	return slices.ContainsFunc(m.Net(n).Attrs, func(a Attr) bool {
		return slices.Contains(watching, a.Key)
	})
}

// SetWatchers writes on every property of m how many registers watch
// it (AttrWatchers). It is for the module as it was made, before any
// pass.
func (m *Module) SetWatchers() {
	for i, n := range m.watchers() {
		if n > 0 {
			m.Cells[i].SetAttr(AttrWatchers, strconv.Itoa(n))
		}
	}
}

// LostWatcher returns a property of which a pass removed or changed a
// register that watches it, since SetWatchers; 0 if there is none.
func (m *Module) LostWatcher() CellID {
	var now []int
	for i := range m.Cells {
		c := &m.Cells[i]
		was, ok := c.Attr(AttrWatchers)
		if !ok || !property(c.Kind) {
			continue
		}
		if now == nil {
			now = m.watchers()
		}
		if was != strconv.Itoa(now[i]) {
			return CellID(i)
		}
	}
	return 0
}

func property(k Kind) bool {
	return k == Assert || k == Assume || k == Cover
}

// watchers returns, for every cell that is a property, the number of
// watching registers that it depends on, itself or by its alive net.
func (m *Module) watchers() []int {
	out := make([]int, len(m.Cells))
	watch := make([]bool, len(m.Nets))
	var work []NetID
	for i := range m.Cells {
		c := &m.Cells[i]
		if c.Kind == Dff && m.Watches(c.Y) {
			watch[c.Y] = true
			work = append(work, c.Y)
		}
	}
	if len(work) == 0 {
		return out
	}
	// before are the nets that a net depends on directly, after those
	// that depend on it.
	before, after := make([][]NetID, len(m.Nets)), make([][]NetID, len(m.Nets))
	edge := func(from Sig, to NetID) {
		for _, c := range from {
			if c.Net != 0 && to != 0 {
				before[to] = append(before[to], c.Net)
				after[c.Net] = append(after[c.Net], to)
			}
		}
	}
	for i := range m.Nets {
		edge(m.Nets[i].Assign, NetID(i))
	}
	alive := map[string]NetID{}
	for i := range m.Nets {
		if _, ok := m.Nets[i].Attr(AttrAlive); ok {
			alive[m.Nets[i].Name] = NetID(i)
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		c.Outputs(func(_ string, to NetID) {
			c.Inputs(func(_ string, s *Sig) { edge(*s, to) })
		})
	}
	// Nothing in the design reads a watching register, so the nets that
	// depend on one are few.
	near := slices.Clone(watch)
	for len(work) > 0 {
		n := work[len(work)-1]
		work = work[:len(work)-1]
		for _, to := range after[n] {
			if !near[to] {
				near[to] = true
				work = append(work, to)
			}
		}
	}
	seen := make([]int, len(m.Nets)) // the last property that saw it
	for i := range m.Cells {
		c := &m.Cells[i]
		if !property(c.Kind) {
			continue
		}
		add := func(n NetID) {
			if near[n] && seen[n] != i {
				seen[n] = i
				work = append(work, n)
			}
		}
		c.Inputs(func(_ string, s *Sig) {
			for _, x := range *s {
				add(x.Net)
			}
		})
		if n, ok := alive[c.Name+AliveSuffix]; ok {
			add(n)
		}
		for len(work) > 0 {
			n := work[len(work)-1]
			work = work[:len(work)-1]
			if watch[n] {
				out[i]++
			}
			for _, from := range before[n] {
				add(from)
			}
		}
	}
	return out
}
