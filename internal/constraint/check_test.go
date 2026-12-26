package constraint

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/parts"
)

// testParts are a part of each family and none.
var testParts = func() (out [4]parts.Part) {
	for i, name := range []string{"iCE40UP5K-SG48",
		"LFE5U-25F-6BG381C", "GW1NR-LV9QN88PC6/I5"} {
		p, err := parts.Resolve(name, "GW1N-9C")
		if err != nil {
			panic(err)
		}
		out[i] = p
	}
	return out
}()

func testTop() Top {
	port := func(line int, ident string, s Shape, width int, l,
		r int64) Port {
		return Port{Ident: ident, Shape: s, Width: width, Left: l,
			Right: r, Indexed: s == Vector, Path: "top.vhd", Line: line,
			Col: 5, EndCol: 5 + len(ident)}
	}
	return Top{Name: "top", Ports: []Port{
		port(1, "clk", Scalar, 1, 0, 0),
		port(2, "Led", Vector, 3, 2, 0),
		port(3, "up", Vector, 2, 0, 1),
		port(4, `\a-b\`, Scalar, 1, 0, 0),
		port(5, `\Lo\`, Scalar, 1, 0, 0),
		port(6, "rec", Unknown, 0, 0, 0),
	}}
}

func TestNames(t *testing.T) {
	top := testTop()
	for ident, want := range map[string]string{"clk": "clk",
		"Led": "Led", `\a-b\`: `\a-b\`, `\Lo\`: "Lo", `\1a\`: "1a",
		`\x[2]\`: `\x[2]\`, `\a\\b\`: `\a\\b\`} {
		if got := NetName(ident); got != want {
			t.Errorf("%s: %s, want %s", ident, got, want)
		}
	}
	if got := top.Ports[2].Nets(); !slices.Equal(got,
		[]string{"up[0]", "up[1]"}) {
		t.Errorf("nets: %v", got)
	}
	// Bit 0 is the rightmost element whatever the bounds are.
	for _, c := range []struct {
		port, bit int
		want      string
	}{
		{0, 0, "clk"}, {1, 0, "Led(0)"}, {1, 2, "Led(2)"},
		{2, 0, "up(1)"}, {2, 1, "up(0)"}} {
		if got := top.Ports[c.port].Element(c.bit); got != c.want {
			t.Errorf("element: %s, want %s", got, c.want)
		}
	}
	for name, want := range map[string]Match{
		"clk":     {Found, 0, -1, 3},
		"CLK":     {WrongCase, 0, -1, 3},
		"clk[0]":  {NotVector, 0, 0, 3},
		"Led[2]":  {Found, 1, 2, 3},
		"led[2]":  {WrongCase, 1, 2, 3},
		"Led[3]":  {BadIndex, 1, 3, 3},
		"Led":     {Whole, 1, -1, 3},
		`\a-b\`:   {Found, 3, -1, 5},
		`\A-b\`:   {NoPort, -1, -1, 0},
		"Lo":      {Found, 4, -1, 2},
		"lo":      {NoPort, -1, -1, 0},
		"rec.a":   {Unchecked, 5, -1, 3},
		"rec[a]":  {Unchecked, 5, -1, 3},
		"clk.a":   {NoPort, -1, -1, 0},
		"rec[1]":  {Unchecked, 5, 1, 3},
		"Led(2)":  {NoPort, -1, -1, 0},
		"Led[-1]": {NoPort, -1, -1, 0},
		"":        {NoPort, -1, -1, 0},
	} {
		if got := top.Lookup(name); got != want {
			t.Errorf("%q: %+v, want %+v", name, got, want)
		}
	}
	for name, want := range map[string]string{"Led(2)": "Led[2]",
		"Ledd[1]": "Led[1]", "clock": "clk", "zzzzzz": "",
		"Leed[9]": "Led[0]"} {
		if got := top.Suggest(name); got != want {
			t.Errorf("suggest %q: %q, want %q", name, got, want)
		}
	}
}

// TestCheck: every check, positive and negative, on hand-written
// files. The severities are what nextpnr does (testdata/nextpnr).
func TestCheck(t *testing.T) {
	const (
		ice   = 0
		ecp   = 1
		gowin = 2
		other = 3
	)
	pcf := "set_io clk 35\nset_io Led[0] 11\nset_io Led[1] 10\n" +
		"set_io Led[2] 9\nset_io up[0] 6\nset_io up[1] 3\n" +
		"set_io \\a-b\\ 4\nset_io Lo 2\n"
	lpf := `LOCATE COMP "clk" SITE "G2";LOCATE COMP "Led[0]" SITE "B2";
LOCATE COMP "Led[1]" SITE "C2";LOCATE COMP "Led[2]" SITE "C1";
LOCATE COMP "up[0]" SITE "D2";LOCATE COMP "up[1]" SITE "D1";
LOCATE COMP "\a-b\" SITE "E2";LOCATE COMP "Lo" SITE "E1";
`
	cst := "IO_LOC \"clk\" 52;\nIO_LOC \"Led[0]\" 10;\n" +
		"IO_LOC \"Led[1]\" 11;\nIO_LOC \"Led[2]\" 13;\n" +
		"IO_LOC \"up[0]\" 14;\nIO_LOC \"up[1]\" 15;\n" +
		"IO_LOC \"\\a-b\\\" 16;\nIO_LOC \"Lo\" 17;\n"
	for _, c := range []struct {
		name string
		part int
		path string
		src  string
		want []string
	}{
		{"pcf clean", ice, "a.pcf", pcf, nil},
		{"lpf clean", ecp, "a.lpf", lpf, nil},
		{"cst clean", gowin, "a.cst", cst, nil},
		{"unknown port", ice, "a.pcf", pcf + "set_io clkk 99\n",
			[]string{"a.pcf:9 warning unknown-port top has no port " +
				"clkk; did you mean clk?"}},
		{"quiet", ice, "a.pcf", pcf + "set_io -nowarn zzzzzz 99\n",
			[]string{"a.pcf:9 hint unknown-port top has no port zzzzzz"}},
		{"paren index", ice, "a.pcf", pcf + "set_io Led(0) 12\n",
			[]string{"a.pcf:9 warning unknown-port top has no port " +
				"Led(0); did you mean Led[0]?"}},
		{"index", ice, "a.pcf", pcf + "set_io Led[3] 12\n" +
			"set_io clk[0] 13\nset_io Led 14\n",
			[]string{"a.pcf:9 warning index-out-of-range Led[3] is " +
				"outside Led[2] to Led[0], the bits of the port",
				"a.pcf:10 warning index-out-of-range clk[0] has an " +
					"index, but clk is one bit",
				"a.pcf:11 warning index-out-of-range Led is a vector " +
					"of 3 bits; name one, such as Led[0]"}},
		{"lpf one bit index", ecp, "a.lpf", strings.Replace(lpf,
			`"clk"`, `"clk[0]"`, 1), nil},
		{"case", ice, "a.pcf", strings.Replace(pcf, "Led[1]", "led[1]",
			1), []string{"a.pcf:3 error port-case led[1] is not " +
			"matched, because constraint names are case sensitive; " +
			"the port is Led[1]"}},
		{"case, but placed", ice, "a.pcf", pcf + "set_io CLK 12\n",
			[]string{"a.pcf:9 warning port-case CLK is not matched, " +
				"because constraint names are case sensitive; the " +
				"port is clk"}},
		{"unconstrained", ice, "a.pcf", "set_io clk 35\n" +
			"set_io Led[1] 10\nset_io up[0] 6\nset_io up[1] 3\n" +
			"set_io Lo 2\n", []string{
			"top.vhd:2 error unconstrained-port Led[2,0] has no pin " +
				"in target t",
			"top.vhd:4 error unconstrained-port \\a-b\\ has no pin " +
				"in target t"}},
		{"unconstrained cst", gowin, "a.cst", strings.Replace(cst,
			"IO_LOC \"Lo\"", " IO_LOC \"Lo\"", 1), []string{
			"a.cst:8 warning ignored ignored: nextpnr-himbaechel " +
				"skips this IO_LOC, which does not start its line",
			"top.vhd:5 error unconstrained-port Lo has no pin in " +
				"target t"}},
		{"no pin file", ice, "a.sdc", "create_clock -period 10 " +
			"[get_ports clk]\n", nil},
		{"unconstrained elsewhere", other, "a.qsf",
			"set_location_assignment PIN_1 -to clk\n" +
				"set_location_assignment PIN_2 -to Led[0]\n" +
				"set_location_assignment PIN_3 -to up[0]\n" +
				"set_location_assignment PIN_4 -to up[1]\n" +
				"set_location_assignment PIN_5 -to Lo\n" +
				"set_location_assignment PIN_6 -to {\\a-b\\ }\n",
			[]string{"top.vhd:2 warning unconstrained-port Led[2:1] " +
				"has no pin in target t"}},
		{"duplicate pin", ice, "a.pcf", strings.Replace(pcf, "10",
			"35", 1), []string{"a.pcf:3 error duplicate-pin pin 35 " +
			"is given to Led[1] and to clk"}},
		{"duplicate port", ice, "a.pcf", pcf + "set_io clk 12\n",
			[]string{"a.pcf:9 error duplicate-port clk is placed more " +
				"than once"}},
		{"placed again", ecp, "a.lpf", lpf +
			"LOCATE COMP \"clk\" SITE \"F2\";\n",
			[]string{"a.lpf:5 warning duplicate-port clk is placed " +
				"more than once"}},
		{"unknown pin", ice, "a.pcf", strings.Replace(pcf, "35", "99",
			1), []string{"a.pcf:1 error unknown-pin iCE40UP5K-SG48 " +
			"has no user pin 99"}},
		{"unknown pin lpf", ecp, "a.lpf", strings.Replace(lpf, `"G2"`,
			`"g2"`, 1), []string{"a.lpf:1 error unknown-pin " +
			"LFE5U-25F-6BG381C has no user pin g2"}},
		{"pins unknown", gowin, "a.cst", strings.Replace(cst, "52",
			"999", 1), nil}, // no chip database
		{"io type", ecp, "a.lpf", lpf + "IOBUF PORT \"clk\" " +
			"IO_TYPE=LVCMOS99 DRIVE=5 FOO=BAR VREF=OFF;\n" +
			"IOBUF PORT \"Lo\" IO_TYPE=LVDS DRIVE=8;\n",
			[]string{"a.lpf:5 error bad-io-standard IO_TYPE=LVCMOS99 " +
				"is not valid here: it is none of the I/O standards " +
				"of the family",
				"a.lpf:5 error bad-io-standard DRIVE=5 is not valid " +
					"here: it is 4, 8, 12 or 16",
				"a.lpf:5 warning ignored ignored: nextpnr-ecp5 knows " +
					"no IOBUF attribute FOO"}},
		{"io type cst", gowin, "a.cst", cst + "IO_PORT \"clk\" " +
			"IO_TYPE=lvcmos33 PULL_MODE=WEIRD;\n",
			[]string{"a.cst:9 error bad-io-standard PULL_MODE=WEIRD " +
				"is not valid here: it is DOWN, KEEPER, NONE or UP"}},
		{"pull-up", ice, "a.pcf", strings.Replace(pcf, "set_io clk",
			"set_io -pullup_resistor 10K clk", 1), nil},
		{"clock", ice, "a.pcf", pcf + "set_frequency Lo 10\n" +
			"set_frequency clk 12\nset_frequency inside 12\n",
			[]string{"a.pcf:9 warning clock-not-clock Lo has a clock " +
				"constraint, but top never uses it as a clock"}},
		{"syntax", ice, "a.pcf", pcf + "foo\n", []string{
			"a.pcf:9 error syntax PCF: nextpnr-ice40 knows only " +
				"set_io and set_frequency, not foo"}},
		{"placed again tcl", other, "a.xdc",
			"set_property PACKAGE_PIN A1 [get_ports rec[a]]\n" +
				"set_property PACKAGE_PIN A2 [get_ports \\\n" +
				" {clk \\\n }]\n" +
				"set_property PACKAGE_PIN A3 [get_ports clk]\n" +
				"set_property IOSTANDARD X " +
				"[get_ports -quiet {Led[*] gone}]\n" +
				"set_property IOSTANDARD X [get_ports -regexp .*]\n",
			[]string{"a.xdc:5 warning duplicate-port clk is placed " +
				"more than once",
				"a.xdc:6 hint unknown-port top has no port gone",
				"top.vhd:2 warning unconstrained-port Led has no pin " +
					"in target t",
				"top.vhd:3 warning unconstrained-port up has no pin " +
					"in target t",
				"top.vhd:4 warning unconstrained-port \\a-b\\ has no " +
					"pin in target t",
				"top.vhd:5 warning unconstrained-port Lo has no pin " +
					"in target t"}},
		{"frequency as nextpnr reads it", ice, "a.pcf", pcf +
			"set_frequency clk 12MHz\n",
			[]string{"a.pcf:9 warning ignored ignored: nextpnr reads " +
				"the frequency 12MHz as 12"}},
		{"tcl", other, "a.sdc", "source x\ncreate_clock -period 10 " +
			"[get_ports {ck Le* zz*}]\n", []string{
			"a.sdc:1 hint ignored ignored: GoHard does not read the " +
				"Tcl command source",
			"a.sdc:2 warning unknown-port top has no port ck; did " +
				"you mean clk?",
			"a.sdc:2 warning clock-not-clock Le* has a clock " +
				"constraint, but top never uses it as a clock",
			"a.sdc:2 warning unknown-port top has no port zz*"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := Parse(c.path, FormatOf(c.path), []byte(c.src))
			top := testTop()
			ds := Check(Input{Target: "t", Files: []*File{f}, Top: &top,
				Part:     testParts[c.part],
				NotClock: func(p int) bool { return p != 0 }})
			var got []string
			for _, d := range ds {
				got = append(got, fmt.Sprintf("%s:%d %s %s %s", d.Path,
					d.Line, d.Severity, strings.TrimPrefix(
						string(d.Code), "constraint/"), d.Message))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"),
					strings.Join(c.want, "\n"))
			}
		})
	}
	hx, _ := parts.Resolve("iCE40HX1K-TQ144", "")
	f := Parse("a.pcf", PCF, []byte("set_io -pullup_resistor 10K clk 21\n"))
	if ds := Check(Input{Files: []*File{f}, Part: hx}); len(ds) != 1 ||
		ds[0].Code != diag.ConstraintBadIOStandard {
		t.Errorf("pull-up resistor on an HX1K: %v", ds)
	}
}

// TestVendorNames: Quartus, Vivado and Radiant keep the VHDL index of
// a bit; nextpnr's flows count from 0.
func TestVendorNames(t *testing.T) {
	vec := func(name string, l, r int64) Port {
		w := int(max(l-r, r-l)) + 1
		p := Port{Ident: name, Shape: Vector, Width: w, Indexed: true,
			Left: l, Right: r, Path: "top.vhd", Line: 1, Col: 1}
		if w == 1 {
			p.Shape = Scalar
		}
		return p
	}
	top := Top{Name: "top", Ports: []Port{vec("hi", 8, 1),
		vec("up", 0, 3), vec("one", 5, 5),
		{Ident: "arr", Shape: Vector, Width: 4}}}
	v := top.For(XDC, parts.Other)
	for name, want := range map[string]Match{
		"hi[8]": {Found, 0, 7, 2}, "hi[1]": {Found, 0, 0, 2},
		"hi[0]": {BadIndex, 0, 0, 2}, "hi[9]": {BadIndex, 0, 8, 2},
		"up[0]": {Found, 1, 3, 2}, "HI[1]": {WrongCase, 0, 0, 2},
		"one[5]": {Found, 2, 0, 3}, "one[0]": {BadIndex, 2, 0, 3},
		"hi[8:1]":   {Unchecked, 0, -1, 2},
		"arr[1]":    {Unchecked, 3, 1, 3},
		"arr[1][0]": {Unchecked, 3, -1, 3},
		"hi[x]":     {NoPort, -1, -1, 0}} {
		if got := v.Lookup(name); got != want {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
	for _, p := range v.Ports[:2] {
		for bit, n := range p.Nets() {
			m := v.Lookup(n)
			if m.Status != Found || m.Bit != bit ||
				strings.NewReplacer("(", "[", ")", "]").Replace(
					p.Element(bit)) != n {
				t.Errorf("%s: %+v, bit %d", n, m, bit)
			}
		}
	}
	if got := v.Suggest("hii[8]"); got != "hi[8]" {
		t.Error(got)
	}
	if got := top.For(PCF, parts.ICE40).Lookup("hi[8]"); got.Status !=
		BadIndex {
		t.Errorf("pcf: %+v", got)
	}
	if VendorNames(SDC, parts.ECP5) || !VendorNames(SDC, parts.Other) {
		t.Error("an SDC file belongs to the family's flow")
	}
	src := "set_location_assignment PIN_1 -to hi[8]\n" +
		"set_location_assignment PIN_2 -to up[0]\n" +
		"set_location_assignment PIN_3 -to one[5]\n" +
		"set_location_assignment PIN_4 -to arr[1][0]\n"
	var got []string
	for _, d := range Check(Input{Target: "t", Top: &top, Files: []*File{
		Parse("a.qsf", QSF, []byte(src))}}) {
		got = append(got, d.Severity.String()+" "+d.Message)
	}
	if want := []string{"warning hi[7:1] has no pin in target t",
		"warning up[3:1] has no pin in target t"}; !slices.Equal(got,
		want) {
		t.Errorf("got %q", got)
	}
}

func TestRanges(t *testing.T) {
	if got := ranges([]int{0, 2, 3, 4, 7}); got != "7,4:2,0" {
		t.Error(got)
	}
}

// TestByteOrderMark: the message names the mark nobody sees.
func TestByteOrderMark(t *testing.T) {
	for _, c := range []struct {
		path, src string
		note      bool
	}{
		{"a.pcf", "\ufeffset_io clk 35\n", true},
		{"a.pcf", "\ufeff# comment\nset_io clk 35\n", true},
		{"a.lpf", "\ufeffLOCATE COMP \"clk\" SITE \"P3\";\n", true},
		{"a.cst", "\ufeffIO_LOC \"clk\" 52;\n", true},
		{"a.sdc", "\ufeffcreate_clock -period 10 [get_ports clk]\n",
			true},
		{"a.pcf", "set_iox clk 35\n", false},
		{"a.pcf", "set_io clk 35\nset_iox\ufeff clk 35\n", false},
	} {
		part, err := parts.Resolve(map[string]string{
			"a.lpf": "LFE5U-25F-6BG381C", "a.cst": "GW1N-LV1QN48C6/I5",
		}[c.path], "")
		if part.Name == "" {
			part, err = parts.Resolve("up5k-sg48", "")
		}
		if err != nil {
			t.Fatal(err)
		}
		f := Parse(c.path, FormatOf(c.path), []byte(c.src))
		note := false
		for _, d := range Check(Input{Files: []*File{f}, Part: part}) {
			note = note || strings.Contains(d.Message,
				"byte order mark")
			if note && strings.Contains(d.Message, "\ufeff") {
				t.Errorf("%q: %q shows the mark", c.src, d.Message)
			}
		}
		if note != c.note {
			t.Errorf("%q: note %v", c.src, note)
		}
	}
}
