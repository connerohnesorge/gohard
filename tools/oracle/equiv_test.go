package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

func equivFor(t *testing.T, name string) (*equivDesign, equivResult,
	[2]string,
) {
	t.Helper()
	x := &ctx{root: repoRoot(t), plans: map[string]any{}}
	e, err := equivTarget(x, target{Ref: entryRef{Name: name}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := readRepo(x.root, equivDir+"/"+name+".txt")
	if err != nil {
		t.Fatal(err)
	}
	gaps, err := equivReasons(x)
	if err != nil {
		t.Fatal(err)
	}
	return e, parseEquiv(b), gaps[name]
}

// TestEquivCheck: every way a recording can be wrong is found.
func TestEquivCheck(t *testing.T) {
	why := [2]string{"differs", "a reason"}
	for _, c := range []struct {
		design, name string
		change       func(r *equivResult, gap *[2]string)
		want         string // "" for none
	}{
		{"fsm-ok", "as recorded", nil, ""},
		{"fsm-ok", "stale", func(r *equivResult, _ *[2]string) {
			r.harness = "0"
		}, "another design"},
		{"fsm-ok", "harness that cannot fail", func(r *equivResult,
			_ *[2]string,
		) {
			r.fault = "NOT REFUTED (PASS): x"
		}, "no fault is refuted"},
		{"fsm-ok", "another fault", func(r *equivResult, _ *[2]string) {
			r.fault = "refuted: x"
		}, "or another one"},
		{"operators", "as recorded", nil, ""},
		{"operators", "silent patch", func(r *equivResult,
			_ *[2]string,
		) {
			r.patched = r.patched[1:]
		}, "abs i -> 0"},
		{"fsm-ok", "gap closed", func(_ *equivResult, g *[2]string) {
			*g = why
		}, "remove it from gaps.txt"},
		{"fsm-ok", "silent difference", func(r *equivResult,
			_ *[2]string,
		) {
			r.verdict = "differs"
		}, "without a reason"},
		{"fsm-ok", "silent undecided", func(r *equivResult,
			g *[2]string,
		) {
			r.verdict, *g = "undecided", why
		}, "without a reason"},
		{"fsm-ok", "explained", func(r *equivResult, g *[2]string) {
			r.verdict, *g = "differs", why
		}, ""},
		{"fsm-ok", "bounded", func(r *equivResult, _ *[2]string) {
			r.verdict = "bounded to 30 steps"
		}, ""},
		{"fsm-ok", "bounded less", func(r *equivResult, _ *[2]string) {
			r.verdict = "bounded to 3 steps"
		}, "want \"bounded to 30 steps\""},
		{"fsm-ok", "wrong proof", func(r *equivResult, _ *[2]string) {
			r.verdict = "inductive"
		}, "not what the proof can show"},
		{"fsm-ok", "no verdict", func(r *equivResult, _ *[2]string) {
			r.verdict = ""
		}, "no verdict"},
		{"fsm-ok", "rejected", func(r *equivResult, _ *[2]string) {
			r.verdict = "rejected"
		}, "now it is not so"},
		{"force", "as recorded", nil, ""},
		{"force", "other error", func(r *equivResult, _ *[2]string) {
			r.gohard = "x"
		}, "rejected with"},
		{"force", "accepted", func(r *equivResult, _ *[2]string) {
			r.verdict, r.fault = "proven", "refuted: x"
		}, "now it is not so"},
		{"shared-ram", "as recorded", nil, ""},
	} {
		e, r, gap := equivFor(t, c.design)
		if c.change != nil {
			c.change(&r, &gap)
		}
		got := strings.Join(e.check(r, gap), "\n")
		if (got == "") != (c.want == "") ||
			!strings.Contains(got, c.want) {
			t.Errorf("%s, %s: %q, want %q", c.design, c.name, got, c.want)
		}
	}
}

func TestEquivResult(t *testing.T) {
	r := equivResult{verdict: "inductive", fault: "refuted: a b",
		harness: "12", uncut: []string{"a", "b[1]"}, gohard: "x: y",
		ghdl: "accepts", shows: "same.q",
		patched: []string{"a ror n -> a"}}
	if got := parseEquiv(r.text("# v\n")); !reflect.DeepEqual(got, r) {
		t.Errorf("%+v, want %+v", got, r)
	}
}

func TestEquivMessages(t *testing.T) {
	for out, want := range map[string]string{
		"x\ntop.vhd:1:2:error: bad\nERROR: y\n": "rejects: " +
			"top.vhd:1:2:error: bad",
		"raised X : a.adb:1\nmore": "rejects: raised X : a.adb:1 more",
	} {
		if got := equivMessage(out); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
	out := `summary:   failed assertion miter.\same.b at x
summary:   failed assertion miter.\same.a at
summary:   failed assertion miter.\same.b at `
	if got := broken(out); got != "same.b same.a" {
		t.Errorf("broken: %q", got)
	}
}

func TestSbyMode(t *testing.T) {
	in := "[options]\nmode prove\n\n[engines]\nabc pdr\n"
	for _, c := range [][2]string{
		{string(sbyMode([]byte(in), "", 0, 5)),
			"[options]\ntimeout 5\nmode prove\n\n[engines]\nabc pdr\n"},
		{string(sbyMode([]byte(in), "bmc", 7, 5)), "[options]\ntimeout 5\n" +
			"mode bmc\ndepth 7\n\n[engines]\nsmtbmc yices\n"},
		{string(equivBaseMode([]byte(in), 5)), "[options]\ntimeout 5\n" +
			"mode bmc\ndepth 2\n\n[engines]\nabc bmc3\n"},
	} {
		if c[0] != c[1] {
			t.Errorf("%q, want %q", c[0], c[1])
		}
	}
}

// TestGHDLNames: the bits and names of a record register, an instance
// in a generate and a descending memory.
func TestGHDLNames(t *testing.T) {
	d := &rtl.Design{Top: "top", Types: []rtl.Type{
		{Name: "bit", Kind: rtl.BitType, Width: 1},
		{Name: "rec", Kind: rtl.RecordType, Width: 5, Fields: []rtl.Field{
			{Name: "en", Type: "bit"}, {Name: "x", Type: "vec"},
			{Name: "up", Type: "bit"}}},
		{Name: "vec", Kind: rtl.ArrayType, Width: 3, Left: 2, Downto: true,
			Elem: "bit"},
	}}
	// The IR has the first field highest and GHDL lowest.
	if got := ghdlBits(d, d.Type("rec"), 0, 5); !reflect.DeepEqual(got,
		[]int{4, 1, 2, 3, 0}) {
		t.Errorf("record bits %v", got)
	}
	sub, top := rtl.NewModule("sub"), rtl.NewModule("top")
	d.Modules = []*rtl.Module{sub, top}
	b := rtl.NewBuilder(d, sub)
	clk := sub.Sig(b.Port("clk", rtl.In, 1))
	in := sub.Sig(b.Port("i", rtl.In, 5))
	out := b.Port("o", rtl.Out, 5)
	sub.Net(out).Type = "rec"
	b.Dff(out, rtl.Reg{Clock: clk, D: in})
	r := b.Net("r", 5)
	sub.Net(r).Type = "rec"
	b.Dff(r, rtl.Reg{Clock: clk, D: in})
	addr := in.Slice(0, 2)
	q := b.Net("rd", 5)
	b.Memory("blk.ram", rtl.Memory{Depth: 4, Width: 5,
		Reads: []rtl.ReadPort{{Addr: addr, Data: q}},
		Writes: []rtl.WritePort{{Addr: b.Sub(rtl.C("11"), addr), Data: in,
			En: rtl.C("11111"), Clock: clk}}})
	c := rtl.NewBuilder(d, top)
	tc := top.Sig(c.Port("clk", rtl.In, 1))
	ti := top.Sig(c.Port("i", rtl.In, 5))
	c.Cell(rtl.Cell{Kind: rtl.Inst, Name: "g(1).u", Inst: &rtl.Instance{
		Of: "sub", Conns: []rtl.Conn{{Port: "clk", Sig: tc},
			{Port: "i", Sig: ti}}}}, 0, 0)
	cuts := cutsOf(d)
	var got []string
	wires := map[string]int{}
	for _, x := range cuts {
		got = append(got, x.ghdl+" "+x.wire)
		wires[x.ghdl] = x.width
	}
	want := []string{
		"gohard_ghdl.g[1]_u.o[en] g(1).u.o",
		"gohard_ghdl.g[1]_u.o[x] g(1).u.o",
		"gohard_ghdl.g[1]_u.o[up] g(1).u.o",
		"gohard_ghdl.g[1]_u.r g(1).u.r",
		"gohard_ghdl.g[1]_u.blk_ram[3] g(1).u.blk.ram[0]",
		"gohard_ghdl.g[1]_u.blk_ram[2] g(1).u.blk.ram[1]",
		"gohard_ghdl.g[1]_u.blk_ram[1] g(1).u.blk.ram[2]",
		"gohard_ghdl.g[1]_u.blk_ram[0] g(1).u.blk.ram[3]",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cuts\n%s\nwant\n%s", strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
	delete(wires, want[7][:strings.Index(want[7], " ")])
	wires["gohard_ghdl.g[1]_u.r"] = 4
	if un := uncutBy(cuts, wires); !reflect.DeepEqual(un, []string{
		"gohard_ghdl.g[1]_u.r", "gohard_ghdl.g[1]_u.blk_ram[0]",
	}) {
		t.Errorf("uncut %q", un)
	}
	gold, gate, names := cutScripts(cuts[1:4])
	if gold[1] != `connect -set cut0 \gohard_ghdl.g[1]_u.o[x]` ||
		gate[1] != `connect -set cut0 \g(1).u.o[3:1]` ||
		gate[5] != `connect -set cut2 `+
			`\g(1).u.r[0:0],\g(1).u.r[3:1],\g(1).u.r[4:4]` ||
		names[2].Width != 5 {
		t.Errorf("scripts %q\n%q\n%v", gold, gate, names)
	}
}

func TestPublicWires(t *testing.T) {
	got := publicWires([]byte(`module \top
  wire input 1 \clk
  wire width 8 output 2 \q[a]
  wire width 3 $priv@12  # \r
  wire $pub@13  # \u.s
  wire width 4 $auto$1
`))
	want := map[string]int{"clk": 1, "q[a]": 8, "r": 3, "u.s": 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

// TestEquivNoStrays: every recording belongs to a design.
func TestEquivNoStrays(t *testing.T) {
	x := &ctx{root: repoRoot(t), plans: map[string]any{}}
	cs, err := equivCases(x)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{equivGaps: true}
	for _, c := range cs {
		want[c.name+".txt"] = true
	}
	fs, err := os.ReadDir(filepath.Join(x.root, equivDir))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		if !want[f.Name()] {
			t.Errorf("%s belongs to no design", f.Name())
		}
	}
	if len(fs) != len(want) {
		t.Errorf("%d files, want %d", len(fs), len(want))
	}
}

// TestEquivKnown: a proof without cuts allows everything where GHDL's
// netlist is x, so it says nothing of an output that never has a value.
// GHDL's x are those of the VHDL, as GoHard's are.
func TestEquivKnown(t *testing.T) {
	x := &ctx{root: repoRoot(t), plans: map[string]any{}}
	cs, err := equivCases(x)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range cs {
		if c.neorv32 != "" || c.cuts {
			continue
		}
		e, err := loadEquiv(x, c)
		if err != nil {
			t.Fatal(err)
		}
		if e.d == nil {
			continue
		}
		n++
		if u := neverKnown(t, e.d); len(u) > 0 {
			t.Errorf("%s: never known: %q", c.name, u)
		}
	}
	if n < 25 {
		t.Errorf("only %d designs", n)
	}
	c := equivSpecial["counters-ok"]
	c.name = "counters-ok"
	e, err := loadEquiv(x, c)
	if err != nil {
		t.Fatal(err)
	}
	if u := neverKnown(t, e.d); len(u) != 8 || u[0] != "sum[0]" {
		t.Errorf("counters-ok: never known: %q", u)
	}
}

// neverKnown returns the output bits that random inputs give no value.
func neverKnown(t *testing.T, d *rtl.Design) []string {
	t.Helper()
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		t.Fatal(err)
	}
	m, top, r := p.New(), p.Module(), rtltest.NewRand(1)
	known := map[string]bool{}
	var out []string
	for i := range 400 {
		for _, x := range top.Ports {
			if n := top.Net(x.Net); x.Dir == rtl.In {
				m.Set(x.Net, r.Const(n.Width, "01"))
			}
		}
		if err := m.Settle(); err != nil {
			t.Fatal(err)
		}
		for _, x := range top.Ports {
			if x.Dir != rtl.Out {
				continue
			}
			v := m.Get(x.Net)
			for k := range top.Net(x.Net).Width {
				b := fmt.Sprintf("%s[%d]", top.Net(x.Net).Name, k)
				known[b] = known[b] || v.Bit(k) != rtl.X
				if i == 399 && !known[b] {
					out = append(out, b)
				}
			}
		}
	}
	return out
}
