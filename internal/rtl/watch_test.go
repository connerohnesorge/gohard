package rtl_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// TestLostWatcher: a pass cannot take a register that watches a property
// away, or its attribute, without notice.
func TestLostWatcher(t *testing.T) {
	build := func() (m *rtl.Module, q, r rtl.NetID, reg, p rtl.CellID) {
		m = &rtl.Module{Nets: make([]rtl.Net, 1), Cells: make([]rtl.Cell, 1)}
		net := func(name, attr string) rtl.NetID {
			n := rtl.Net{Name: name, Width: 1}
			if attr != "" {
				n.SetAttr(attr, "1")
			}
			return m.AddNet(n)
		}
		clk, a := net("clk", ""), net("a", "")
		q, r = net("p$1", rtl.AttrSample), net("p$2", rtl.AttrMonitor)
		x, d := net("x", ""), net("design", "")
		alive := net("p$alive", rtl.AttrAlive)
		dff := func(name string, from, to rtl.NetID) rtl.CellID {
			return m.AddCell(rtl.Cell{Name: name, Kind: rtl.Dff, Y: to,
				Reg: &rtl.Reg{Clock: m.Sig(clk), D: m.Sig(from)}})
		}
		reg = dff("one", a, q)
		dff("two", q, r)
		dff("design", a, d)
		m.Net(x).Assign = m.Sig(q)
		m.Net(alive).Assign = m.Sig(r)
		p = m.AddCell(rtl.Cell{Name: "p", Kind: rtl.Assert, A: m.Sig(x),
			S: rtl.C("1")})
		m.SetWatchers()
		return m, q, r, reg, p
	}
	m, _, _, _, p := build()
	if n, _ := m.Cell(p).Attr(rtl.AttrWatchers); n != "2" {
		t.Errorf("%q registers watch p", n)
	}
	if id := m.LostWatcher(); id != 0 {
		t.Error("lost before any pass")
	}
	for name, pass := range map[string]func(m *rtl.Module, q, r rtl.NetID,
		reg rtl.CellID){
		"attribute": func(m *rtl.Module, q, _ rtl.NetID, _ rtl.CellID) {
			m.Net(q).Attrs = nil
		},
		"register": func(m *rtl.Module, _, _ rtl.NetID, reg rtl.CellID) {
			m.RemoveCell(reg)
		},
		"alive": func(m *rtl.Module, _, _ rtl.NetID, _ rtl.CellID) {
			m.RemoveNet(m.FindNet("p$alive"))
		},
		"reader": func(m *rtl.Module, _, _ rtl.NetID, _ rtl.CellID) {
			m.Net(m.FindNet("x")).Assign = rtl.C("1")
			m.RemoveNet(m.FindNet("p$alive"))
		},
	} {
		m, q, r, reg, p := build()
		pass(m, q, r, reg)
		if m.LostWatcher() != p {
			t.Errorf("%s: not noticed", name)
		}
	}
}
