package export_test

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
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
