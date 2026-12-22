package constraint

import (
	"fmt"
	"strings"
	"testing"
)

// dump writes the model of a file, one line a constraint or problem.
func dump(f *File) string {
	var b strings.Builder
	for _, c := range f.Constraints {
		kind := []string{"", "loc", "io", "clock", "timing"}[c.Kind]
		fmt.Fprintf(&b, "%s %s", kind, c.Port.Text)
		for _, p := range c.Pins {
			fmt.Fprintf(&b, " @%s", p.Text)
		}
		for _, a := range c.Attrs {
			fmt.Fprintf(&b, " %s=%s", a.Name.Text, a.Value.Text)
		}
		if c.MHz != 0 {
			fmt.Fprintf(&b, " %gMHz", c.MHz)
		}
		if c.ClockName != "" {
			fmt.Fprintf(&b, " name:%s", c.ClockName)
		}
		for _, x := range []struct {
			on bool
			s  string
		}{{c.Net, "net"}, {c.Pattern, "pattern"}, {c.Quiet, "quiet"},
			{c.Dropped, "dropped"}} {
			if x.on {
				b.WriteString(" " + x.s)
			}
		}
		b.WriteString("\n")
	}
	for _, p := range f.Problems {
		word := "ignored"
		if p.Refused {
			word = "refused"
		} else if p.Tcl {
			word = "tcl"
		}
		line, col := f.Position(p.Start)
		fmt.Fprintf(&b, "%d:%d %s: %s\n", line, col, word, p.Message)
	}
	return b.String()
}

// invariants checks what holds for every input: the items tile the
// text and every span is a part of the file with the name's text.
func invariants(t *testing.T, f *File) {
	t.Helper()
	at := 0
	var joined strings.Builder
	for _, it := range f.Items {
		if it.Start != at || it.End <= it.Start {
			t.Fatalf("item %+v does not start at %d", it, at)
		}
		joined.WriteString(f.Text[it.Start:it.End])
		at = it.End
	}
	if joined.String() != f.Text {
		t.Fatalf("the items do not round-trip: %q", f.Text)
	}
	name := func(n Name) {
		if f.Text[n.Start:n.End] != n.Text {
			t.Fatalf("span %+v of %q", n, f.Text)
		}
		line, col := f.Position(n.Start)
		if f.Offset(line, col) != n.Start {
			t.Fatalf("position of %d in %q", n.Start, f.Text)
		}
	}
	for _, c := range f.Constraints {
		name(c.Port)
		if c.Port.Text == "" || c.Port.Start < c.Span.Start ||
			c.Port.End > c.Span.End {
			t.Fatalf("port %+v outside its statement %+v", c.Port,
				c.Span)
		}
		for _, p := range c.Pins {
			name(p)
		}
		for _, a := range c.Attrs {
			name(a.Value)
		}
	}
	for _, p := range f.Problems {
		if p.Start < 0 || p.End < p.Start || p.End > len(f.Text) {
			t.Fatalf("problem %+v", p)
		}
	}
}

var parseCases = []struct {
	name, path, src, want string
}{
	{"pcf", "a.pcf", "# board\n" +
		"set_io clk 35 # 12 MHz\n" +
		"set_io -nowarn -pullup yes led[0]\t11\r\n" +
		"set_io -pullup_resistor 10K b 10\n" +
		"set_io --warn-no-port c 9\n" +
		"set_frequency clk 12.5\n",
		"loc clk @35\n" +
			"loc led[0] @11 -pullup=yes quiet\n" +
			"loc b @10 -pullup_resistor=10K\n" +
			"loc c @9\n" +
			"clock clk 12.5MHz net\n"},
	{"pcf refused", "a.pcf", "set_io a\nset_io -pullup maybe b 1\n" +
		"SET_IO c 2\nset_frequency clk\nset_frequency clk fast\n" +
		"set_io -pullup\n",
		"loc b @1 -pullup=maybe\nclock clk net\n" +
			"1:1 refused: expected set_io [options] PORT PIN\n" +
			"2:16 refused: -pullup takes yes or no, not maybe\n" +
			"3:1 refused: nextpnr-ice40 knows only set_io and " +
			"set_frequency, not SET_IO\n" +
			"4:1 refused: expected set_frequency NET MHZ\n" +
			"5:19 refused: fast is not a frequency in MHz\n" +
			"6:1 refused: expected set_io [options] PORT PIN\n"},
	{"pcf ignored", "a.pcf", "set_io -io led 11 extra\n",
		"loc led @11\n1:8 ignored: nextpnr-ice40 ignores the option " +
			"-io\n1:19 ignored: nextpnr-ice40 ignores what follows " +
			"the pin\n"},
	{"lpf", "b.lpf", "BLOCK RESETPATHS ;\n" +
		"LOCATE COMP \"clk\" SITE \"G2\"; // 25 MHz\n" +
		"IOBUF PORT \"clk\" PULLMODE=NONE\n  IO_TYPE=LVCMOS33;\n" +
		"FREQUENCY PORT \"clk\" 25 MHZ;\n" +
		"FREQUENCY NET \"pll/x\" 125000 KHz; # derived\n" +
		"LOCATE COMP led[0] SITE B2;SYSCONFIG MCCLK_FREQ=62;\n;",
		"loc clk @G2\nio clk PULLMODE=NONE IO_TYPE=LVCMOS33\n" +
			"clock clk 25MHz\nclock pll/x 125MHz net\n" +
			"loc led[0] @B2\n"},
	{"lpf refused", "b.lpf", "LOCATE COMP \"a\" \"B2\";\n" +
		"LOCATE COMP \"a SITE \"B2\";\nIOBUF ALLPORTS IO_TYPE=X;\n" +
		"IOBUF PORT \"a\" IO_TYPE;\nFREQUENCY PORT \"a\" 25MHZ;\n" +
		"FREQUENCY PORT \"a\" 25 PS;\nSYSCONFIG FOO=1;\n" +
		"FREQUENCY PORT \"a\" 25MHZ MHZ;\nLOCATE COMP \"a\" SITE \"B2\"",
		"clock a 25MHz\n" +
			"1:1 refused: expected LOCATE COMP \"PORT\" SITE \"PIN\";\n" +
			"2:1 refused: a quoted name has no closing quote\n" +
			"3:1 refused: expected IOBUF PORT \"PORT\" ATTR=VALUE...;\n" +
			"4:16 refused: expected ATTR=VALUE, not IO_TYPE\n" +
			"5:1 refused: expected FREQUENCY PORT \"NAME\" NUMBER " +
			"MHZ;\n" +
			"6:23 refused: the unit is MHZ, KHZ or HZ, not PS\n" +
			"7:11 refused: nextpnr-ecp5 knows no SYSCONFIG key FOO\n" +
			"8:20 ignored: nextpnr reads the frequency 25MHZ as 25\n" +
			"9:1 refused: expected ; at the end of the statement\n"},
	{"lpf ignored", "b.lpf", "locate comp \"a\" site \"B2\";\n" +
		"FREQUENCY 25 MHZ;\nDEFINE PORT GROUP \"x\" \"y\";\n",
		"1:1 ignored: nextpnr-ecp5 ignores locate comp\n" +
			"2:1 ignored: nextpnr-ecp5 ignores FREQUENCY 25\n" +
			"3:1 ignored: nextpnr-ecp5 ignores DEFINE PORT\n"},
	{"cst", "c.cst", "// Tang Nano 9K\n" +
		"IO_LOC \"clk\" 52;\n" +
		"IO_PORT \"clk\" IO_TYPE=LVCMOS33 PULL_MODE=UP;\n" +
		"IO_LOC \"d_p\" 71,70; // pair\n" +
		"IO_LOC  \"led[0]\"  IOB8A ;\nCLOCK_LOC \"clk\" BUFG;\n",
		"loc clk @52\nio clk IO_TYPE=LVCMOS33 PULL_MODE=UP\n" +
			"loc d_p @71 @70\nloc led[0] @IOB8A\n"},
	{"cst dropped", "c.cst", " IO_LOC \"a\" 1;\nIO_LOC\t\"b\" 2;\n" +
		"io_loc \"c\" 3;\nIO_LOC d 4;\nIO_LOC \"e\" 5;IO_LOC \"f\" 6;\n" +
		"IO_LOC \"g\" 7\nIO_PORT \"g\" DRIVE;\nfoo;\n/* x */\n",
		"loc a @1 dropped\nloc b @2 dropped\nloc c @3 dropped\n" +
			"loc d @4 dropped\nloc e @5\nloc f @6 dropped\n" +
			"loc g @7 dropped\nio g\n" +
			"1:2 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which does not start its line\n" +
			"2:1 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which is not written as KEYWORD \"NAME\" VALUE; with " +
			"spaces\n" +
			"3:1 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which is not written as KEYWORD \"NAME\" VALUE; with " +
			"spaces\n" +
			"4:1 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which is not written as KEYWORD \"NAME\" VALUE; with " +
			"spaces\n" +
			"5:14 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which is not alone on its line\n" +
			"6:1 ignored: nextpnr-himbaechel skips this IO_LOC, " +
			"which is not written as KEYWORD \"NAME\" VALUE; with " +
			"spaces\n" +
			"7:13 ignored: expected ATTR=VALUE, not DRIVE\n" +
			"8:1 ignored: nextpnr-himbaechel skips statements other " +
			"than IO_LOC, IO_PORT and CLOCK_LOC\n" +
			"9:1 ignored: nextpnr-himbaechel skips statements other " +
			"than IO_LOC, IO_PORT and CLOCK_LOC\n"},
	{"sdc", "d.sdc", "# clocks\n" +
		"create_clock -name sys -period 20.0 [get_ports {clk}]\n" +
		"create_clock -period 8 -waveform {0 4} \\\n  " +
		"[get_nets pll_clk]; derive_pll_clocks\n" +
		"create_clock -name virt -period 5\n" +
		"create_generated_clock -name g -source [get_ports clk] " +
		"-divide_by 2 [get_ports out]\n" +
		"set_false_path -from [get_ports {rst btn[*]}] -to [all_registers]\n" +
		"set_input_delay -clock sys 1.5 [get_ports [list a b[1]]]\n" +
		"set_output_delay -clock [get_clocks sys] -max 2 " +
		"[get_ports $x]\n",
		"clock clk 50MHz name:sys\nclock pll_clk 125MHz net\n" +
			"timing clk name:g\ntiming out name:g\ntiming rst\n" +
			"timing btn[*] pattern\ntiming a\ntiming b[1]\n"},
	{"sdc tcl", "d.sdc", "set period 10\nforeach p $ps { x }\n" +
		"create_clock -period fast [get_ports clk]\n" +
		"create_clock -period 10 [get_ports {a\n" +
		"create_clock -period 10 [get_ports b]\n",
		"clock clk\nclock b 100MHz\n" +
			"1:1 tcl: GoHard does not read the Tcl command set\n" +
			"2:1 tcl: GoHard does not read the Tcl command foreach\n" +
			"3:22 refused: fast is not a period in nanoseconds\n" +
			"4:25 refused: unterminated [\n"},
	{"qsf", "e.qsf", "set_global_assignment -name DEVICE X\n" +
		"set_location_assignment PIN_AF14 -to CLOCK_50\n" +
		"set_location_assignment -to \"LEDR[0]\" pin_v16\n" +
		"set_instance_assignment -name IO_STANDARD \"3.3-V LVTTL\" " +
		"-to LEDR[0]\n" +
		"set_instance_assignment -name GLOBAL_SIGNAL OFF -to a|b\n" +
		"set_location_assignment LAB_X1_Y1 -to z\n" +
		"set_location_assignment PIN_1 -to $x\n" +
		"set_location_assignment -remove PIN_2 -to y\nsource x.tcl\n",
		"loc CLOCK_50 @AF14\nloc LEDR[0] @v16\n" +
			"io LEDR[0] IO_STANDARD=3.3-V LVTTL\n" +
			"io a|b GLOBAL_SIGNAL=OFF net\n" +
			"9:1 tcl: GoHard does not read the Tcl command source\n"},
	{"xdc", "f.xdc", "set_property PACKAGE_PIN W5 [get_ports clk]\n" +
		"set_property -dict { PACKAGE_PIN E3   IOSTANDARD LVCMOS33 }" +
		" [get_ports { led[1] }]; #IO_L12P\n" +
		"set_property IOSTANDARD LVCMOS33 [get_ports {sw[*]}]\n" +
		"create_clock -add -name sys -period 10.00 " +
		"-waveform {0 5} [get_ports { clk }];\n" +
		"set_property CFGBVS VCCO [current_design]\n",
		"loc clk @W5\nloc led[1] @E3\nio led[1] IOSTANDARD=LVCMOS33\n" +
			"io sw[*] IOSTANDARD=LVCMOS33 pattern\n" +
			"clock clk 100MHz name:sys\n"},
	{"pdc", "g.pdc", "ldc_set_location -site {A1} [get_ports p]\n" +
		"ldc_set_port -iobuf {IO_TYPE=LVCMOS33 PULLMODE=NONE} " +
		"[get_ports {q[0]}]\n" +
		"set_io led -pinname B2 -fixed yes\n",
		"loc p @A1\nio q[0] IO_TYPE=LVCMOS33 PULLMODE=NONE\n" +
			"loc led @B2\nio led -fixed=yes\n"},
	{"none", "x.txt", "set_io a b\n", ""},
	{"empty", "x.pcf", "", ""},
}

func TestParse(t *testing.T) {
	for _, c := range parseCases {
		t.Run(c.name, func(t *testing.T) {
			f := Parse(c.path, FormatOf(c.path), []byte(c.src))
			invariants(t, f)
			if got := dump(f); got != c.want {
				t.Errorf("got\n%s\nwant\n%s", got, c.want)
			}
		})
	}
}

func TestFormatOf(t *testing.T) {
	for path, want := range map[string]Format{"a.pcf": PCF,
		"x/B.LPF": LPF, "c.cst": CST, "c.sdc": SDC, "c.qsf": QSF,
		"c.xdc": XDC, "c.pdc": PDC, "c.vhd": FormatNone,
		"pcf": FormatNone, "c.": FormatNone} {
		if got := FormatOf(path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	for _, e := range Extensions() {
		if f := FormatOf("x" + e); f == FormatNone ||
			f.Tcl() != (f != PCF && f != LPF && f != CST) {
			t.Errorf("%s: %v", e, f)
		}
	}
}

func TestLookupAt(t *testing.T) {
	f := Parse("a.pcf", PCF, []byte("set_io clk 35\nset_io led 11\n"))
	off := strings.Index(f.Text, "led")
	if c, ok := f.PortAt(off + 1); !ok || c.Port.Text != "led" {
		t.Errorf("PortAt: %+v, %v", c, ok)
	}
	if _, ok := f.PortAt(0); ok {
		t.Error("a port at set_io")
	}
	if c, p, ok := f.PinAt(off + 4); !ok || p.Text != "11" ||
		c.Port.Text != "led" {
		t.Errorf("PinAt: %+v, %v", p, ok)
	}
	got := Apply(f.Text, []Edit{{Span{off, off + 3}, "lamp"},
		{Span{7, 10}, "clk_i"}})
	if got != "set_io clk_i 35\nset_io lamp 11\n" {
		t.Errorf("Apply: %q", got)
	}
	if f.Offset(9, 9) != len(f.Text) || f.Offset(0, 1) != 0 ||
		f.Offset(1, 99) != 13 {
		t.Error("Offset does not clamp")
	}
}

// TestParseErrorBudget: a file of words that never end takes a bounded
// number of scans.
func TestParseErrorBudget(t *testing.T) {
	src := strings.Repeat("create_clock {\n", 100_000)
	f := Parse("a.sdc", SDC, []byte(src))
	invariants(t, f)
	if len(f.Problems) != maxTclErrors+1 {
		t.Errorf("%d problems", len(f.Problems))
	}
}

// TestQuartusPins: the reserved pins and the negative half of a
// differential pair, which Quartus writes itself, are no ports.
func TestQuartusPins(t *testing.T) {
	f := Parse("a.qsf", QSF, []byte("set_location_assignment PIN_A1 "+
		"-to \"rx(n)\"\nset_location_assignment PIN_A2 -to "+
		"~ALTERA_DATA0~\nset_location_assignment PIN_A3 -to rx\n"))
	if len(f.Constraints) != 1 || f.Constraints[0].Port.Text != "rx" {
		t.Errorf("%+v", f.Constraints)
	}
}

// TestFrequency: the values nextpnr-ice40 and nextpnr-ecp5 0.11.1 used
// for each word (std::stof), and the words they crash on.
func TestFrequency(t *testing.T) {
	for word, want := range map[string]float64{"12": 12, ".5": 0.5,
		"+12": 12, "12MHz": 12, "12,5": 12, "0x10": 16, "0": 0,
		"-5": 0, "1e1x": 10} {
		f := Parse("a.pcf", PCF, []byte("set_frequency clk "+word))
		if len(f.Constraints) != 1 || f.Constraints[0].MHz != want {
			t.Errorf("%s: %+v", word, f.Constraints)
		}
		for _, p := range f.Problems {
			if p.Refused {
				t.Errorf("%s is refused: %s", word, p.Message)
			}
		}
	}
	for _, word := range []string{"abc", "1e999", "-", "MHz12"} {
		f := Parse("a.pcf", PCF, []byte("set_frequency clk "+word))
		if len(f.Problems) != 1 || !f.Problems[0].Refused {
			t.Errorf("%s: %+v", word, f.Problems)
		}
	}
}

// TestLinear: a long line, and many names in the wrong letter case,
// take time linear in the file: when it was quadratic, each took
// minutes.
func TestLinear(t *testing.T) {
	const n = 100_000
	f := Parse("a.cst", CST, []byte(strings.Repeat(
		`IO_LOC "clk" 5;`, n)))
	if len(f.Constraints) != n || f.Constraints[0].Dropped ||
		!f.Constraints[1].Dropped {
		t.Fatalf("%d constraints", len(f.Constraints))
	}
	top := testTop()
	f = Parse("a.pcf", PCF, []byte(strings.Repeat("set_io CLK 35\n",
		n)))
	if ds := Check(Input{Files: []*File{f}, Top: &top,
		Part: testParts[0]}); len(ds) < n {
		t.Errorf("%d diagnostics", len(ds))
	}
}

func FuzzConstraint(f *testing.F) {
	for _, c := range parseCases {
		f.Add(uint8(FormatOf(c.path)), c.src)
	}
	top := testTop()
	f.Fuzz(func(t *testing.T, format uint8, src string) {
		file := Parse("x", Format(format%8), []byte(src))
		invariants(t, file)
		off := len(src) * int(format) / 256
		if _, start, _ := file.Context(off); start < 0 || start > off {
			t.Errorf("Context(%d) starts at %d", off, start)
		}
		Check(Input{Target: "t", Files: []*File{file, file}, Top: &top,
			Part:     testParts[format/8%4],
			NotClock: func(int) bool { return true }})
	})
}
