package rtl_test

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/span"
)

func TestConst(t *testing.T) {
	c := rtl.Const("10xz-")
	if c.Width() != 5 || c.Bit(0) != rtl.Dash || c.Bit(4) != rtl.One ||
		c.Bit(5) != rtl.X || c.Slice(3, 2) != "10" || c.Slice(0, 1) != "-" {
		t.Errorf("bits of %s are wrong", c)
	}
	if !c.Valid() || c.Defined() || rtl.Const("1U").Valid() {
		t.Error("Valid or Defined is wrong")
	}
	if rtl.Uint(4, 10) != "1010" || rtl.Int(4, -3) != "1101" ||
		rtl.Int(66, -1) != rtl.Fill(66, rtl.One) ||
		rtl.Uint(66, ^uint64(0)) != "00"+rtl.Fill(64, rtl.One) {
		t.Error("Uint or Int is wrong")
	}
	if v, ok := rtl.Const("1010").Uint64(); !ok || v != 10 {
		t.Errorf("Uint64 = %d, %v", v, ok)
	}
	if _, ok := rtl.Const("1x").Uint64(); ok {
		t.Error("Uint64 of an x")
	}
	if _, ok := rtl.Fill(65, rtl.One).Uint64(); ok {
		t.Error("Uint64 of 65 bits")
	}
}

// TestStdTable writes the table of docs/semantics.md out a second time.
func TestStdTable(t *testing.T) {
	c, ok := rtl.FromStd("UX01ZWLH-")
	if !ok || c != "xx01zx01-" {
		t.Errorf("the nine values are %s", c)
	}
	if _, ok := rtl.FromStd("u"); ok {
		t.Error("u is accepted")
	}
	for _, r := range rtl.StdTable {
		s := string(r.Char)
		want := rtl.Equal
		if strings.IndexByte("UXW-", r.Char) >= 0 {
			want = rtl.Refined
		}
		if got := rtl.Agree(s, rtl.Const(r.Bit.String())); got != want {
			t.Errorf("%s against itself: %s", s, got)
		}
		if r.Defined != (want == rtl.Equal) ||
			r.Weak != (strings.IndexByte("WLH", r.Char) >= 0) || r.Uninit != (s == "U") {
			t.Errorf("wrong flags for %s", s)
		}
	}
}

func TestAgree(t *testing.T) {
	for _, x := range []struct {
		sim  string
		impl rtl.Const
		want rtl.Verdict
	}{
		{"0", "0", rtl.Equal}, {"L", "0", rtl.Equal}, {"H", "1", rtl.Equal},
		{"Z", "z", rtl.Equal}, {"U", "1", rtl.Refined},
		{"-", "z", rtl.Refined}, {"0", "x", rtl.Unknown},
		{"0", "1", rtl.Mismatch}, {"1", "z", rtl.Mismatch},
		{"Z", "0", rtl.Mismatch}, {"10", "1", rtl.Mismatch},
		{"U0", "10", rtl.Refined}, {"U0", "1x", rtl.Unknown},
		{"U00", "1x1", rtl.Mismatch}, {"q", "0", rtl.Mismatch},
	} {
		if got := rtl.Agree(x.sim, x.impl); got != x.want {
			t.Errorf("Agree(%s, %s) = %s, want %s", x.sim, x.impl, got, x.want)
		}
	}
	silent := rtl.Agreement{Keep: -1}
	if silent.Err() == nil {
		t.Error("the law holds though nothing was compared")
	}
	silent.Add("q", 0, "1", "0")
	if silent.Err() == nil {
		t.Error("a mismatch is lost with Keep < 0")
	}
	var a rtl.Agreement
	a.Add("q", 0, "x", "1")
	a.Add("q", 1, "1", "1")
	if a.Err() != nil {
		t.Error(a.Err())
	}
	a.AllowUnknown = true
	a.Add("q", 2, "1", "x")
	if a.Err() != nil {
		t.Error(a.Err())
	}
	a.AllowUnknown = false
	a.Add("q", 3, "1", "x")
	a.Add("q", 4, "1", "0")
	want := "1 mismatched and 2 unknown of 5 compared values\n" +
		"q at sample 3: reference 1, got x (unknown)\n" +
		"q at sample 4: reference 1, got 0 (mismatch)"
	if err := a.Err(); err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}
}

// TestSig checks the Sig functions against lists of bits.
func TestSig(t *testing.T) {
	r := rtltest.NewRand(1)
	random := func() rtl.Sig {
		var s rtl.Sig
		for range r.Intn(6) {
			n := 1 + r.Intn(4)
			if r.Bool(2) {
				s = append(s, rtl.C(r.Const(n, "01x-"))...)
			} else {
				s = append(s, rtl.Chunk{
					Net: rtl.NetID(1 + r.Intn(2)), Lo: r.Intn(4), Width: n,
				})
			}
		}
		return s
	}
	for range 2000 {
		a, b := random(), random()
		ab, bb := a.Bits(), b.Bits()
		same := func(what string, s rtl.Sig, want []rtl.SigBit) {
			t.Helper()
			if !slices.Equal(s.Bits(), want) || s.Width() != len(want) {
				t.Fatalf("%s of %v and %v is %v", what, a, b, s)
			}
			if !slices.Equal(s, s.Norm()) {
				t.Fatalf("%s: %v is not normal", what, s)
			}
		}
		same("Norm", a.Norm(), ab)
		same("FromBits", rtl.FromBits(ab), ab)
		same("Cat", rtl.Cat(a, b), slices.Concat(bb, ab))
		same("Repeat", rtl.Repeat(a, 3), slices.Concat(ab, ab, ab))
		lo := r.Intn(len(ab) + 1)
		n := r.Intn(len(ab) - lo + 1)
		same("Slice", a.Slice(lo, n), ab[lo:lo+n])
		if len(ab) > 0 {
			w := len(ab) + 2
			top := ab[len(ab)-1]
			same("Extend", a.Extend(w, true), append(slices.Clone(ab),
				top, top))
			same("Extend", a.Extend(w, false), append(slices.Clone(ab),
				rtl.SigBit{}, rtl.SigBit{}))
		}
		if a.Same(b) != slices.Equal(ab, bb) || !a.Same(a.Norm()) {
			t.Fatalf("Same(%v, %v) is wrong", a, b)
		}
	}
}

func TestIntWidth(t *testing.T) {
	for _, x := range []struct {
		lo, hi int64
		want   int
	}{
		{0, 0, 1}, {0, 1, 1}, {0, 1000, 10}, {5, 8, 4}, {-1, 0, 1},
		{-1, 1, 2}, {-1, 4, 4}, {-8, 7, 4}, {-9, 7, 5},
		{-1 << 63, 1<<63 - 1, 64}, {0, 1<<63 - 1, 63},
	} {
		if got := rtl.IntWidth(x.lo, x.hi); got != x.want {
			t.Errorf("IntWidth(%d, %d) = %d, want %d", x.lo, x.hi, got, x.want)
		}
	}
	if c := rtl.BinaryCodes(5); c[4] != "100" || len(c) != 5 {
		t.Errorf("BinaryCodes(5) = %v", c)
	}
}

// TestNames: generated names say what was computed and do not move when
// something else is added.
func TestNames(t *testing.T) {
	build := func(extra bool) []string {
		m := rtl.NewModule("m")
		b := rtl.NewBuilder(nil, m)
		a := m.Sig(b.Port("a", rtl.In, 4))
		if extra {
			b.Hint = "other"
			b.Add(a, a)
		}
		b.Hint = "sum"
		b.Add(a, a)
		b.Add(a, a)
		var out []string
		for _, c := range m.Cells[1:] {
			out = append(out, c.Name, m.Net(c.Y).Name)
		}
		return out
	}
	got := build(false)
	want := []string{"$add$sum", "$add$sum_y", "$add$sum$2", "$add$sum$2_y"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
	if more := build(true); !slices.Equal(more[2:], want) {
		t.Errorf("with an unrelated cell: %q", more)
	}
	g := []rtl.Param{{Name: "w", Int: 8}}
	n1 := rtl.ModuleName("work", "fifo", "rtl", g)
	g[0].Int = 9
	n2 := rtl.ModuleName("work", "fifo", "rtl", g)
	if n1 == n2 || !strings.HasPrefix(n1, "work.fifo(rtl)#") ||
		rtl.ModuleName("work", "fifo", "rtl", nil) != "work.fifo(rtl)" {
		t.Errorf("module names %q, %q", n1, n2)
	}
	// Resuming on an existing module keeps names unique.
	m := rtl.NewModule("m")
	rtl.NewBuilder(nil, m).Net("n", 1)
	if id := rtl.NewBuilder(nil, m).Net("n", 1); m.Net(id).Name != "n$2" {
		t.Errorf("got %q", m.Net(id).Name)
	}
}

func TestYosysKinds(t *testing.T) {
	reg := func(r rtl.Reg) string {
		return (&rtl.Cell{Kind: rtl.Dff, Reg: &r}).Yosys()
	}
	en := rtl.C("1")
	for want, got := range map[string]string{
		"$dff":    reg(rtl.Reg{}),
		"$dffe":   reg(rtl.Reg{En: en}),
		"$adff":   reg(rtl.Reg{Reset: rtl.ResetAsync}),
		"$adffe":  reg(rtl.Reg{Reset: rtl.ResetAsync, En: en}),
		"$sdff":   reg(rtl.Reg{Reset: rtl.ResetSync}),
		"$sdffe":  reg(rtl.Reg{Reset: rtl.ResetSync, En: en}),
		"$aldffe": reg(rtl.Reg{Reset: rtl.ResetLoad, En: en}),
		"$sdffce": reg(rtl.Reg{
			Reset: rtl.ResetSync, En: en, EnGatesReset: true,
		}),
		"$dlatch":  (&rtl.Cell{Kind: rtl.Latch, Reg: &rtl.Reg{}}).Yosys(),
		"$macc_v2": (&rtl.Cell{Kind: rtl.Macc}).Yosys(),
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	for _, k := range rtl.Kinds() {
		if k.String() == "none" || k != rtl.Inst && k.Yosys() == "" {
			t.Errorf("kind %d has no name", k)
		}
	}
}

// small returns a valid module that uses every operand block.
func small() (*rtl.Design, *rtl.Module) {
	m := rtl.NewModule("m")
	box := rtl.NewModule("box")
	box.Kind = rtl.BlackBox
	x := rtl.NewBuilder(nil, box)
	x.Port("i", rtl.In, 2)
	x.Port("io", rtl.InOut, 1)
	x.Port("o", rtl.Out, 2)
	d := &rtl.Design{
		Top: "m", Modules: []*rtl.Module{m, box},
		Files: []rtl.File{{Path: "a.vhd"}},
		Types: []rtl.Type{
			{Name: "bit", Kind: rtl.BitType, Width: 1},
			{
				Name: "pair", Kind: rtl.RecordType, Width: 2,
				Fields: []rtl.Field{
					{Name: "a", Type: "bit"}, {Name: "b", Type: "bit"},
				},
			},
		},
	}
	b := rtl.NewBuilder(d, m)
	clk, a := b.Port("clk", rtl.In, 1), b.Port("a", rtl.In, 2)
	pad := b.Port("pad", rtl.InOut, 1)
	m.Net(a).Type = "pair"
	c, s := m.Sig(clk), m.Sig(a)
	b.Hint = "t"
	b.Add(s, s)                                   // cell 1
	b.Dff(b.Net("q", 2), rtl.Reg{Clock: c, D: s}) // 2
	b.Latch(b.Net("l", 2), rtl.Reg{En: c, D: s})  // 3
	b.Tribuf(m.Sig(pad), s.Slice(0, 1), c)        // 4
	b.Memory("mem", rtl.Memory{                   // 5
		Depth: 4, Width: 2,
		Reads: []rtl.ReadPort{{
			Addr: s, Data: b.Net("r", 2), Clock: c,
			Collide: []rtl.Collision{rtl.ReadOld},
		}},
		Writes: []rtl.WritePort{{Addr: s, Data: s, En: s, Clock: c}},
	})
	b.Instance("u", rtl.Instance{ // 6
		Of: "box", Conns: []rtl.Conn{
			{Port: "i", Sig: s},
			{Port: "io", Dir: rtl.InOut, Sig: m.Sig(pad)},
			{Port: "o", Dir: rtl.Out, Sig: m.Sig(b.Net("o", 2))},
		},
	})
	b.Mux(c, s, s) // 7
	return d, m
}

// TestValidate breaks one rule at a time.
func TestValidate(t *testing.T) {
	d, _ := small()
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	one := rtl.C("1")
	for _, x := range []struct {
		want  string
		spoil func(d *rtl.Design, m *rtl.Module)
	}{
		{"no such top", func(d *rtl.Design, _ *rtl.Module) { d.Top = "x" }},
		{"has no body", func(d *rtl.Design, _ *rtl.Module) { d.Top = "box" }},
		{"duplicate module", func(d *rtl.Design, m *rtl.Module) {
			d.Modules = append(d.Modules, m)
		}},
		{"file path", func(d *rtl.Design, _ *rtl.Module) {
			d.Files = append(d.Files, d.Files[0])
		}},
		{"width is 3, want 2", func(d *rtl.Design, _ *rtl.Module) {
			d.Types[1].Width = 3
		}},
		{"no type \"gone\"", func(_ *rtl.Design, m *rtl.Module) {
			m.Nets[1].Type = "gone"
		}},
		{"contains itself", func(d *rtl.Design, _ *rtl.Module) {
			d.Types = append(d.Types, rtl.Type{
				Name: "r", Kind: rtl.RecordType, Width: 1,
				Fields: []rtl.Field{{Name: "a", Type: "r"}},
			})
		}},
		{"duplicate code", func(d *rtl.Design, _ *rtl.Module) {
			d.Types = append(d.Types, rtl.Type{
				Name: "e", Kind: rtl.EnumType, Width: 1,
				Literals: []rtl.Literal{
					{Name: "a", Code: "0"}, {Name: "b", Code: "0"},
				},
			})
		}},
		{"0 drivers", func(_ *rtl.Design, m *rtl.Module) {
			m.AddNet(rtl.Net{Name: "n", Width: 1})
		}},
		{"2 drivers", func(_ *rtl.Design, m *rtl.Module) {
			m.Nets[1].Assign = one
		}},
		{"driver that is no tribuf", func(_ *rtl.Design, m *rtl.Module) {
			m.Net(m.FindNet("pad")).Assign = one
		}},
		{"duplicate cell name", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Name = "clk"
		}},
		{"bad or duplicate net name", func(_ *rtl.Design, m *rtl.Module) {
			m.Nets[1].Name = "a\n"
		}},
		{"bad width 0", func(_ *rtl.Design, m *rtl.Module) {
			m.Nets[1].Width = 0
		}},
		{"b: width is 1, want 2", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].B = one
		}},
		{"a: not connected", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].A = nil
		}},
		{"s: width is 1, want 0", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].S = one
		}},
		{"takes no sign", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Signed = true
		}},
		{"sub on add", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Sub = true
		}},
		{"no output net", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Y = 0
		}},
		{"bad slice", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].A = rtl.Sig{{Net: 1, Lo: 1, Width: 2}}
		}},
		{"no net 99", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].A = rtl.Sig{{Net: 99, Width: 2}}
		}},
		{"bad constant", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].A = rtl.C("1U")
		}},
		{"bad kind", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Kind = 250
		}},
		{"wrong operand block", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg = nil
		}},
		{"clk: not connected", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg.Clock = nil
		}},
		{"without a reset kind", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg.Rst = one
		}},
		{"value: want a constant", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg.Rst, m.Cells[2].Reg.Reset = one, rtl.ResetSync
		}},
		{"init: want a constant of 0", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg.Init = "00"
		}},
		{"does not give it", func(_ *rtl.Design, m *rtl.Module) {
			r := m.Cells[2].Reg
			r.Init, r.InitFrom = "00", rtl.InitReset
		}},
		{"does not give it", func(_ *rtl.Design, m *rtl.Module) {
			r := m.Cells[2].Reg
			r.Reset, r.Rst, r.Value = rtl.ResetSync, one, "01"
			r.Init, r.InitFrom = "00", rtl.InitReset
		}},
		{"origin disagree", func(_ *rtl.Design, m *rtl.Module) {
			x := m.Cells[5].Mem
			x.InitFrom = rtl.InitReset
			x.Init = []rtl.Word{{Addr: 1, Data: "00"}}
		}},
		{"bad or duplicate cell name", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[4].Name = ""
		}},
		{"bad range", func(d *rtl.Design, _ *rtl.Module) {
			d.Types = append(d.Types, rtl.Type{
				Name: "far", Kind: rtl.ArrayType, Width: 2, Elem: "bit",
				Left: math.MaxInt64, Right: math.MinInt64,
			})
		}},
		{"gated needs", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[2].Reg.EnGatesReset = true
		}},
		{"a latch has no clock", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[3].Reg.Clock = one
		}},
		{"only an asynchronous reset", func(_ *rtl.Design, m *rtl.Module) {
			r := m.Cells[3].Reg
			r.Reset, r.Rst, r.Value = rtl.ResetSync, one, "00"
		}},
		{"not a slice of a tri net", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[4].Bus = m.Sig(1)
		}},
		{"bad size", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[5].Mem.Depth = 1 << 40
		}},
		{"collision rules", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[5].Mem.Reads[0].Collide = nil
		}},
		{"without a clock", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[5].Mem.Reads[0].Clock = nil
		}},
		{"unsorted init address", func(_ *rtl.Design, m *rtl.Module) {
			x := m.Cells[5].Mem
			x.InitFrom = rtl.InitDecl
			x.Init = []rtl.Word{{Addr: 1, Data: "00"}, {Addr: 0, Data: "00"}}
		}},
		{"origin disagree", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[5].Mem.InitFrom = rtl.InitDecl
		}},
		{"no module", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[6].Inst.Of = "gone"
		}},
		{"input \"i\" is not connected", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[6].Inst.Conns = nil
		}},
		{"unsorted or duplicate port", func(_ *rtl.Design, m *rtl.Module) {
			x := m.Cells[6].Inst
			x.Conns[0], x.Conns[1] = x.Conns[1], x.Conns[0]
		}},
		{"one whole net", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[6].Inst.Conns[2].Sig = rtl.C("00")
		}},
		{"instantiates itself", func(d *rtl.Design, m *rtl.Module) {
			b := rtl.NewBuilder(d, m)
			b.Instance("me", rtl.Instance{Of: "m", Conns: []rtl.Conn{
				{Port: "a", Sig: rtl.C("00")}, {Port: "clk", Sig: one},
			}})
		}},
		{"no inout port", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[6].Inst.Conns[0].Dir = rtl.InOut
		}},
		{"is a tri net", func(_ *rtl.Design, m *rtl.Module) {
			m.Ports[0].Dir = rtl.InOut
		}},
		{"which does not exist", func(_ *rtl.Design, m *rtl.Module) {
			m.Ports[0].Net = 77
		}},
		{"has no cells", func(d *rtl.Design, _ *rtl.Module) {
			d.Modules[1].AddCell(rtl.Cell{Name: "c", Kind: rtl.Assert,
				A: one, S: one})
		}},
		{"bad origin", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Srcs = []rtl.Span{{File: 3}}
		}},
		{"not sorted", func(_ *rtl.Design, m *rtl.Module) {
			m.Cells[1].Attrs = []rtl.Attr{{Key: "b"}, {Key: "a"}}
		}},
	} {
		d, m := small()
		x.spoil(d, m)
		err := rtl.Validate(d)
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("want %q, got %v", x.want, err)
		}
	}
}

func TestDecodeErrors(t *testing.T) {
	good := string(rtl.Encode(counter(t)))
	edit := func(old, repl string) string {
		if !strings.Contains(good, old) {
			t.Fatalf("no %q", old)
		}
		return strings.Replace(good, old, repl, 1)
	}
	for _, x := range []struct{ text, want string }{
		{"", "line 1: want"},
		{"gohard-rtl 1\n", "unexpected end"},
		{strings.TrimSuffix(good, "end\n"), "unexpected end"},
		{strings.TrimSuffix(good, "\n"), "unexpected end"},
		{good + "\n", "text after an empty line"},
		{edit("net q 4", "net  q 4"), "bad name"},
		{edit("b=4'0001", "b=4'00o1"), "bad constant"},
		{edit("b=4'0001", "b=9'0001"), "bad constant"},
		{edit("a=q", "a=qq"), "line 18: no net \"qq\""},
		{edit("a=q", "a=q[4]"), "outside net"},
		{edit("a=q", "a=q[3:0]"), "not in canonical form"},
		{edit("a=q", "a={q"), "bad signal"},
		{edit("cell add", "cell plus"), "unknown cell kind"},
		{edit("net q", "net clk"), "duplicate net"},
		{edit("top ", "bottom "), "unknown record"},
		{edit("port in clk", "port at clk"), "bad value"},
		{edit("arstn=", "nope="), "unknown field"},
		{edit("  attr step", "  attr \"step"), "bad quoted string"},
		{edit("@1:70", "@9:70"), "no file 9"},
	} {
		_, err := rtl.Decode([]byte(x.text))
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("want %q, got %v", x.want, err)
		}
	}
}

// TestLoops builds the shapes that tell a real loop from a word-level
// one.
func TestLoops(t *testing.T) {
	loops := func(build func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig) string {
		m := rtl.NewModule("m")
		d := &rtl.Design{Top: "m", Modules: []*rtl.Module{m}}
		b := rtl.NewBuilder(d, m)
		a := m.Sig(b.Port("a", rtl.In, 4))
		f := b.Port("f", rtl.Out, 4)
		b.Hint = "f"
		b.Assign(f, build(b, a, m.Sig(f)))
		if err := rtl.Validate(d); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, l := range m.Loops() {
			var s []string
			for i, x := range l.Bits {
				name := "assign"
				if l.Cells[i] != 0 {
					name = m.Cell(l.Cells[i]).Name
				}
				s = append(s, fmt.Sprintf("%s:%s[%d]", name,
					m.Net(x.Net).Name, x.Bit))
			}
			out = append(out, strings.Join(s, " "))
		}
		return strings.Join(out, "; ")
	}
	zero := rtl.C("0")
	for _, x := range []struct {
		name  string
		build func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig
		want  string
	}{
		{"none", func(b *rtl.Builder, a, _ rtl.Sig) rtl.Sig {
			return b.Not(a)
		}, ""},
		{"ripple", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			return b.And(a, rtl.Cat(f.Slice(0, 3), zero))
		}, ""},
		{"ripple add", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			return b.Add(a, rtl.Cat(f.Slice(0, 3), zero))
		}, ""},
		{"shifted down", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			return b.Add(a, rtl.Cat(zero, f.Slice(1, 3)))
		}, "$add$f:$add$f_y[1]"},
		{"through two cells", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			return b.Or(a, b.Not(rtl.Cat(f.Slice(2, 1), rtl.C("000"))).
				Slice(0, 4))
		}, ""},
		{"swap", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			n := b.Not(rtl.Cat(f.Slice(0, 1), a.Slice(0, 2), f.Slice(3, 1)))
			return b.And(a, n)
		}, "$not$f:$not$f_y[0] $and$f:$and$f_y[0] " +
			"$not$f:$not$f_y[3] $and$f:$and$f_y[3]"},
		{"assignment", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			g := b.Net("g", 1)
			b.Assign(g, f.Slice(1, 1))
			return rtl.Cat(a.Slice(0, 2), b.M.Sig(g), zero)
		}, "assign:g[0] assign:f[1]"},
		{"latch", func(b *rtl.Builder, a, f rtl.Sig) rtl.Sig {
			q := b.Net("q", 4)
			b.Latch(q, rtl.Reg{En: a.Slice(0, 1), D: b.Not(f)})
			return b.M.Sig(q)
		}, ""},
	} {
		if got := loops(x.build); got != x.want {
			t.Errorf("%s: got %q, want %q", x.name, got, x.want)
		}
	}
}

// TestLoopsRandom checks Loops against a search by removing bits
// without dependencies until nothing is left.
func TestLoopsRandom(t *testing.T) {
	with := 0
	for seed := range uint64(300) {
		c := rtltest.Config{Loops: true, Cells: 8, Tri: seed%2 == 0}
		m := rtltest.Random(seed, c).Modules[0]
		r := rtl.NewResolver(m)
		for i := 1; i < len(m.Nets); i++ {
			r.Sig(m.Sig(rtl.NetID(i))) // finds the assignment loops
		}
		deps := map[rtl.SigBit][]rtl.SigBit{}
		for n, ids := range m.Drivers() {
			for _, id := range ids {
				for i := range m.Nets[n].Width {
					b := rtl.SigBit{Net: rtl.NetID(n), Bit: i}
					deps[b] = append(deps[b], []rtl.SigBit{}...)
					m.BitDeps(m.Cell(id), b.Net, i, func(x rtl.SigBit) {
						deps[b] = append(deps[b], r.Bit(x))
					})
				}
			}
		}
		for _, l := range m.Loops() {
			for i, b := range l.Bits {
				if l.Cells[i] == 0 {
					continue
				}
				prev := l.Bits[(i+len(l.Bits)-1)%len(l.Bits)]
				if !slices.Contains(deps[b], prev) {
					t.Fatalf("seed %d: %v does not read %v", seed, b, prev)
				}
			}
		}
		for removed := true; removed; {
			removed = false
			for b, ds := range deps {
				if !slices.ContainsFunc(ds, func(d rtl.SigBit) bool {
					_, ok := deps[d]
					return ok
				}) {
					delete(deps, b)
					removed = true
				}
			}
		}
		want := len(deps) > 0 || len(r.Loops) > 0
		if got := len(m.Loops()) > 0; got != want {
			t.Fatalf("seed %d: a loop is reported: %v, want %v", seed, got,
				want)
		}
		if want {
			with++
		}
	}
	if with < 30 || with > 270 {
		t.Errorf("only %d of 300 designs have a loop", with)
	}
}

func TestParseSrc(t *testing.T) {
	attr := "rtl/top.vhd:3.1-3.4|/nix/store/x/share/yosys/ice40/" +
		"cells_map.v:6.21-6.22|/share/ice40/cells_map.v:7.1|C:\\a.vhd:9|junk"
	locs, rest := rtl.ParseSrc(attr)
	if len(locs) != 4 || !slices.Equal(rest, []string{"junk"}) {
		t.Fatalf("got %v and %q", locs, rest)
	}
	tech := []bool{false, true, true, false}
	for i, l := range locs {
		if l.Techlib() != tech[i] {
			t.Errorf("%v: Techlib is %v", l, l.Techlib())
		}
	}
	if locs[3].Path != "C:\\a.vhd" || locs[3].Line != 9 {
		t.Errorf("got %v", locs[3])
	}
	d := &rtl.Design{}
	d.AddFile("rtl/top.vhd", "")
	x := span.NewIndex([]byte("a\nb\nabcd\n"))
	srcs, foreign := d.ParseSrc(attr,
		func(span.FileID) *span.Index { return x })
	if len(srcs) != 1 || srcs[0] != (rtl.Span{File: 1, Start: 4, End: 7}) ||
		len(foreign) != 4 {
		t.Errorf("got %v and %q", srcs, foreign)
	}
	none := func(span.FileID) *span.Index { return nil }
	if s := d.Src(srcs, none); s != "" {
		t.Errorf("a location without its text: %q", s)
	}
	if _, foreign := d.ParseSrc("rtl/top.vhd:99.1-99.2",
		func(span.FileID) *span.Index { return x }); len(foreign) != 1 {
		t.Error("a line outside the file was accepted")
	}
}

func TestMeta(t *testing.T) {
	var m rtl.Meta
	for _, k := range []string{"b", "a", "c", "a"} {
		m.SetAttr(k, k+"!")
	}
	if v, ok := m.Attr("a"); !ok || v != "a!" || len(m.Attrs) != 3 ||
		m.Attrs[0].Key != "a" || m.Attrs[2].Key != "c" {
		t.Errorf("got %v", m.Attrs)
	}
	a := []rtl.Span{{File: 1, End: 2}, {File: 2}}
	b := []rtl.Span{{File: 2}, {File: 3}}
	if got := rtl.MergeSrcs(a, b); len(got) != 3 || got[2].File != 3 {
		t.Errorf("got %v", got)
	}
}
