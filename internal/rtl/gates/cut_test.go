package gates_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/gates"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// A tangle is a few two-bit operators that read each other.
type tangle struct {
	kind rtl.Kind
	in   [3]int // 0 and 1 are inputs, the others operators
}

func (o tangle) eval(v []uint64) uint64 {
	a, b, s := v[o.in[0]], v[o.in[1]], v[o.in[2]]
	switch o.kind {
	case rtl.And:
		return a & b
	case rtl.Or:
		return a | b
	case rtl.Xor:
		return a ^ b
	case rtl.Add:
		return (a + b) & 3
	case rtl.Eq:
		if a == b {
			return 1
		}
		return 0
	}
	if s&1 == 1 { // mux: s, b, a
		return b
	}
	return a
}

// TestCut compares the design without loops with every solution of the
// one with them: a loop is only called defined if there is one, and
// then the values are those; and whatever holds of the result holds of
// each solution.
func TestCut(t *testing.T) {
	defined, open := 0, 0
	for seed := range uint64(400) {
		r := rtltest.NewRand(seed)
		ops := make([]tangle, 4)
		kinds := []rtl.Kind{rtl.And, rtl.Or, rtl.Xor, rtl.Add, rtl.Eq,
			rtl.Mux, rtl.Mux, rtl.Mux}
		d := &rtl.Design{Top: "top"}
		m := rtl.NewModule("top")
		d.Modules = []*rtl.Module{m}
		b := rtl.NewBuilder(d, m)
		nets := []rtl.NetID{b.Port("a", rtl.In, 2), b.Port("b", rtl.In, 2)}
		for i := range ops {
			ops[i].kind = kinds[r.Intn(len(kinds))]
			for k := range ops[i].in {
				ops[i].in[k] = r.Intn(len(ops) + 2)
			}
			nets = append(nets, b.Net(fmt.Sprintf("n%d", i), 2))
		}
		for i, o := range ops {
			x, y := m.Sig(nets[o.in[0]]), m.Sig(nets[o.in[1]])
			var z rtl.Sig
			switch o.kind {
			case rtl.Eq:
				z = rtl.Cat(rtl.C("0"), b.Eq(x, y))
			case rtl.Mux:
				z = b.Mux(m.Sig(nets[o.in[2]]).Slice(0, 1), y, x)
			default:
				z = b.Binary(o.kind, x, y, false)
			}
			b.Assign(nets[i+2], z)
		}
		var known []rtl.NetID
		var loops []rtl.Loop
		c, err := gates.Cut(d, limit, func(b *rtl.Builder, i int, l rtl.Loop,
			k rtl.Sig,
		) {
			n := b.Net(fmt.Sprintf("known%d", i), 1)
			b.Assign(n, k)
			known, loops = append(known, n), append(loops, l)
		})
		if err != nil {
			t.Fatal(seed, err)
		}
		if len(loops) == 0 {
			continue
		}
		if err := rtl.Validate(c); err != nil {
			t.Fatal(seed, err)
		}
		if n := len(c.Modules[0].Loops()); n > 0 {
			t.Fatalf("seed %d: %d loops are left", seed, n)
		}
		p, err := cycle.Compile(c, c.Top, cycle.Options{})
		if err != nil {
			t.Fatal(seed, err)
		}
		mc := p.New()
		names := func(n string) rtl.NetID { return p.Net(n) }
		for in := range uint64(16) {
			mc.SetUint(names("a"), in&3)
			mc.SetUint(names("b"), in>>2)
			if err := mc.Settle(); err != nil {
				t.Fatal(err)
			}
			var solutions [][]uint64
			for x := range uint64(256) {
				v := []uint64{in & 3, in >> 2, x & 3, x >> 2 & 3, x >> 4 & 3,
					x >> 6}
				ok := true
				for i, o := range ops {
					ok = ok && o.eval(v) == v[i+2]
				}
				if ok {
					solutions = append(solutions, v)
				}
			}
			all, some := true, false
			for i := range known {
				// It is x if it depends on a loop that is not defined.
				k := mc.Get(names(fmt.Sprintf("known%d", i)))
				all, some = all && k == "1", some || k == "0"
			}
			if !all && !some {
				t.Fatalf("seed %d: no loop is the first", seed)
			}
			if all {
				defined++
				if len(solutions) != 1 {
					t.Fatalf("seed %d, input %d: %d solutions of a loop that "+
						"is none: %v", seed, in, len(solutions), ops)
				}
			} else {
				open++
			}
			for i := range ops {
				got := string(mc.Get(names(fmt.Sprintf("n%d", i))))
				if all && !rtl.Const(got).Defined() {
					t.Fatalf("seed %d: n%d is %s", seed, i, got)
				}
				for bit := range 2 {
					g := got[1-bit]
					if g != '0' && g != '1' {
						continue
					}
					if slices.ContainsFunc(solutions, func(v []uint64) bool {
						return v[i+2]>>bit&1 != uint64(g-'0')
					}) {
						t.Fatalf("seed %d, input %d: n%d is %s, solutions %v "+
							"of %v", seed, in, i, got, solutions, ops)
					}
				}
			}
		}
	}
	if defined < 100 || open < 100 {
		t.Errorf("%d defined and %d open loops", defined, open)
	}
}
