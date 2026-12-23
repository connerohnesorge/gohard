package impl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/target"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
)

// portsDesign is the design of testdata/fpga/ports, mapped, and the
// ports of its top.
func portsDesign(t testing.TB) (*rtl.Design, []constraint.Port) {
	t.Helper()
	var in sema.Input
	for _, f := range []string{"ports_pkg.vhd", "ports.vhd"} {
		b, err := os.ReadFile("../../testdata/fpga/ports/" + f)
		if err != nil {
			t.Fatal(err)
		}
		in.Files = append(in.Files, sema.Source{Path: f, Text: b})
	}
	return mapped(t, in, "ports")
}

func mapped(t testing.TB, in sema.Input, top string) (*rtl.Design,
	[]constraint.Port,
) {
	t.Helper()
	res := sema.Analyze(in)
	d, ds := synth.Elaborate(res, synth.Options{Top: top})
	if d == nil {
		t.Fatal(ds)
	}
	out, _, err := techmap.Map(d, techmap.Options{})
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Units, func(u *sema.Unit) bool {
		return u.Kind == sema.UnitEntity && u.Name == sema.IdentKey(top)
	})
	return out, target.Ports(res, res.Units[i]).Ports
}

// TestMappedJSONPorts: the netlist has the ports that Yosys has for the
// same design (golden/ports.txt), in the case of the declaration and
// with one port for each element of a record, and all bits are used.
func TestMappedJSONPorts(t *testing.T) {
	d, ports := portsDesign(t)
	b, err := MappedJSON(d, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		Modules map[string]struct {
			Ports map[string]struct {
				Direction string
				Bits      []any
			}
			Cells map[string]struct {
				Connections map[string][]any
			}
		}
	}
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatal(err)
	}
	top := j.Modules["ports"]
	var got []string
	bits := map[any]int{}
	for _, c := range top.Cells {
		for _, bs := range c.Connections {
			for _, x := range bs {
				bits[x]++
			}
		}
	}
	for n, p := range top.Ports {
		got = append(got, fmt.Sprintf("%s %s %d", n, p.Direction,
			len(p.Bits)))
		if strings.Contains(n, "R_out") {
			for _, x := range p.Bits {
				if bits[x] == 0 {
					t.Errorf("%s: nothing drives %v", n, x)
				}
			}
		}
	}
	slices.Sort(got)
	golden, err := os.ReadFile("../../testdata/fpga/ports/golden/" +
		"ports.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Split(strings.TrimSpace(string(golden)), "\n")[2:]
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
	again, err := MappedJSON(d, ports, nil)
	if err != nil || !bytes.Equal(again, b) {
		t.Errorf("a second netlist differs: %v", err)
	}
}

func TestMappedJSONRefuses(t *testing.T) {
	d, ports := portsDesign(t)
	edit := func(f func(ps []constraint.Port) []constraint.Port,
	) []constraint.Port {
		return f(slices.Clone(ports))
	}
	rec := slices.IndexFunc(ports, func(p constraint.Port) bool {
		return p.Field != ""
	})
	for name, ps := range map[string][]constraint.Port{
		"no net for the port": edit(func(ps []constraint.Port,
		) []constraint.Port {
			return ps[1:]
		}),
		"is not in the netlist": edit(func(ps []constraint.Port,
		) []constraint.Port {
			ps[0].Decl = 99
			return ps
		}),
		"has 1 bits, not 2": edit(func(ps []constraint.Port,
		) []constraint.Port {
			ps[0].Width = 2
			return ps
		}),
		"are not known": edit(func(ps []constraint.Port,
		) []constraint.Port {
			ps[0].Shape = constraint.Unknown
			return ps
		}),
		"cannot be in a netlist": edit(func(ps []constraint.Port,
		) []constraint.Port {
			ps[0].Ident = `\a b\`
			return ps
		}),
		"have not": edit(func(ps []constraint.Port) []constraint.Port {
			ps[rec].Width++
			return ps
		}),
	} {
		if _, err := MappedJSON(d, ps, nil); err == nil ||
			!strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := MappedJSON(&rtl.Design{Top: "x"}, nil,
		nil); err == nil {
		t.Error("a design without its top was accepted")
	}
}

func TestNativeDevice(t *testing.T) {
	for name, want := range map[string]string{
		"ice40-up5k-sg48": "up5k", "ice40-hx1k-tq144": "hx1k",
		"ice40-hx8k-ct256": "hx8k", "ice40-lp1k-tq144": "",
		"LFE5U-25F-6BG256C": "",
	} {
		p, err := ParsePart(name, "")
		if err != nil {
			if want != "" {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		d, ok := NativeDevice(p)
		if ok != (want != "") || ok && d.String() != want {
			t.Errorf("%s: %v, %v", name, d, ok)
		}
	}
	if _, ok := NativeDevice(parts.Part{}); ok {
		t.Error("no part has a device")
	}
}

func TestGoHardPlan(t *testing.T) {
	g := GoHard{JSON: []byte("{}"), Generics: []string{"A=1"},
		Files: []File{{Path: "a.vhd"}}}
	p, err := g.Plan("x")
	if err != nil || g.Name() != "gohard" || len(p.Steps) != 0 ||
		string(p.Mapped) != "{}" || len(p.Inputs) != 1 ||
		len(p.Generics) != 1 {
		t.Errorf("%+v, %v", p, err)
	}
}

// TestPortBits: GHDL puts the first field of a record in an array in
// the lowest bits, and in the highest otherwise. Icarus Verilog showed
// for testdata/fpga/ports that both netlists then do the same.
func TestPortBits(t *testing.T) {
	d, _ := portsDesign(t)
	bits := func(s ...int) []int { return s }
	top := d.Module(d.Top)
	for i, p := range top.Ports {
		n := top.Net(p.Net)
		want := make([]int, n.Width)
		for k := range want {
			want[k] = n.Width - 1 - k
		}
		if n.Name == "recs" { // 5 to 3 are lo(1), lo(0) and hi
			want = bits(3, 5, 4, 0, 2, 1)
		}
		if got := portBits(d, n.Type, n.Width); !slices.Equal(got,
			want) {
			t.Errorf("port %d, %s: %v, want %v", i, n.Name, got, want)
		}
	}
	d = &rtl.Design{Types: []rtl.Type{
		{Name: "b", Kind: rtl.LogicType, Width: 1},
		{Name: "r", Kind: rtl.RecordType, Width: 3, Fields: []rtl.Field{
			{Name: "x", Type: "v"}, {Name: "y", Type: "b"},
		}},
		{Name: "v", Kind: rtl.ArrayType, Width: 2, Left: 1, Downto: true,
			Elem: "b"},
	}}
	if got := portBits(d, "r", 3); !slices.Equal(got, bits(2, 1, 0)) {
		t.Errorf("a record: %v", got)
	}
	// A width that is not the type's: plain bits.
	if got := portBits(d, "r", 2); !slices.Equal(got, bits(1, 0)) {
		t.Errorf("another width: %v", got)
	}
}

// TestVendorNames: a primitive that the VHDL has as a component gets
// the names and values nextpnr knows. With the pinned tools the PLL
// gives the same bitstream as the netlist of GHDL and Yosys.
func TestVendorNames(t *testing.T) {
	const vhd = `entity top is port (clk : in bit; q, r : out bit); end;
architecture a of top is
  component SB_PLL40_CORE is
    generic (FEEDBACK_PATH : string; DIVF : bit_vector(6 downto 0);
             SHIFTREG_DIV_MODE : integer; ENABLE_ICEGATE : bit);
    port (REFERENCECLK, RESETB : in bit; PLLOUTCORE : out bit);
  end component;
  component other is
    generic (Name : string);
    port (I : in bit; O : out bit);
  end component;
begin
  u : SB_PLL40_CORE generic map ("SIMPLE", "0111111", 1, '0')
    port map (REFERENCECLK => clk, RESETB => '1', PLLOUTCORE => q);
  v : other generic map ("x") port map (clk, r);
end;
`
	d, ports := mapped(t, sema.Input{Files: []sema.Source{{
		Path: "t.vhd", Text: []byte(vhd)}}}, "top")
	b, err := MappedJSON(d, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	type cell struct {
		Type        string
		Parameters  map[string]string
		Connections map[string][]any
	}
	var j struct {
		Modules map[string]struct{ Cells map[string]cell }
	}
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatal(err)
	}
	c := j.Modules["top"].Cells["u"]
	want := map[string]string{"FEEDBACK_PATH": "SIMPLE",
		"DIVF": "0111111", "ENABLE_ICEGATE": "0",
		"SHIFTREG_DIV_MODE": strings.Repeat("0", 31) + "1"}
	if c.Type != "SB_PLL40_CORE" || !maps.Equal(c.Parameters, want) ||
		len(c.Connections["REFERENCECLK"]) != 1 ||
		len(c.Connections["PLLOUTCORE"]) != 1 {
		t.Errorf("%+v", c)
	}
	if _, ok := j.Modules["SB_PLL40_CORE"]; !ok {
		t.Error("the module of the PLL has another name")
	}
	if c := j.Modules["top"].Cells["v"]; c.Type != "other" {
		t.Errorf("a black box of the user became %q", c.Type)
	}
}

// TestVendorNamesTop: the design itself keeps its name and its ports
// when it is called as a primitive is.
func TestVendorNamesTop(t *testing.T) {
	const vhd = `entity SB_top is port (clk : in bit; q : out bit); end;
architecture a of SB_top is begin q <= clk; end;
`
	d, ports := mapped(t, sema.Input{Files: []sema.Source{{
		Path: "t.vhd", Text: []byte(vhd)}}}, "sb_top")
	b, err := MappedJSON(d, ports, nil)
	if err != nil {
		t.Fatal(err)
	}
	var j struct {
		Modules map[string]struct{ Ports map[string]any }
	}
	if err := json.Unmarshal(b, &j); err != nil {
		t.Fatal(err)
	}
	top, ok := j.Modules["sb_top"]
	if !ok || top.Ports["clk"] == nil || top.Ports["q"] == nil {
		t.Errorf("%s", b)
	}
}

// TestGlobalNets: nextpnr-ice40 puts a global buffer behind a net with
// many loads. The new net has the place of the old one.
func TestGlobalNets(t *testing.T) {
	n, err := parseNetlist([]byte(`{"modules": {"top": {
		"attributes": {"top": "1"},
		"ports": {"q": {"direction": "output", "bits": [2]}},
		"cells": {"c": {"type": "SB_LUT4",
			"attributes": {"src": "a.vhd:3.1-3.4", "gohard.path": "en"},
			"port_directions": {"O": "output"},
			"connections": {"O": [2]}}},
		"netnames": {"en": {"bits": [2], "attributes": {}}}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, net := range []string{"en", "en_$glb_ce", "en_$glb_sr"} {
		if n.netPath(net) != "en" ||
			!strings.Contains(n.netSrc(net), "a.vhd:3.1-3.4") {
			t.Errorf("%s: %q, %q", net, n.netPath(net), n.netSrc(net))
		}
	}
	for _, net := range []string{"x_$glb_ce", "en_$glb_x", ""} {
		if n.netPath(net) != "" || n.netSrc(net) != "" {
			t.Errorf("%q has a source", net)
		}
	}
}
