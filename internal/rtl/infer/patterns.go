package infer

import (
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// maxArms bounds the depth of the multiplexers in front of a register.
const maxArms = 64

// patterns notes the counters and shift registers, which mapping can
// give a carry chain or a shift-register block.
func patterns(d *rtl.Design, m *rtl.Module) {
	x := newIndex(m)
	t := typesOf(d)
	for _, s := range x.states(t) {
		if s.w < 2 || s.typ != nil && s.typ.Kind == rtl.EnumType {
			continue
		}
		arms := x.arms(x.m.Cell(s.reg).Reg.D.Slice(s.at, s.w), maxArms)
		if x.counter(s, arms) {
			continue
		}
		x.shift(s, arms)
	}
	x.delays()
}

// loaded reports whether an arm other than those that match is neither
// a constant nor the register itself.
func (x *index) loaded(q rtl.Sig, arms []rtl.Sig,
	match func(rtl.Sig) bool,
) string {
	for _, a := range arms {
		if _, c := a.Const(); !c && !a.Same(q) && !match(a) {
			return "yes"
		}
	}
	return ""
}

// counter notes s if one of its next values is itself plus or minus a
// constant.
func (x *index) counter(s state, arms []rtl.Sig) bool {
	q := x.q(s)
	step := func(a rtl.Sig) string {
		if len(a) != 1 || a[0].Net == 0 || a[0].Lo != 0 {
			return ""
		}
		id := x.driver[a[0].Net]
		if id == 0 {
			return ""
		}
		c := x.m.Cell(id)
		if c.Kind != rtl.Add && c.Kind != rtl.Sub {
			return ""
		}
		l, r := x.r.Sig(c.A.Slice(0, s.w)), x.r.Sig(c.B.Slice(0, s.w))
		if c.Kind == rtl.Add && r.Same(q) {
			l, r = r, l
		}
		k, ok := r.Const()
		if !ok || !l.Same(q) || !k.Defined() ||
			strings.Trim(string(k), "0") == "" {
			return ""
		}
		neg := c.Kind == rtl.Sub
		if k.Bit(s.w-1) == rtl.One { // the shorter way round
			neg, k = !neg, negate(k)
		}
		v, ok := k.Uint64()
		switch {
		case !ok:
			return ""
		case neg:
			return "-" + strconv.FormatUint(v, 10)
		}
		return "+" + strconv.FormatUint(v, 10)
	}
	var steps []string
	for _, a := range arms {
		if k := step(a); k != "" && !slices.Contains(steps, k) {
			steps = append(steps, k)
		}
	}
	if len(steps) == 0 {
		return false
	}
	slices.Sort(steps)
	note(x.m, NoteCounter, s.path, x.m.Cell(s.reg).Srcs,
		rtl.Attr{Key: "step", Value: strings.Join(steps, " ")},
		rtl.Attr{Key: "width", Value: strconv.Itoa(s.w)},
		rtl.Attr{Key: "loads", Value: x.loaded(q, arms,
			func(a rtl.Sig) bool { return step(a) != "" })})
	return true
}

// negate returns the two's complement of a defined constant.
func negate(k rtl.Const) rtl.Const {
	b := []byte(k)
	carry := true
	for i := len(b) - 1; i >= 0; i-- {
		b[i] ^= 1 // '0' and '1' differ in the last bit
		if carry {
			carry = b[i] == '1'
			b[i] ^= 1
		}
	}
	return rtl.Const(b)
}

// shift notes s if one of its next values is itself, moved by at most
// half its width.
func (x *index) shift(s state, arms []rtl.Sig) {
	q := x.q(s)
	by := func(a rtl.Sig) int {
		for k := 1; k <= s.w/2; k++ {
			if s.w%k != 0 {
				continue
			}
			if a.Slice(k, s.w-k).Same(q.Slice(0, s.w-k)) {
				return k
			}
			if a.Slice(0, s.w-k).Same(q.Slice(k, s.w-k)) {
				return -k
			}
		}
		return 0
	}
	for _, a := range arms {
		k := by(a)
		if k == 0 {
			continue
		}
		dir, n := "left", k
		if k < 0 {
			dir, n = "right", -k
		}
		note(x.m, NoteShift, s.path, x.m.Cell(s.reg).Srcs,
			rtl.Attr{Key: "direction", Value: dir},
			rtl.Attr{Key: "stages", Value: strconv.Itoa(s.w / n)},
			rtl.Attr{Key: "width", Value: strconv.Itoa(n)},
			rtl.Attr{Key: "loads", Value: x.loaded(q, arms,
				func(b rtl.Sig) bool { return by(b) != 0 })})
		return
	}
}

// delays notes chains of registers that only pass a value on: the last
// register of each chain of at least two.
func (x *index) delays() {
	next := map[rtl.CellID]rtl.CellID{} // from a register to its reader
	prev := map[rtl.CellID]rtl.CellID{}
	for i := 1; i < len(x.m.Cells); i++ {
		id := rtl.CellID(i)
		if x.m.Cell(id).Kind != rtl.Dff {
			continue
		}
		from, ok := x.cell(x.m.Cell(id).Reg.D, rtl.Dff)
		if !ok || from == id || x.users(x.m.Cell(from).Y) != 1 ||
			!x.together(x.m.Cell(from).Reg, x.m.Cell(id).Reg) {
			continue
		}
		next[from], prev[id] = id, from
	}
	for i := 1; i < len(x.m.Cells); i++ {
		id := rtl.CellID(i)
		if prev[id] == 0 || next[id] != 0 {
			continue
		}
		n, first := 1, id
		srcs := slices.Clone(x.m.Cell(id).Srcs)
		for prev[first] != 0 {
			first = prev[first]
			srcs = rtl.MergeSrcs(srcs, x.m.Cell(first).Srcs)
			n++
		}
		note(x.m, NoteShift, x.m.Net(x.m.Cell(id).Y).Name, srcs,
			rtl.Attr{Key: "first",
				Value: x.m.Net(x.m.Cell(first).Y).Name},
			rtl.Attr{Key: "stages", Value: strconv.Itoa(n)},
			rtl.Attr{Key: "width",
				Value: strconv.Itoa(x.m.Net(x.m.Cell(id).Y).Width)})
	}
}

// together reports whether two registers have the same clock, enable
// and reset signals.
func (x *index) together(a, b *rtl.Reg) bool {
	return x.same(a.Clock, b.Clock) && a.ClockNeg == b.ClockNeg &&
		x.same(a.En, b.En) && a.Reset == b.Reset &&
		x.same(a.Rst, b.Rst) && a.RstLow == b.RstLow
}
