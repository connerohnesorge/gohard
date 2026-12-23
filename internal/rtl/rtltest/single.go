package rtltest

import "github.com/connerohnesorge/gohard/v3/internal/rtl"

// Single returns a design whose top module has one combinational cell
// of kind k between its ports a, b, c, s and y. The seed chooses the
// widths, up to 70 bits where the cost allows it, and the flags.
func Single(seed uint64, k rtl.Kind) *rtl.Design {
	r := NewRand(seed)
	widths := []int{1, 2, 3, 4, 5, 7, 8, 9, 16, 31, 33, 64, 70}
	pick := func() int { return widths[r.Intn(len(widths))] }
	w := pick()
	wa, wb, wc, ws := w, w, 0, 0
	switch k {
	case rtl.Not, rtl.Neg:
		wb = 0
	case rtl.ReduceAnd, rtl.ReduceOr, rtl.ReduceXor:
		w, wb = 1, 0
	case rtl.Mul, rtl.Macc:
		w = min(w, 33)
		wa, wb = min(pick(), 33), min(pick(), 33)
		if k == rtl.Macc {
			wc = min(pick(), 33)
		}
	case rtl.Div, rtl.Mod, rtl.ModFloor:
		w = min(w, 33)
		wa, wb = w, w
	case rtl.Shl, rtl.Shr, rtl.Sshr:
		wb = 1 + r.Intn(8)
	case rtl.Shiftx:
		wa, wb = pick(), 1+r.Intn(8)
	case rtl.Eq, rtl.Ne, rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge:
		w = 1
	case rtl.Mux:
		ws = 1
	case rtl.Pmux:
		ws = 1 + r.Intn(4)
		wb = w * ws
	case rtl.Bmux:
		ws, wb = 1+r.Intn(3), 0
		wa = w << ws
	case rtl.Demux:
		ws, wb = 1+r.Intn(3), 0
		w = wa << ws
	}
	m := rtl.NewModule("top")
	m.Entity = "top"
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	port := func(name string, w int) rtl.Sig {
		if w == 0 {
			return nil
		}
		return m.Sig(b.Port(name, rtl.In, w))
	}
	c := rtl.Cell{
		Kind: k, Signed: k.TakesSigned() && r.Bool(2),
		Sub: k == rtl.Macc && r.Bool(2),
		A:   port("a", wa), B: port("b", wb), C: port("c", wc),
		S: port("s", ws),
	}
	b.Hint = "y"
	b.Cell(c, b.Port("y", rtl.Out, w), 0)
	return d
}
