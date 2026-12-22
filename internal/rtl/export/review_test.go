package export_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// boxed is a design m with one instance of the black box bb, which has
// the parameters ps.
func boxed(ps ...rtl.Param) *rtl.Design {
	d := &rtl.Design{Top: "m"}
	add := func(name string, k rtl.ModuleKind) (*rtl.Module, rtl.NetID) {
		m := rtl.NewModule(name)
		m.Entity, m.Kind = name, k
		d.Modules = append(d.Modules, m)
		return m, rtl.NewBuilder(d, m).Port("o", rtl.Out, 1)
	}
	add("bb", rtl.Primitive)
	m, o := add("m", rtl.Logic)
	rtl.NewBuilder(d, m).Instance("u", rtl.Instance{
		Of: "bb", Params: ps,
		Conns: []rtl.Conn{{Port: "o", Dir: rtl.Out, Sig: m.Sig(o)}},
	})
	return d
}

// TestBoxParams: a black box declares the parameters it is given, or
// Yosys's hierarchy stops, and RTLIL keeps that.
func TestBoxParams(t *testing.T) {
	d := boxed(rtl.Param{Name: "A", Int: 3},
		rtl.Param{Name: "B", Kind: rtl.ParamText, Text: "x # y"})
	il, js, blif := exportAll(t, d, export.Options{})
	want := "module \\bb\n  parameter \\A\n  parameter \\B\n"
	if !bytes.Contains(il, []byte(want)) {
		t.Errorf("no parameters:\n%s", il)
	}
	for i, r := range []struct {
		read func([]byte) (*export.Netlist, error)
		src  []byte
	}{
		{export.ReadRTLIL, il}, {export.ReadJSON, js}, {export.ReadBLIF, blif},
	} {
		n, err := r.read(r.src)
		fatal(t, err)
		if i == 0 && !bytes.Equal(n.RTLIL(), il) {
			t.Error("the RTLIL changes")
		}
		back, err := n.Design("m", export.ReadOptions{})
		fatal(t, err)
		m := back.Module("m")
		for k := range m.Cells {
			if x := m.Cells[k].Inst; x != nil &&
				(len(x.Params) != 2 || x.Params[1].Text != "x # y") {
				t.Errorf("format %d: %v", i, x.Params)
			}
		}
	}
}

// TestTextParams: a text that a format would change is an error there.
func TestTextParams(t *testing.T) {
	for _, c := range []struct {
		text       string
		json, blif bool
	}{
		{"plain", true, true}, {`a "b" \`, true, false},
		{"a\nb", true, false}, {"é", false, false}, {"\xe9", false, false},
	} {
		d := boxed(rtl.Param{Name: "T", Kind: rtl.ParamText, Text: c.text})
		if _, err := export.RTLIL(d, export.Options{}); err != nil {
			t.Error(err)
		}
		_, err := export.JSON(d, export.Options{})
		if (err == nil) != c.json {
			t.Errorf("JSON of %q: %v", c.text, err)
		}
		_, err = export.BLIF(d, export.Options{})
		if (err == nil) != c.blif {
			t.Errorf("BLIF of %q: %v", c.text, err)
		}
	}
	// The generics of a module with a body are only notes.
	d := boxed()
	d.Module("m").Generics = []rtl.Param{
		{Name: "g", Kind: rtl.ParamText, Text: "50% é\xe9"},
	}
	js, err := export.JSON(d, export.Options{})
	fatal(t, err)
	n, err := export.ReadJSON(js)
	fatal(t, err)
	back, err := n.Design("m", export.ReadOptions{})
	fatal(t, err)
	if g := back.Module("m").Generics; len(g) != 1 ||
		g[0].Text != "50% é\xe9" {
		t.Errorf("generics %q", g[0].Text)
	}
}

// TestNoDash: Yosys cannot map a signal with a don't care, so none gets
// out, and the design given is not changed.
func TestNoDash(t *testing.T) {
	m := rtl.NewModule("m")
	m.Entity = "m"
	d := &rtl.Design{Top: "m", Modules: []*rtl.Module{m}}
	b := rtl.NewBuilder(d, m)
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	b.Assign(b.Port("y", rtl.Out, 3), rtl.C("1-z"))
	b.Dff(b.Port("q", rtl.Out, 2), rtl.Reg{Clock: clk, D: rtl.C("0-")})
	fatal(t, rtl.Validate(d))
	before := rtl.Encode(d)
	il, err := export.RTLIL(d, export.Options{})
	fatal(t, err)
	if bytes.Contains(il, []byte("-")) ||
		!bytes.Contains(il, []byte(`connect \y 3'1xz`)) ||
		!bytes.Contains(il, []byte(`connect \D 2'0x`)) {
		t.Errorf("%s", il)
	}
	if !bytes.Equal(before, rtl.Encode(d)) {
		t.Error("the design changed")
	}
}

// TestBLIFTwice: BLIF that is read and written again names the constants
// anew, as $true and $false are nets of the design by then.
func TestBLIFTwice(t *testing.T) {
	n, err := export.ReadRTLIL([]byte("module \\m\n wire input 1 \\a\n" +
		" wire output 2 width 3 \\y\n connect \\y { \\a 2'10 }\nend\n"))
	fatal(t, err)
	for range 3 {
		d, err := n.Design("m", export.ReadOptions{})
		fatal(t, err)
		text, err := export.BLIF(d, export.Options{})
		fatal(t, err)
		if p := export.CheckBLIF(text); len(p) > 0 {
			t.Fatalf("%v\n%s", p, text)
		}
		n, err = export.ReadBLIF(text)
		fatal(t, err)
	}
}

// TestHostile: inputs that made a reader panic, take minutes or memory
// without bound, or accept what contradicts itself. A long line, chain or
// wire that is quadratic again shows as a test that does not end.
func TestHostile(t *testing.T) {
	const model = ".model m\n.inputs a b\n.outputs y\n"
	wires := func(n int) string {
		var b strings.Builder
		b.WriteString("module \\m\n")
		for i := range n {
			fmt.Fprintf(&b, "wire width 1048576 \\w%d\n", i)
		}
		return b.String()
	}
	var chain strings.Builder
	chain.WriteString("module \\m\nwire input 1 \\n0\n")
	for i := 1; i < 30000; i++ {
		fmt.Fprintf(&chain, "wire \\n%d\nconnect \\n%d \\n%d\n", i, i, i-1)
	}
	chain.WriteString("end\n")
	mem := `module \m
wire width 4096 \w
cell $mem_v2 \x
parameter \SIZE 1
parameter \WIDTH 1
parameter \ABITS 1
parameter \RD_PORTS 4096
parameter \WR_PORTS 4096
parameter \OFFSET 0
`
	for _, p := range []string{
		"RD_DATA", "RD_ADDR", "WR_DATA", "WR_EN", "WR_ADDR", "WR_CLK",
		"RD_CLK", "RD_EN", "RD_SRST",
	} {
		mem += "connect \\" + p + " \\w\n"
	}
	for _, c := range []struct {
		name string
		read func([]byte) (*export.Netlist, error)
		src  string
		want string // "" for no error
	}{
		{
			"init of a cell without ports", export.ReadBLIF,
			".model m\n.subckt $x\n.attr init 1\n.end\n", "no operand",
		},
		{
			"init of no bits", export.ReadBLIF,
			model + ".subckt $_NOT_ A=a Y=y\n.attr init \"\"\n.end\n", "",
		},
		{
			"a port twice", export.ReadBLIF,
			model + ".subckt $_NOT_ A=a A[0]=b Y=y\n.end\n", "twice",
		},
		{
			"continued lines", export.ReadBLIF,
			".model m " + strings.Repeat("aaaaaaa\\\n", 200000) +
				"\n.end\n", "bad .model",
		},
		{
			"modules a and \\a", export.ReadJSON, `{"modules": {
"a": {"attributes": {"gohard.module": "p"}, "netnames": {}},
"\\a": {"attributes": {"gohard.module": "q"}, "netnames": {}}}}`,
			"two modules",
		},
		{
			"wide wires", export.ReadRTLIL, wires(200) + "end\n",
			"too many bits",
		},
		{
			"wide signal", export.ReadRTLIL, wires(1) +
				"cell \\c \\x\nconnect \\p {" +
				strings.Repeat(" \\w0", 20000) + " }\nend\nend\n",
			"too many bits",
		},
		{
			"memory ports", export.ReadRTLIL, mem + "end\nend\n",
			"too many ports",
		},
		{"a chain of names", export.ReadRTLIL, chain.String(), ""},
		{
			"unlike instances of an unknown module", export.ReadJSON,
			`{"modules": {"m": {"ports": {"i": {"direction": "input",
"bits": [2, 3]}}, "netnames": {}, "cells": {
"u": {"type": "c", "port_directions": {"p": "input"},
"connections": {"p": [2]}},
"v": {"type": "c", "port_directions": {"p": "input"},
"connections": {"p": [2, 3]}}}}}}`, "2 bits here and 1 elsewhere",
		},
	} {
		n, err := c.read([]byte(c.src))
		if err == nil {
			n.JSON()
			_, err = n.Design("", export.ReadOptions{})
		}
		if c.want != "" && (err == nil ||
			!strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
		if c.want == "" && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// TestSignedShift: $shift and $shiftx with a signed amount, for every
// amount, against what Yosys's simlib.v says: a negative amount shifts to
// the left.
func TestSignedShift(t *testing.T) {
	for _, c := range []struct{ a, b, y, signed int }{
		{8, 4, 4, 0}, {8, 3, 8, 0}, {5, 1, 1, 0}, {5, 1, 3, 1},
		{6, 6, 1, 0}, {3, 6, 5, 1}, {9, 7, 2, 0}, {1, 5, 4, 1},
		{4, 2, 9, 1},
	} {
		for _, kind := range []string{"$shift", "$shiftx"} {
			src := fmt.Sprintf(`module \m
wire width %d input 1 \a
wire width %d input 2 \b
wire width %d output 3 \y
cell %s \c
parameter \A_SIGNED %d
parameter \B_SIGNED 1
parameter \A_WIDTH %d
parameter \B_WIDTH %d
parameter \Y_WIDTH %d
connect \A \a
connect \B \b
connect \Y \y
end
end
`, c.a, c.b, c.y, kind, c.signed, c.a, c.b, c.y)
			n, err := export.ReadRTLIL([]byte(src))
			fatal(t, err)
			d, err := n.Design("", export.ReadOptions{})
			fatal(t, err)
			fatal(t, rtl.Validate(d))
			p, err := cycle.Compile(d, d.Top, cycle.Options{})
			fatal(t, err)
			m, r := p.New(), rtltest.NewRand(uint64(c.a))
			for at := -1 << (c.b - 1); at < 1<<(c.b-1); at++ {
				a := r.Const(c.a, "01")
				m.Set(p.Net("a"), a)
				m.Set(p.Net("b"), rtl.Int(c.b, int64(at)))
				fatal(t, m.Settle())
				want := make([]byte, c.y)
				for i := range want {
					v := rtl.X
					switch k := at + i; {
					case k >= 0 && k < c.a:
						v = a.Bit(k)
					case kind == "$shiftx":
					case k >= c.a && k < c.y && c.signed == 1:
						v = a.Bit(c.a - 1)
					default:
						v = rtl.Zero
					}
					want[c.y-1-i] = v.String()[0]
				}
				if y := m.Get(p.Net("y")); y != rtl.Const(want) {
					t.Errorf("%s %+v: %s by %d is %s, want %s", kind,
						c, a, at, y, want)
				}
			}
		}
	}
}

// TestTwines reads a table of names in which some start with later ones,
// as Yosys 0.72 writes them.
func TestTwines(t *testing.T) {
	const module = "module $pub@1\nwire $priv@2\nend\n"
	table := func(s string) string {
		return "metadata\ntwines\n" + s + "end\nend\n" + module
	}
	n, err := export.ReadRTLIL([]byte(table("suffix 2 3 \".y\"\n" +
		"root 1 \"top\"\nsuffix 3 4 \"$add\"\nroot 4 \"$x\"\n")))
	fatal(t, err)
	if m := n.Module(`\top`); m == nil || m.Wires[1].ID != "$x$add.y" {
		t.Errorf("read %+v", n.Modules)
	}
	for _, c := range []struct{ table, want string }{
		{"root 1 \"a\"\nsuffix 2 9 \"b\"\n", "no name 9"},
		{"root 1 \"a\"\nsuffix 2 3 \"b\"\nsuffix 3 2 \"c\"\n",
			"starts with itself"},
		{"suffix 1 1 \"a\"\n", "starts with itself"},
		{"root 1 \"a\"\nroot 1 \"b\"\n", "two names 1"},
		{"root 1 \"a\"\nsuffix 2\n", "bad name"},
	} {
		_, err := export.ReadRTLIL([]byte(table(c.table)))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %s", c.table, err, c.want)
		}
	}
	// Long chains of names stay within the budget and the time.
	var b strings.Builder
	for i := 1; i < 40000; i++ {
		fmt.Fprintf(&b, "suffix %d %d \"0123456789\"\n", i, i+1)
	}
	b.WriteString("root 40000 \"a\"\n")
	if _, err := export.ReadRTLIL([]byte(table(b.String()))); err == nil {
		t.Error("a chain of names of 8 GB in all: no error")
	}
}

// TestPrivateNames: a private name of the table that is empty or no
// identifier is an error, wherever a name may stand (#165).
func TestPrivateNames(t *testing.T) {
	for _, name := range []string{"", "width"} {
		for _, use := range []string{
			"wire $priv@2", "cell $priv@2 $c\nend",
			"connect $priv@2 1'0", "connect { $priv@2 } 1'0",
			"attribute $priv@2 1",
		} {
			_, err := export.ReadRTLIL([]byte("metadata\ntwines\n" +
				"root 1 \"" + name + "\"\nsuffix 2 1 \"\"\nend\nend\n" +
				"module \\m\n" + use + "\nend\n"))
			if err == nil ||
				!strings.Contains(err.Error(), "bad private name") {
				t.Errorf("%q in %q: %v", name, use, err)
			}
		}
	}
}
