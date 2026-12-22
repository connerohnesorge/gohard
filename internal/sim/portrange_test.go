package sim

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
)

// upTo is the subtype integer range 0 to hi.
func upTo(hi int64) *eval.Type {
	t := *tInt
	t.Range = eval.Range{Right: hi}
	return &t
}

// rangeModel has s, driven with vals 10 apart, and its port p, whose
// subtype is 0 to 7, with the checks cs.
func rangeModel(init int64, vals []int64, cs ...RangeCheck) *Model {
	m := &Model{Testbench: "tb"}
	s := intSig(m, "s", init)
	p := m.AddSignal(Signal{Path: "tb.u.p", Type: upTo(7),
		Init: eval.Int(upTo(7), 3), Collapsed: true, Of: s})
	m.Processes = []Process{{Path: "tb.drv", Drivers: []Target{Whole(s)},
		Code: &fn{f: func(c *Ctx, n int) (Wait, error) {
			if n >= len(vals) {
				return forever()
			}
			return Wait{For: 10, HasFor: true}, assign(c, s, vals[n], 0)
		}}}}
	for i := range cs {
		cs[i].Sig, cs[i].N, cs[i].Of = p, 1, "s"
	}
	m.Ranges = cs
	return m
}

// TestRangeCheck: the run ends at the first value outside a check, with
// the first check that fails, and a clone has the same checks.
func TestRangeCheck(t *testing.T) {
	port := RangeCheck{Type: upTo(7), To: "port p", Elem: true,
		Inst: "tb.u"}
	conv := RangeCheck{Type: upTo(9), To: "narrow(s)", Inst: "tb.u"}
	for _, c := range []struct {
		init int64
		vals []int64
		cs   []RangeCheck
		want string
	}{
		{0, []int64{7, 0, 5}, []RangeCheck{port}, ""},
		{0, []int64{7, 12, 5}, []RangeCheck{port}, "value 12 of s is " +
			"out of range 0 to 7 of port p in tb.u at 10 fs"},
		{-1, []int64{7}, []RangeCheck{port}, "value -1 of s is out " +
			"of range 0 to 7 of port p in tb.u at 0 fs"},
		{0, []int64{8}, []RangeCheck{conv, port}, "value 8 of s is " +
			"out of range 0 to 7 of port p in tb.u at 0 fs"},
		{0, []int64{12}, []RangeCheck{conv, port}, "value 12 of s is " +
			"out of range 0 to 9 of narrow(s) in tb.u at 0 fs"},
	} {
		m := rangeModel(c.init, c.vals, c.cs...)
		k := mustKernel(t, m, Options{Writer: &rec{}})
		cl := k.Clone()
		for _, k := range []*Kernel{k, cl} {
			k.RunAll(7, nil)
			if k.Err() != nil {
				t.Fatal(k.Err())
			}
			var got []string
			for _, d := range k.Diagnostics() {
				got = append(got, d.Message)
			}
			if strings.Join(got, "\n") != c.want {
				t.Errorf("%d %v: %q, want %q", c.init, c.vals, got,
					c.want)
			}
		}
	}
}

// TestRangeCheckSpan: a check outside its signal is an error of the
// model, not a panic.
func TestRangeCheckSpan(t *testing.T) {
	m := rangeModel(0, nil)
	m.Ranges = []RangeCheck{{Sig: 1, First: 1, N: 1, Type: upTo(7)}}
	if _, err := New(m, Options{}); err == nil {
		t.Error("no error")
	}
}

// TestOwnValue: in the trace a port never has a value that its type has
// not: without a check of the net it shows its default value.
func TestOwnValue(t *testing.T) {
	_, r := run(t, rangeModel(12, []int64{5, 99, 6}), Options{})
	wantLines(t, r, "0 0 tb.s 12", "0 0 tb.u.p 3", "0 1 tb.s 5",
		"0 1 tb.u.p 5", "10 1 tb.s 99", "10 1 tb.u.p 3", "20 1 tb.s 6",
		"20 1 tb.u.p 6")
}

// TestLeafName names the leaves of nested composites.
func TestLeafName(t *testing.T) {
	i := eval.Int(tInt, 0)
	arr := func(lo, hi int64, dir eval.Dir, e ...eval.Value) eval.Value {
		return eval.Value{T: &eval.Type{Kind: eval.KindArray,
			Elem: e[0].T, Index: []*eval.Type{tInt}},
			B: []eval.Range{{Left: lo, Right: hi, Dir: dir}}, E: e}
	}
	inner := arr(3, 2, eval.Downto, i, i)
	r := eval.Value{T: &eval.Type{Kind: eval.KindRecord,
		Fields: []eval.Field{{Name: "a", Type: tInt},
			{Name: "b", Type: inner.T}}}, E: []eval.Value{i, inner}}
	grid := eval.Value{T: &eval.Type{Kind: eval.KindArray, Elem: tInt,
		Index: []*eval.Type{tInt, tInt}},
		B: []eval.Range{{Left: 1, Right: 2}, {Left: 5, Right: 7}},
		E: []eval.Value{i, i, i, i, i, i}}
	for _, c := range []struct {
		v    eval.Value
		leaf int
		want string
	}{
		{i, 0, ""}, {inner, 0, "(3)"}, {inner, 1, "(2)"},
		{r, 0, ".a"}, {r, 2, ".b(2)"},
		{arr(0, 1, eval.To, r, r), 4, "(1).b(3)"},
		{grid, 0, "(1, 5)"}, {grid, 2, "(1, 7)"}, {grid, 4, "(2, 6)"},
	} {
		if got := leafName(c.v, c.leaf); got != c.want {
			t.Errorf("leaf %d: %q, want %q", c.leaf, got, c.want)
		}
	}
}
