package rtltest_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

// loads is a register r with an asynchronous load, whose load value is
// ready or not when the load ends: r loads d while en is 1, and both
// come from inputs. If glitch, gate differs from gold in which of the
// two changes wins.
func loads(late bool) *rtl.Design {
	d := &rtl.Design{Top: "top"}
	m := rtl.NewModule("top")
	d.Modules = append(d.Modules, m)
	b := rtl.NewBuilder(d, m)
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	en, x := m.Sig(b.Port("en", rtl.In, 1)), m.Sig(b.Port("x", rtl.In, 1))
	q := b.Port("q", rtl.Out, 1)
	// s follows en through an asynchronous load, one event later.
	s := b.Net("s", 1)
	b.Dff(s, rtl.Reg{Clock: clk, D: m.Sig(s), Reset: rtl.ResetLoad,
		Rst: rtl.C("1"), Load: en, Init: "0", InitFrom: rtl.InitDecl})
	rst := en
	if late {
		rst = m.Sig(s)
	}
	b.Dff(q, rtl.Reg{Clock: clk, D: m.Sig(q), Reset: rtl.ResetLoad,
		Rst: rst, Load: x, Init: "0", InitFrom: rtl.InitDecl})
	return d
}

// TestRaced: a wire that is slow explains a register that loads the
// value of the next instant. It does not explain an inverted output, and
// two runs that agree are no race.
func TestRaced(t *testing.T) {
	gold, gate := loads(false), loads(true)
	for _, d := range []*rtl.Design{gold, gate} {
		if err := rtl.Validate(d); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := rtltest.Refines(gold, gate, 1, 60); err == nil {
		t.Fatal("the designs agree")
	}
	if ok, err := rtltest.Raced(gold, gate, 1, 60); !ok || err != nil {
		t.Errorf("a race: %v, %v", ok, err)
	}
	if ok, err := rtltest.Raced(gold, gold, 1, 60); ok || err != nil {
		t.Errorf("no mismatch: %v, %v", ok, err)
	}
	bad := loads(false)
	m := bad.Module("top")
	for i := range m.Cells {
		if r := m.Cells[i].Reg; r != nil && r.Load[0].Net ==
			m.FindNet("x") {
			r.Load = rtl.NewBuilder(bad, m).Not(r.Load)
		}
	}
	if ok, err := rtltest.Raced(gold, bad, 1, 60); ok || err != nil {
		t.Errorf("an inverted output: %v, %v", ok, err)
	}
}

// TestWitness: with its latches open the witness is the design, so that
// a search never starts for a design and itself.
func TestWitness(t *testing.T) {
	for _, c := range []rtltest.Config{
		{}, {Hier: true, Defined: true}, {Clocks: true}, {Mems: true},
		{Latches: true}, rtltest.All,
	} {
		for seed := range uint64(30) {
			d := rtltest.Random(seed, c)
			if _, _, err := rtltest.Refines(d, d, seed, 40); err != nil {
				continue
			}
			if ok, err := rtltest.Raced(d, d, seed, 40); ok ||
				err != nil {
				t.Errorf("%+v %d: %v, %v", c, seed, ok, err)
			}
		}
	}
}
