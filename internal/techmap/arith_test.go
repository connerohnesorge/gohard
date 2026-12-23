package techmap_test

import (
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// arithmetic returns a design of sums that use each other: conditional
// additions as in testdata/lane.vhd, a carry bit that goes in or comes
// out, differences, comparisons, products and constants of any width and
// sign, with operands that many of them share. Every result is an
// output, also behind a register.
func arithmetic(seed uint64) *rtl.Design {
	r := rtltest.NewRand(seed)
	d := &rtl.Design{Top: "top"}
	m := rtl.NewModule("top")
	d.Modules = append(d.Modules, m)
	b := rtl.NewBuilder(d, m)
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	var pool []rtl.Sig
	for _, n := range []string{"a", "b", "c", "e"} {
		pool = append(pool, m.Sig(b.Port(n, rtl.In, 1+r.Intn(12))))
	}
	fit := func(s rtl.Sig, w int) rtl.Sig {
		n := s.Width()
		if n >= w {
			return s.Slice(r.Intn(n-w+1), w)
		}
		if r.Bool(2) {
			return rtl.Cat(rtl.C(rtl.Fill(w-n, rtl.Zero)), s)
		}
		for s.Width() < w {
			s = rtl.Cat(s.Slice(s.Width()-1, 1), s)
		}
		return s
	}
	operand := func(w int) rtl.Sig {
		if r.Bool(6) {
			return rtl.C(r.Const(w, "01"))
		}
		// The newest are the ends of the longest paths.
		n := len(pool)
		return fit(pool[max(r.Intn(n), r.Intn(n))], w)
	}
	for range 10 + r.Intn(14) {
		w := 1 + r.Intn(14)
		x, y, bit := operand(w), operand(w), operand(1)
		var s rtl.Sig
		switch r.Intn(10) {
		case 0, 1:
			s = b.Add(x, y)
		case 2, 3: // p + a if the bit is set, else p
			s = b.Mux(bit, b.Add(x, y), x)
		case 4:
			s = b.Sub(x, y)
		case 5: // a carry goes in
			s = b.Add(rtl.Cat(x, rtl.C("1")), rtl.Cat(y, bit)).Slice(1, w)
		case 6: // and comes out
			s = b.Add(rtl.Cat(rtl.C("0"), x), rtl.Cat(rtl.C("0"), y))
		case 7:
			k := []rtl.Kind{rtl.Lt, rtl.Le, rtl.Gt, rtl.Ge}[r.Intn(4)]
			s = b.Binary(k, x, y, r.Bool(2))
		case 8:
			s = b.MulTo(
				w,
				operand(1+r.Intn(5)),
				operand(1+r.Intn(5)),
				r.Bool(2),
			)
		default: // logic on a sum
			s = b.Xor(b.Add(x, y), operand(w))
		}
		if r.Bool(3) {
			q := b.Net("q", s.Width())
			b.Dff(q, rtl.Reg{Clock: clk, D: s, InitFrom: rtl.InitDecl,
				Init: rtl.Fill(s.Width(), rtl.Zero)})
			s = m.Sig(q)
		}
		pool = append(pool, s)
	}
	for _, s := range slices.Clone(pool[4:]) {
		b.Assign(b.Port("y", rtl.Out, s.Width()), s)
	}
	return d
}

// TestArithmetic: sums that share operands and carries do what the
// design says, however the mapper builds their chains, and a fault in a
// carry or a LUT shows.
func TestArithmetic(t *testing.T) {
	carries, shown, all := 0, 0, 0
	for seed := range 60 * *more {
		d := arithmetic(seed)
		for i, o := range []techmap.Options{
			{}, techmap.Eager(techmap.Options{Device: techmap.HX8K}),
		} {
			out, rep, err := techmap.Map(d, o)
			if err != nil {
				t.Fatalf("%d: %v", seed, err)
			}
			carries += rep.Carries
			if _, unknown, err := same(d, out, seed, 60); err != nil ||
				unknown > 0 {
				t.Errorf("%d: %d unknown, %v", seed, unknown, err)
				continue
			}
			if i == 0 || seed%4 > 0 {
				continue
			}
			r := rtltest.NewRand(seed)
			for _, f := range faults {
				if f.name != "carry" && f.name != "lut table" {
					continue
				}
				if bad := inject(t, out, f, r); bad != nil {
					all++
					if _, _, err := same(d, bad, seed, 60); err != nil {
						shown++
					}
				}
			}
		}
	}
	t.Logf("%d carries, %d of %d faults found", carries, shown, all)
	if carries < 1000 || shown*10 < all*8 {
		t.Errorf("%d carries, %d of %d faults found", carries, shown, all)
	}
}
