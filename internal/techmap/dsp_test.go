package techmap_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
)

// randomMac returns a multiplication, and if acc a register that sums
// up the products under random controls.
func randomMac(seed uint64, acc bool) *rtl.Design {
	r := rtltest.NewRand(seed)
	m := rtl.NewModule("top")
	d := &rtl.Design{Top: "top", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	in := func(name string, w int) rtl.Sig {
		return m.Sig(b.Port(name, rtl.In, w))
	}
	clk := in("clk", 1)
	most := 40
	if acc {
		most = 16
	}
	wa, wb := 5+r.Intn(most-4), 6+r.Intn(most-5)
	x, y := in("a", wa), in("b", wb)
	signed := r.Bool(2)
	if r.Bool(4) {
		x = x.Extend(wa+r.Intn(20), r.Bool(2))
	}
	w := x.Width() + y.Width()
	if !acc {
		w = max(1, w-8+r.Intn(12))
		out := b.Port("p", rtl.Out, w)
		if r.Bool(2) {
			b.Assign(out, b.MulTo(w, x, y, signed))
		} else {
			b.Assign(out, b.Macc(w, x, y, in("c", 1+r.Intn(w)), signed,
				r.Bool(2)))
		}
		return d
	}
	w = min(32, max(11, w-4+r.Intn(12)))
	q := b.Port("q", rtl.Out, w)
	own, sum := m.Sig(q), rtl.Sig(nil)
	mul := func() rtl.Sig {
		p := b.MulTo(x.Width()+y.Width(), x, y, signed)
		return p.Extend(max(w, p.Width()), signed).Slice(0, w)
	}
	switch r.Intn(5) {
	case 0:
		sum = b.Add(own, mul())
	case 1:
		sum = b.Add(mul(), own)
	case 2:
		sum = b.Sub(own, mul())
	default:
		sum = b.Macc(w, x, y, own, signed, r.Bool(2))
	}
	loads := 1
	for range r.Intn(3) {
		other := own
		if loads > 0 && r.Bool(2) {
			loads--
			if other = in("v", w); r.Bool(2) {
				other = rtl.C(r.Const(w, "01"))
			}
		}
		s := in(b.Name("s"), 1)
		if r.Bool(2) {
			sum = b.Mux(s, sum, other)
		} else {
			sum = b.Mux(s, other, sum)
		}
	}
	reg := rtl.Reg{Clock: clk, ClockNeg: r.Bool(3), D: sum}
	if r.Bool(2) {
		reg.En = in("en", 1)
	}
	switch {
	case r.Bool(3):
		reg.Reset, reg.Value = rtl.ResetAsync, rtl.Fill(w, rtl.Zero)
	case loads > 0 && r.Bool(2):
		reg.Reset, reg.Value = rtl.ResetSync, r.Const(w, "01")
		reg.EnGatesReset = len(reg.En) > 0 && r.Bool(2)
	}
	if reg.Reset != rtl.ResetNone {
		reg.Rst, reg.RstLow = in("rst", 1), r.Bool(2)
	}
	if r.Bool(5) { // stays outside
		reg.Init, reg.InitFrom = rtl.Fill(w, rtl.Zero), rtl.InitDecl
	}
	b.Dff(q, reg)
	return d
}

func TestMultipliers(t *testing.T) {
	o := techmap.Options{DSP: true}
	for _, acc := range []bool{false, true} {
		used, inside, caught, faults := 0, 0, 0, 0
		for seed := range 80 * *more {
			d := randomMac(seed, acc)
			if err := rtl.Validate(d); err != nil {
				t.Fatalf("%d: %v", seed, err)
			}
			out, rep, err := techmap.Map(d, o)
			if err != nil {
				t.Fatalf("%d: %v", seed, err)
			}
			if rep.DSPs > 0 {
				used++
			}
			if acc && rep.DSPs == 1 && rep.FFs == 0 && rep.Carries == 0 {
				inside++
			}
			_, unknown, err := same(d, out, seed, 80)
			if err != nil || unknown > 0 {
				t.Errorf("%v %d: %d unknown, %v", acc, seed, unknown, err)
				continue
			}
			for _, pin := range []string{"A", "C", "CE", "OLOADTOP"} {
				bad := inject(t, out, fault{pin, func(_ *rtltest.Rand,
					n *rtl.Instance,
				) bool {
					return n.Of == "SB_MAC16" && setPin(n, pin, rtl.One)
				}}, rtltest.NewRand(seed))
				if bad == nil || !acc && pin != "A" {
					continue
				}
				faults++
				if _, _, err := same(d, bad, seed, 80); err != nil {
					caught++
				}
			}
		}
		t.Logf("accumulate %v: %d with blocks, %d all inside, "+
			"%d of %d faults caught", acc, used, inside, caught, faults)
		if used < 65 || acc && inside < 50 || 2*caught < faults {
			t.Error("too few")
		}
	}
	o.Device = techmap.HX1K
	if _, _, err := techmap.Map(randomMac(1, false), o); err == nil {
		t.Error("blocks for a device without them")
	}
}
