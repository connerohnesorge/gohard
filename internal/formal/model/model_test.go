package model_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/formal/mc"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// design is a small design under construction with a clock.
type design struct {
	*rtl.Builder
	d   *rtl.Design
	clk rtl.Sig
}

func newDesign() design {
	d := &rtl.Design{Top: "top"}
	m := rtl.NewModule("top")
	d.Modules = append(d.Modules, m)
	b := rtl.NewBuilder(d, m)
	return design{b, d, m.Sig(b.Port("clk", rtl.In, 1))}
}

func (x design) in(name string, w int) rtl.Sig {
	return x.M.Sig(x.Port(name, rtl.In, w))
}

// reg adds a register with the next value that f makes of its output.
func (x design) reg(name string, r rtl.Reg, w int,
	f func(q rtl.Sig) rtl.Sig,
) rtl.Sig {
	n := x.Net(name, w)
	r.D = f(x.M.Sig(n))
	if r.Clock == nil {
		r.Clock = x.clk
	}
	x.Dff(n, r)
	return x.M.Sig(n)
}

func (x design) assert(name string, a rtl.Sig) {
	x.Property(rtl.Assert, name, a, rtl.C("1"))
}

// verdicts checks every property and returns "holds", "reached" or
// "unknown" by name, and the length of the trace if there is one.
func verdicts(t *testing.T, x design, o model.Options) (
	map[string]string, map[string]int, *model.Model,
) {
	t.Helper()
	if err := rtl.Validate(x.d); err != nil {
		t.Fatal(err)
	}
	m, err := model.Build(x.d, "top", o)
	if err != nil {
		t.Fatal(err)
	}
	g, err := m.Blast(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	out, at := map[string]string{}, map[string]int{}
	for i, p := range m.Props {
		r, err := mc.Check(g.Graph, i, mc.Options{Budget: 20_000_000})
		if err != nil {
			t.Fatal(err)
		}
		out[p.Name] = r.Verdict.String()
		if r.Trace != nil {
			at[p.Name] = len(r.Trace.Inputs)
		}
	}
	return out, at, m
}

func want(t *testing.T, got map[string]string, pairs ...string) {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if got[pairs[i]] != pairs[i+1] {
			t.Errorf("%s: %s, want %s", pairs[i], got[pairs[i]],
				pairs[i+1])
		}
	}
}

// counter counts from 0 to 9 with a reset of the kind.
func counter(k rtl.ResetKind, from rtl.InitFrom) design {
	x := newDesign()
	rst := x.in("rst", 1)
	q := x.reg("q", rtl.Reg{
		Reset: k, Rst: rst, Value: "0000", Init: "0000", InitFrom: from,
	}, 4, func(q rtl.Sig) rtl.Sig {
		return x.Mux(x.Eq(q, rtl.C("1001")), rtl.C("0000"),
			x.Add(q, rtl.C("0001")))
	})
	x.assert("below10", x.Binary(rtl.Lt, q, rtl.C("1010"), false))
	x.assert("below9", x.Binary(rtl.Lt, q, rtl.C("1001"), false))
	x.Property(rtl.Cover, "nine", x.Eq(q, rtl.C("1001")), rtl.C("1"))
	x.Property(rtl.Cover, "ten", x.Eq(q, rtl.C("1010")), rtl.C("1"))
	return x
}

func TestCounter(t *testing.T) {
	for _, k := range []rtl.ResetKind{rtl.ResetSync, rtl.ResetAsync} {
		for _, c := range []model.Clocking{model.Cycle, model.Instant} {
			got, at, m := verdicts(t, counter(k, rtl.InitDecl),
				model.Options{Clocking: c})
			want(t, got, "below10", "holds", "below9", "reached",
				"nine", "reached", "ten", "holds", "$alive", "reached")
			if len(m.Resets) != 1 || m.Resets[0].Net != "rst" {
				t.Errorf("resets are %+v", m.Resets)
			}
			if n := at["nine"]; c == model.Cycle && n != 11 {
				t.Errorf("nine after %d steps, want 1 of reset and 10", n)
			}
		}
	}
}

// Without a reset nothing says where a register starts, and its
// declared value does not count unless asked (Q3).
func TestPowerUp(t *testing.T) {
	build := func() design {
		x := newDesign()
		q := x.reg("q", rtl.Reg{Init: "00", InitFrom: rtl.InitDecl}, 2,
			func(q rtl.Sig) rtl.Sig { return q })
		x.assert("zero", x.Eq(q, rtl.C("00")))
		return x
	}
	got, _, _ := verdicts(t, build(), model.Options{})
	want(t, got, "zero", "reached")
	got, _, _ = verdicts(t, build(), model.Options{KeepInit: true})
	want(t, got, "zero", "holds")
	// And a reset that is not applied gives no value either.
	got, _, _ = verdicts(t, counter(rtl.ResetSync, rtl.InitDecl),
		model.Options{Reset: model.ResetFree})
	want(t, got, "below10", "reached")
}

// A reset between two edges is seen although it is over at the edge.
func TestPulse(t *testing.T) {
	x := newDesign()
	rst := x.in("rst", 1)
	r := rtl.Reg{
		Reset: rtl.ResetAsync, Rst: rst, Value: "0", Init: "0",
		InitFrom: rtl.InitDecl,
	}
	a := x.reg("a", r, 1, func(rtl.Sig) rtl.Sig { return rtl.C("1") })
	// b is 1 if a was, at an edge without reset just before.
	r.Reset, r.Rst, r.Value = rtl.ResetNone, nil, ""
	b := x.reg("b", r, 1, func(rtl.Sig) rtl.Sig { return a })
	c := x.reg("c", r, 1, func(rtl.Sig) rtl.Sig { return x.Not(rst) })
	// b and c: a was 1 before the edge, and stays 1 without a reset.
	x.assert("kept", x.Not(x.And(x.And(b, c),
		x.And(x.Not(a), x.Not(rst)))))
	for _, k := range []model.Clocking{model.Cycle, model.Instant} {
		got, _, m := verdicts(t, x, model.Options{Clocking: k})
		want(t, got, "kept", "reached")
		if m.Encoding != k {
			t.Errorf("encoding %v", m.Encoding)
		}
		got, _, _ = verdicts(t, x, model.Options{
			Clocking: k, Reset: model.ResetOnce,
		})
		want(t, got, "kept", "holds")
	}
}

// A counter that clears itself through its asynchronous reset settles,
// and an oscillator is no reason to prove anything.
func TestSelfReset(t *testing.T) {
	x := newDesign()
	n := x.Net("q", 3)
	q := x.M.Sig(n)
	x.Dff(n, rtl.Reg{
		Clock: x.clk, D: x.Add(q, rtl.C("001")),
		Reset: rtl.ResetAsync, Rst: x.Binary(rtl.Ge, q, rtl.C("101"),
			false), Value: "000",
	})
	x.assert("below5", x.Binary(rtl.Lt, q, rtl.C("101"), false))
	got, _, _ := verdicts(t, x, model.Options{})
	want(t, got, "below5", "holds", "$settles", "holds")

	x = newDesign()
	n = x.Net("q", 1)
	q = x.M.Sig(n)
	x.Dff(n, rtl.Reg{
		Clock: x.clk, D: q, Reset: rtl.ResetLoad, Rst: rtl.C("1"),
		Load: x.Not(q),
	})
	x.assert("any", q)
	got, _, _ = verdicts(t, x, model.Options{})
	want(t, got, "$settles", "reached")
}

func TestAssume(t *testing.T) {
	build := func(contradict bool) design {
		x := counter(rtl.ResetSync, rtl.InitDecl)
		a := x.in("a", 1)
		x.assert("is_1", a)
		x.Property(rtl.Assume, "a_is_1", a, rtl.C("1"))
		if contradict {
			x.Property(rtl.Assume, "a_is_0", x.Not(a), rtl.C("1"))
		}
		return x
	}
	got, _, m := verdicts(t, build(false), model.Options{})
	want(t, got, "is_1", "holds", "below9", "reached", "$alive", "reached")
	if len(m.PropInfo) != len(m.Props)-1 || m.Alive != len(m.Props)-1 {
		t.Errorf("Alive is %d of %d", m.Alive, len(m.Props))
	}
	// Everything holds, but it is seen that this means nothing.
	got, _, _ = verdicts(t, build(true), model.Options{})
	want(t, got, "below9", "holds", "$alive", "holds")
}

// A reset that an assumption is about is left to it.
func TestAssumedReset(t *testing.T) {
	x := counter(rtl.ResetSync, rtl.InitDecl)
	x.Property(rtl.Assume, "no_reset",
		x.Not(x.M.Sig(x.M.FindNet("rst"))), rtl.C("1"))
	got, _, m := verdicts(t, x, model.Options{})
	want(t, got, "below10", "reached", "$alive", "reached")
	if len(m.Resets) != 0 {
		t.Errorf("resets are %+v", m.Resets)
	}
}

// A synchronizer needs as many edges as it has registers.
func TestResetDepth(t *testing.T) {
	x := newDesign()
	rst := x.in("rst_n", 1)
	free := rtl.Reg{}
	s1 := x.reg("s1", free, 1, func(rtl.Sig) rtl.Sig { return rst })
	s2 := x.reg("s2", free, 1, func(rtl.Sig) rtl.Sig { return s1 })
	q := x.reg("q", rtl.Reg{
		Reset: rtl.ResetSync, Rst: s2, RstLow: true, Value: "1",
	}, 1, func(q rtl.Sig) rtl.Sig { return q })
	x.assert("set", q)
	got, _, m := verdicts(t, x, model.Options{})
	want(t, got, "set", "holds")
	if len(m.Resets) != 1 || !m.Resets[0].Low || m.ResetSteps != 3 {
		t.Errorf("%d steps of %+v", m.ResetSteps, m.Resets)
	}
}

// Two drivers inside the design must agree, whoever reads the bus.
func TestBus(t *testing.T) {
	x := newDesign()
	e1, e2 := x.in("e1", 1), x.in("e2", 1)
	bus := x.Net("bus", 1)
	x.M.Nets[bus].Tri = true
	x.Tribuf(x.M.Sig(bus), rtl.C("1"), e1)
	x.Tribuf(x.M.Sig(bus), rtl.C("0"), e2)
	got, _, _ := verdicts(t, x, model.Options{Clocking: model.Instant})
	want(t, got, "bus.drivers", "reached")
	x.Property(rtl.Assume, "one", x.Not(x.And(e1, e2)), rtl.C("1"))
	got, _, _ = verdicts(t, x, model.Options{Clocking: model.Instant})
	want(t, got, "bus.drivers", "holds")
}

// A memory beyond the limit reads as anything, and is named.
func TestLargeMemory(t *testing.T) {
	x := newDesign()
	a := x.in("a", 4)
	out := x.Net("q", 1)
	x.Memory("ram", rtl.Memory{
		Width: 1, Depth: 16,
		Writes: []rtl.WritePort{{
			Clock: x.clk, Addr: a, Data: rtl.C("0"), En: rtl.C("1"),
		}},
		Reads: []rtl.ReadPort{{Addr: a, Data: out}},
	})
	old := x.reg("old", rtl.Reg{}, 4,
		func(rtl.Sig) rtl.Sig { return a })
	seen := x.reg("seen", rtl.Reg{
		Init: "0", InitFrom: rtl.InitReset, Reset: rtl.ResetSync,
		Rst: rtl.C("0"), Value: "0",
	}, 1, func(rtl.Sig) rtl.Sig { return rtl.C("1") })
	x.M.Net(seen[0].Net).SetAttr(rtl.AttrExact, "1")
	x.assert("written", x.Not(x.And(seen,
		x.And(x.Eq(a, old), x.M.Sig(out)))))
	got, _, m := verdicts(t, x, model.Options{})
	want(t, got, "written", "holds")
	if len(m.Free) != 0 {
		t.Errorf("free: %v", m.Free)
	}
	got, _, m = verdicts(t, x, model.Options{MemBits: 15})
	want(t, got, "written", "reached")
	if len(m.Free) != 1 || m.Free[0] != "ram" {
		t.Errorf("free: %v", m.Free)
	}
}

// Two builds are the same, whatever the order of maps.
func TestBuildDeterministic(t *testing.T) {
	x := counter(rtl.ResetAsync, rtl.InitDecl)
	var first string
	for range 5 {
		m, err := model.Build(x.d, "top", model.Options{
			Clocking: model.Instant,
		})
		if err != nil {
			t.Fatal(err)
		}
		g, err := m.Blast(1 << 20)
		if err != nil {
			t.Fatal(err)
		}
		text := string(g.ASCII())
		if first == "" {
			first = text
		} else if text != first {
			t.Fatal("the models differ")
		}
	}
}
