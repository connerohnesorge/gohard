package export_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

// stepIL is a flat module as Yosys leaves it for Step: a register with
// an asynchronous reset behind an alias, and one without.
const stepIL = `module \top
  wire input 1 \clk
  wire input 2 \rst
  wire width 2 input 3 \d
  wire width 2 output 4 \q
  attribute \init 2'10
  attribute \src "top.vhd:1.1-1.5"
  wire width 2 \held
  wire width 2 $1
  wire width 3 \cut0
  wire \cut1
  cell $adff $2
    parameter \ARST_POLARITY HOW
    parameter \ARST_VALUE 2'01
    parameter \CLK_POLARITY 1'1
    parameter \WIDTH 2
    connect \ARST \rst
    connect \CLK \clk
    connect \D \d
    connect \Q $1
  end
  cell $dff $3
    parameter \CLK_POLARITY 1'1
    parameter \WIDTH 1
    connect \CLK \clk
    connect \D \held [0]
    connect \Q \held [1]
  end
  connect \held [0] $1 [0]
  connect \q $1
  connect \cut0 { 1'0 $1 }
  connect \cut1 \held [1]
end
`

func stepModule(t *testing.T, src string) *export.Module {
	t.Helper()
	n, err := export.ReadRTLIL([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	return n.Modules[0]
}

// stepBuilder adds ports with less text.
type stepBuilder struct{ *rtl.Builder }

func newStepBuilder(d *rtl.Design) stepBuilder {
	m := rtl.NewModule("top")
	d.Top, d.Modules = "top", []*rtl.Module{m}
	return stepBuilder{rtl.NewBuilder(d, m)}
}

func (b stepBuilder) Input(name string, w int) rtl.Sig {
	return b.M.Sig(b.Port(name, rtl.In, w))
}

func (b stepBuilder) Output(name string, s rtl.Sig) {
	b.Assign(b.Port(name, rtl.Out, s.Width()), s)
}

func stepDesign() *rtl.Design {
	d := &rtl.Design{Top: "top"}
	b := newStepBuilder(d)
	clk := b.Input("clk", 1)
	b.Input("rst", 1)
	in := b.Input("d", 2)
	q := b.Net("r", 2)
	b.Dff(q, rtl.Reg{Clock: clk, D: in})
	b.Output("q", b.M.Sig(q))
	return d
}

func TestStep(t *testing.T) {
	d := stepDesign()
	cuts := []export.Cut{{Name: "cut0", Width: 3}, {Name: "cut1", Width: 1}}
	high := strings.Replace(stepIL, "HOW", "1'1", 1)
	low := strings.Replace(stepIL, "HOW", "1'0", 1)
	out, err := export.Step(d, stepModule(t, high), stepModule(t, low),
		cuts)
	if err != nil {
		t.Fatal(err)
	}
	// SymbiYosys starts from the init of any wire: the step would be from
	// the first state only.
	if s := string(out); strings.Contains(s, `\init`) ||
		!strings.Contains(s, `\src "top.vhd`) {
		t.Errorf("a wire has the init of its register, or lost all:\n%s", s)
	}
	n, err := export.ReadRTLIL(out)
	if err != nil {
		t.Fatal(err)
	}
	// The miter names ports that xprop makes, so only the parts are read.
	mux := map[string]string{}
	for _, id := range []string{`\gold`, `\gate`} {
		m := n.Module(id)
		if m == nil {
			t.Fatalf("no module %s", id)
		}
		ports := map[string]int{}
		for _, w := range m.Wires {
			if w.Port > 0 {
				ports[w.ID] = w.Width
			}
		}
		for p, w := range map[string]int{
			`\cut0.state`: 2, `\cut0.now`: 2, `\cut0.next`: 2,
			`\cut1.state`: 1, `\cut1.now`: 1, `\cut1.next`: 1, `\q`: 2,
		} {
			if ports[p] != w {
				t.Errorf("%s: port %s has %d bits, want %d", id, p,
					ports[p], w)
			}
		}
		for _, c := range m.Cells {
			if strings.Contains(c.Type, "dff") {
				t.Errorf("%s still has the register %s", id, c.ID)
			}
			if c.Type == "$mux" {
				a, _ := c.Port("A").Const()
				b, _ := c.Port("B").Const()
				mux[id] += string(a + "/" + b + " ")
			}
		}
	}
	// The reset value is chosen by a 1 in gold and by a 0 in gate.
	if mux[`\gold`] != "/01 /01 " || mux[`\gate`] != "01/ 01/ " {
		t.Errorf("reset values %q", mux)
	}
	miter := string(out[strings.Index(string(out), `module \miter`):])
	for _, want := range []string{
		`connect \cut0.state $gate$cut0.now`, // gold has gate's state
		`connect \cut0.state \cut0.state`,
		`cell $assume \same.cut0.now`, `cell $assert \same.cut0.next`,
		`cell $assert \same.q`,
	} {
		if !strings.Contains(miter, want) {
			t.Errorf("the miter has no %s:\n%s", want, miter)
		}
	}
}

func TestStepRejects(t *testing.T) {
	d := stepDesign()
	good := strings.Replace(stepIL, "HOW", "1'1", 1)
	all := []export.Cut{{Name: "cut0", Width: 3}, {Name: "cut1", Width: 1}}
	// A second module where bit 0 of cut0 is logic, not a register.
	logic := strings.Replace(good, `connect \cut0 { 1'0 $1 }`,
		`connect \cut0 { 1'0 $1 [1] \d [0] }`, 1)
	gone := strings.Replace(good, `connect \cut1 \held [1]`, "", 1)
	falling := strings.ReplaceAll(good, `\CLK_POLARITY 1'1`,
		`\CLK_POLARITY 1'0`)
	mixed := strings.Replace(good, `\CLK_POLARITY 1'1`,
		`\CLK_POLARITY 1'0`, 1)
	other := strings.Replace(good, `\CLK \clk`, `\CLK \rst`, 1)
	loop := strings.Replace(good, `connect \cut1 \held [1]`,
		"wire $4\n  connect \\cut1 $4\n  connect $4 \\cut1", 1)
	for _, c := range []struct {
		name, gold, gate string
		cuts             []export.Cut
		want             string
	}{
		{"uncut", good, good, all[:1], `gold: 1 register bits are in no ` +
			`cut`},
		{"missing", good, good, []export.Cut{{Name: "cut9", Width: 1}},
			"gold: no wire cut9 of 1 bits"},
		{"width", good, good, []export.Cut{{Name: "cut1", Width: 2}},
			"gold: no wire cut1 of 2 bits"},
		{"one side", good, logic, all, "gate: bit 0 of cut0 is a " +
			"register only on the other side"},
		// Only gold may lack a register that nothing reads.
		{"gone", good, gone, all, "gate: bit 0 of cut1 is a register " +
			"only on the other side"},
		{"gone from gold", gone, good, all, "gold: 1 register bits " +
			"are in no cut"},
		{"edges", good, falling, all, "the two change at different"},
		{"mixed", good, mixed, all, "gate: $3 has another clock edge"},
		{"clock", other, good, all, "gold: the clock of $2 is not clk"},
		{"loop", good, loop, all, "gate: "},
		{"narrow port", good, strings.Replace(good, `width 2 input 3 \d`,
			`width 1 input 3 \d`, 1), all, "gate: port d is an in of 1 " +
			"bits, not an in of 2"},
		{"other direction", strings.Replace(good, `input 2 \rst`,
			`output 2 \rst`, 1), good, all, "gold: port rst is an out"},
		{"one port more", good, strings.Replace(good, `wire \cut1`,
			"wire \\cut1\n  wire output 5 \\spare", 1), all,
			"gate: port spare is not in the design"},
		{"one port less", strings.Replace(good, `wire input 2 \rst`,
			`wire \rst`, 1), good, all, "gold: there is no port rst"},
	} {
		_, err := export.Step(d, stepModule(t, c.gold),
			stepModule(t, c.gate), c.cuts)
		if err == nil || !strings.HasPrefix(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestStepGone: a register that gold has dropped is x there, so it may
// hold anything in gate.
func TestStepGone(t *testing.T) {
	good := strings.Replace(stepIL, "HOW", "1'1", 1)
	i := strings.Index(good, "  cell $dff $3")
	j := i + strings.Index(good[i:], "  end\n") + len("  end\n")
	out, err := export.Step(stepDesign(), stepModule(t, good[:i]+good[j:]),
		stepModule(t, good), []export.Cut{
			{Name: "cut0", Width: 3}, {Name: "cut1", Width: 1},
		})
	if err != nil {
		t.Fatal(err)
	}
	gold, _, _ := strings.Cut(string(out), `module \gate`)
	for _, want := range []string{
		`connect \cut1.now 1'x`, `connect \cut1.next 1'x`,
	} {
		if !strings.Contains(gold, want) {
			t.Errorf("gold has no %s:\n%s", want, gold)
		}
	}
}

// TestSBYInputTypes: an integer input keeps to its range and an
// enumeration to its literals, as in every simulation.
func TestSBYInputTypes(t *testing.T) {
	d := &rtl.Design{Top: "top", Types: []rtl.Type{
		{Name: "small", Kind: rtl.IntType, Width: 4, Low: -5, High: 5},
		{Name: "full", Kind: rtl.IntType, Width: 4, Low: 0, High: 15},
		{Name: "state", Kind: rtl.EnumType, Width: 2,
			Literals: []rtl.Literal{{Name: "a", Code: "00"},
				{Name: "b", Code: "01"}, {Name: "c", Code: "10"}}},
	}}
	b := newStepBuilder(d)
	for _, p := range [][2]string{
		{"i", "small"}, {"f", "full"}, {"s", "state"},
	} {
		s := b.Input(p[0], d.Type(p[1]).Width)
		b.M.Net(s[0].Net).Type = p[1]
		b.Output("q"+p[0], s)
	}
	out, err := export.SBY(d, export.Equiv{})
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{
		`cell $assume \type.i`: 1, `cell $assume \type.f`: 0,
		`cell $assume \type.s`: 1, `cell $ge $ge$i`: 1,
		`connect \B 4'1011`: 1, `connect \B 4'0101`: 1,
		`cell $eq $eq$s$`: 3,
	} {
		if n := strings.Count(string(out), text); n != want {
			t.Errorf("%d of %q, want %d:\n%s", n, text, want, out)
		}
	}
}

// TestSBYTwoClockMemory: Yosys has no registers with two clocks.
func TestSBYTwoClockMemory(t *testing.T) {
	d := &rtl.Design{Top: "top"}
	b := newStepBuilder(d)
	c1, c2 := b.Input("c1", 1), b.Input("c2", 1)
	a, x := b.Input("a", 1), b.Input("x", 1)
	port := func(c rtl.Sig) rtl.WritePort {
		return rtl.WritePort{Addr: a, Data: x, En: rtl.C("1"), Clock: c}
	}
	n := b.Net("r", 1)
	b.Memory("m", rtl.Memory{Depth: 2, Width: 1,
		Reads:  []rtl.ReadPort{{Addr: a, Data: n}},
		Writes: []rtl.WritePort{port(c1), port(c2)}})
	b.Output("q", b.M.Sig(n))
	out, err := export.SBY(d, export.Equiv{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(out), "memory_map -formal") != 2 {
		t.Errorf("no formal memories:\n%s", out)
	}
}
