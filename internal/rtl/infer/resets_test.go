package infer_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
)

// TestResets: an input resets a register that gets a constant at one of
// its levels, whatever the enable and the data do with it.
func TestResets(t *testing.T) {
	const w = 2
	type in struct{ rst, a, d, q rtl.Sig }
	one, none := map[string]bool{"rst": true}, map[string]bool{}
	for _, c := range []struct {
		name string
		reg  func(b *rtl.Builder, x in) (d, en rtl.Sig)
		want map[string]bool
	}{
		{"zero", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			n := b.Not(x.rst)
			return b.And(x.d, rtl.Cat(n, n)), nil
		}, one},
		{"one of the bits set", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			return rtl.Cat(b.Or(x.d.Slice(1, 1), x.rst),
				b.And(x.d.Slice(0, 1), b.Not(x.rst))), nil
		}, one},
		{"active low", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			return b.And(x.d, rtl.Cat(x.rst, x.rst)), nil
		}, map[string]bool{"rst": false}},
		{"in the enable", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			n := b.Not(x.rst)
			return b.And(x.d, rtl.Cat(n, n)), b.Or(x.rst, x.a)
		}, one},
		{"behind the enable", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			n := b.Not(x.rst)
			return b.And(x.d, rtl.Cat(n, n)), x.a
		}, none},
		{"one bit only", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			return rtl.Cat(x.d.Slice(1, 1),
				b.And(x.d.Slice(0, 1), b.Not(x.rst))), nil
		}, none},
		{"with another one", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			n := b.Not(b.And(x.rst, x.a))
			return b.And(x.d, rtl.Cat(n, n)), nil
		}, none},
		{"follows it", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			return rtl.Cat(x.rst, b.Not(x.rst)), nil
		}, none},
		{"keeps the value", func(b *rtl.Builder, x in) (d, en rtl.Sig) {
			n := b.Not(x.rst)
			return b.Or(b.And(x.d, rtl.Cat(n, n)),
				b.And(x.q, rtl.Cat(x.rst, x.rst))), nil
		}, none},
	} {
		m := rtl.NewModule("top")
		d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
		b := rtl.NewBuilder(d, m)
		port := func(name string, n int) rtl.Sig {
			return m.Sig(b.Port(name, rtl.In, n))
		}
		x := in{rst: port("rst", 1), a: port("a", 1), d: port("d", w)}
		clk := port("clk", 1)
		q := b.Net("q", w)
		x.q = m.Sig(q)
		data, en := c.reg(b, x)
		b.Dff(q, rtl.Reg{Clock: clk, D: data, En: en})
		got, _ := infer.Resets(m, x.rst.Bits())
		level, ok := got[x.rst.Bits()[0]]
		want, has := c.want["rst"]
		if ok != has || level != want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestResetsBoth: an input that resets each of two registers at another
// level resets nothing.
func TestResetsBoth(t *testing.T) {
	m := rtl.NewModule("top")
	b := rtl.NewBuilder(&rtl.Design{Top: "top",
		Modules: []*rtl.Module{m}}, m)
	port := func(name string) rtl.Sig {
		return m.Sig(b.Port(name, rtl.In, 1))
	}
	clk, rst, d := port("clk"), port("rst"), port("d")
	for i, s := range []rtl.Sig{rst, b.Not(rst)} {
		level, both := infer.Resets(m, rst.Bits())
		if len(level) != i || len(both) != 0 {
			t.Errorf("%d registers: %v, both %v", i, level, both)
		}
		b.Dff(b.Net("q", 1), rtl.Reg{Clock: clk, D: b.And(d, s)})
	}
	level, both := infer.Resets(m, rst.Bits())
	if len(level) != 0 || !both[rst.Bits()[0]] {
		t.Errorf("%v, both %v", level, both)
	}
}
