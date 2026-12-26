package impl

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

func TestParsePart(t *testing.T) {
	for _, c := range []struct{ in, chip, want string }{
		{"up5k-sg48", "", "ice40-up5k-sg48 ice40 up5k sg48  "},
		{"iCE40-HX1K-TQ144", "", "ice40-hx1k-tq144 ice40 hx1k tq144  "},
		{"LFE5U-25F-6BG381C", "",
			"LFE5U-25F-6BG381C ecp5 25k CABGA381 6 "},
		{"lfe5um5g-85f-8bg756c", "",
			"LFE5UM5G-85F-8BG756C ecp5 um5g-85k CABGA756 8 "},
		{"gw1nr-lv9qn88pc6/i5", "gw1n-9c", "GW1NR-LV9QN88PC6/I5 " +
			"gowin GW1NR-LV9QN88PC6/I5   GW1N-9C"},
		{"GW2A-LV18PG256C8/I7", "GW2A-18C", "GW2A-LV18PG256C8/I7 " +
			"gowin GW2A-LV18PG256C8/I7   GW2A-18C"},
		{"GW1N-LV1QN48C6/I5", "", "GW1N-LV1QN48C6/I5 gowin " +
			"GW1N-LV1QN48C6/I5   GW1N-1"},
		// The spellings of a gohard.yaml give the same names.
		{"iCE40UP5K-SG48", "", "ice40-up5k-sg48 ice40 up5k sg48  "},
		{"iCE5LP4K-SG48", "", "ice40-u4k-sg48 ice40 u4k sg48  "},
		{"ice40-hx4k-tq144:4k", "",
			"ice40-hx4k-tq144 ice40 hx4k tq144  "},
	} {
		p, err := ParsePart(c.in, c.chip)
		d := Describe(p)
		got := strings.Join([]string{d.Name, d.Family, d.Device,
			d.Package, d.Speed, d.Chip}, " ")
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v", c.in, got, err)
		}
	}
	for _, c := range [][2]string{{"", ""}, {"up5k", ""},
		{"xc7a35tcpg236-1", ""}, {"up5k-sg48 --run x", ""},
		{"up5k-sg48", "GW1N-9C"}, {"GW1NR-LV9QN88PC6/I5", "a b"},
		{"LFE5U-24F-6BG381C", ""}, {"up5k-tq144", ""},
		// nextpnr refused these too: two dies carry the number.
		{"GW1NR-LV9QN88PC6/I5", ""},
		{"GW1N-LV1QN48C6/I5", "GW1N-4"}} {
		if p, err := ParsePart(c[0], c[1]); err == nil {
			t.Errorf("%q: %+v", c, p)
		}
	}
}

func FuzzParsePart(f *testing.F) {
	for _, s := range []string{"ice40-up5k-sg48", "LFE5U-25F-6BG381C",
		"GW1NR-LV9QN88PC6/I5"} {
		f.Add(s, "GW1N-9C")
		f.Add(s, "")
	}
	f.Fuzz(func(t *testing.T, s, chip string) {
		p, err := ParsePart(s, chip)
		if err != nil {
			return
		}
		// The canonical name parses to the same part and is safe as a
		// program argument.
		d := Describe(p)
		q, err := ParsePart(d.Name, chip)
		if err != nil || Describe(q) != d {
			t.Fatalf("%q: %+v, then %+v, %v", s, d, Describe(q), err)
		}
		if strings.HasPrefix(d.Device, "-") ||
			strings.ContainsAny(d.Name, " \t\n") {
			t.Fatalf("%q gives %+v", s, d)
		}
	})
}

func TestNormalize(t *testing.T) {
	in := `{"creator": "Yosys 0.72 (g++ 14)", "src": ` +
		`"a.vhd:1.2|/nix/store/x/bin/../share/yosys/ice40/ff.v:2.5",` +
		`"threads": "0001"}`
	want := `{"creator": "", "src": ` +
		`"a.vhd:1.2|$YOSYS/ice40/ff.v:2.5","threads": ""}`
	if got := string(Normalize([]byte(in))); got != want {
		t.Errorf("got %s", got)
	}
	log := "Info: time = 0.03s\nInfo:  79 | 0 65 |  0 65 | 0|  " +
		"0.02       0.02|\nInfo: 79.74 MHz\n"
	if got := string(NormalizeLog([]byte(log))); got != "Info: time = "+
		"*s\nInfo:  79 | 0 65 |  0 65 | 0|  *|\nInfo: 79.74 MHz\n" {
		t.Errorf("got %s", got)
	}
}

func TestParseSrc(t *testing.T) {
	known := func(p string) bool { return p == "a.vhd" || p == "c:/b" }
	got := parseSrc("a.vhd:3.4|x.v:1.1|a.vhd:3.4|c:/b:5.6-7.8|a.vhd:0.1"+
		"|a.vhd:x|a.vhd|", known)
	want := []Span{{Path: "a.vhd", Line: 3, Column: 4},
		{Path: "c:/b", Line: 5, Column: 6, EndLine: 7, EndColumn: 8}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v", got)
	}
}

// FuzzImplResults feeds arbitrary files to the readers of tool output: they
// give an error or a record, never a panic (P6).
func FuzzImplResults(f *testing.F) {
	f.Add([]byte(`{"modules":{"t":{"attributes":{"top":"1"},"ports":`+
		`{"q":{"direction":"output","bits":[2,"x"]}},"cells":{"c":`+
		`{"type":"IBUF","port_directions":{"O":"output"},"connections"`+
		`:{"O":[2],"I":[3]},"attributes":{"src":"a:1.2"}}},"netnames":`+
		`{"n":{"bits":[2,3],"upto":1,"offset":-4}}}}}`),
		[]byte(`{"fmax":{"n[0]":{"achieved":1}},"utilization":{"a":{}},`+
			`"critical_paths":[{"path":[{"type":"clk-to-q"},{"type":`+
			`"routing","net":"n[1]","to":{"loc":[1]}}]}]}`))
	f.Add([]byte(`{"modules":{"t":{"ports":{"q":{"bits":[2]}},"cells":`+
		`{"r":{"type":"SB_DFF","port_directions":{"Q":"output","D":`+
		`"input"},"connections":{"Q":[2],"D":[2]},"attributes":{`+
		`"gohard.path":"u.p","src":"a:1.2"}}},"netnames":{"n":{"bits":`+
		`[2]}}}}}`), []byte(`{"fmax":{"c":{"constraint":1e9}},`+
		`"utilization":{"a":{}},"critical_paths":[{"from":"posedge c",`+
		`"to":"posedge c","path":[{"type":"clk-to-q"},{"type":"routing"`+
		`,"net":"n"},{"type":"setup","delay":1,"to":{"cell":"r_LC",`+
		`"port":"I0"}}]}],"detailed_net_timings":[{"net":"n","event":`+
		`"posedge c","endpoints":[{"cell":"r_LC","port":"I0","event":`+
		`"posedge c","delay":[1,2]}]}]}`))
	f.Fuzz(func(t *testing.T, netlist, rep []byte) {
		n, err := parseNetlist(netlist)
		if err != nil {
			return
		}
		n.ports()
		n.cells()
		_, _ = placementDigest(netlist) // must not panic
		r, err := parseReport(rep)
		if err != nil {
			return
		}
		l := newLocator(n, []Input{{Path: "a"}}, []Signal{{Name: "n"}})
		paths := r.paths(l)
		late, signals := r.registers(l, paths)
		if _, err := Marshal(&Record{Clocks: r.clocks(l),
			CriticalPaths: paths, Late: late, Signals: signals,
			Instances: n.instances("t", []Instance{{"t", "w.t"},
				{"t.u", "w.u"}})}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestUnmarshalSchema(t *testing.T) {
	for _, s := range []string{`{"schema": 2}`, `{}`, `[`} {
		if _, err := Unmarshal([]byte(s)); err == nil {
			t.Errorf("%s was accepted", s)
		}
	}
}

func analyze(t *testing.T, files ...string) *sema.Result {
	t.Helper()
	in := sema.Input{Config: config.Defaults()}
	for i := 0; i < len(files); i += 2 {
		in.Files = append(in.Files, sema.Source{Path: files[i],
			Text: []byte(files[i+1])})
	}
	r := sema.Analyze(in)
	for _, d := range r.Diagnostics {
		t.Fatalf("%s:%d: %s", d.Path, d.Line, d.Message)
	}
	return r
}

func TestSelect(t *testing.T) {
	// The files are named against the dependency order, the component
	// is in the alternative the default generic does not choose, and
	// the testbench and the unrelated file stay out.
	r := analyze(t,
		"a_top.vhd", `
use work.p.all;
entity Top is
  generic (WIDE : boolean := false);
  port (Clk : in bit; q : out bit);
end entity;
architecture rtl of Top is
  component leaf is port (c : in bit; q : out bit); end component;
begin
  g : if WIDE generate
    u : leaf port map (Clk, q);
  else generate
    signal s : t;
  begin
    s <= Clk; q <= s;
  end generate;
  l : for i in 1 to 2 generate
    signal k : bit;
  begin
    k <= Clk;
  end generate;
end architecture;
`, "b_leaf_rtl.vhd", `
architecture rtl of leaf is begin q <= c; end architecture;
`, "c_leaf.vhd", `
entity leaf is port (c : in bit; q : out bit); end entity;
`, "z_pkg.vhd", `package p is subtype t is bit; end package;
`, "tb.vhd", `entity tb is end entity;
architecture sim of tb is signal c, q : bit; begin
  dut : entity work.top port map (c, q);
end architecture;
`, "other.vhd", `package other is end package;
`)
	d, err := Select(r, "top")
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, f := range d.Files {
		files = append(files, f.Path)
	}
	if got := strings.Join(files, " "); d.Top != "Top" ||
		got != "z_pkg.vhd a_top.vhd c_leaf.vhd b_leaf_rtl.vhd" {
		t.Errorf("top %s, files %s", d.Top, got)
	}
	names := map[string]int{}
	for _, s := range d.Signals {
		names[s.Name] = s.Span.Line
	}
	for name, line := range map[string]int{"Clk": 5, "q": 5, "g_s": 13,
		"l[1]_k": 18, "l[2]_k": 18} {
		if names[name] != line {
			t.Errorf("signal %s: line %d of %v", name, names[name], names)
		}
	}
	if _, err := Select(r, "nope"); err == nil {
		t.Error("an unknown top was accepted")
	}
	// Only tb is not instantiated, and it has no ports.
	if _, err := Select(r, ""); err == nil {
		t.Error("a testbench was taken for the top")
	}
	r = analyze(t, "a.vhd", `entity a is port (x : in bit); end entity;
architecture r of a is begin end architecture;
`, "b.vhd", `entity b is end entity;
architecture r of b is begin end architecture;
`)
	if d, err := Select(r, ""); err != nil || d.Top != "a" {
		t.Errorf("default top %q, %v", d.Top, err)
	}
}

func TestSignalNames(t *testing.T) {
	l := newLocator(&netlist{}, nil, []Signal{{Name: "count"},
		{Name: "u.Count"}, {Name: "count_next"}})
	for name, want := range map[string]string{
		"count": "count", "count[3]": "count",
		"count_SB_DFF_Q_3_D":       "count",
		"count_next_SB_LUT4_O":     "count_next",
		"$glbnet$count$TRELLIS_IO": "count",
		"u.count_X":                "u.Count", "counter": "", "": "",
		"$auto$1": "",
	} {
		if s, _ := l.signal(name); s.Name != want {
			t.Errorf("%q is %q, want %q", name, s.Name, want)
		}
	}
}
