package target

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

func analyze(t *testing.T, src string) *sema.Result {
	t.Helper()
	res := sema.Analyze(sema.Input{Config: config.Defaults(),
		Files: []sema.Source{{Path: "top.vhd", Text: []byte(src)}}})
	for _, d := range res.Diagnostics {
		if d.Severity == diag.Error {
			t.Fatalf("top.vhd:%d: %s", d.Line, d.Message)
		}
	}
	return res
}

const libs = "library ieee; use ieee.std_logic_1164.all; " +
	"use ieee.numeric_std.all;\n"

// TestPorts: the names are those yosys with its GHDL plugin gave the
// same ports (testdata/nextpnr has the full runs).
func TestPorts(t *testing.T) {
	res := analyze(t, `library ieee; use ieee.std_logic_1164.all;
package p is
  type rec is record a : std_logic; end record;
  type arr is array (0 to 1) of std_logic_vector(1 downto 0);
  type st is (one, two, three);
end package;
`+libs+`use work.p.all;
entity Top is
  generic (W : positive := 4; H : natural := W / 2);
  port (Clk, b : in std_ulogic;
    Up : in std_logic_vector(0 to 3);
    dn : out unsigned(W - 1 downto H);
    one : out std_logic_vector(5 downto 5);
    \Lo\, \a-b\ : in bit;
    ar : in arr;
    r : in rec;
    e : in st; f : in boolean; i : in integer; n : in integer range 0 to 5;
    s : in integer range -5 to 5;
    u : in std_logic_vector);
end;
`)
	var top *sema.Unit
	for _, u := range res.Units {
		if u.Kind == sema.UnitEntity {
			top = u
		}
	}
	got := Ports(res, top)
	var lines []string
	for i, p := range got.Ports {
		if PortDecl(top, p.Decl).Text != p.Ident {
			t.Errorf("PortDecl(%d) is not %s", i, p.Ident)
		}
		ns := p.Nets()
		s := "?"
		if len(ns) > 0 {
			s = ns[len(ns)-1] + " " + p.Element(len(ns)-1) + " " +
				ns[0] + " " + p.Element(0)
		}
		lines = append(lines, p.Mode+" "+s)
	}
	want := []string{
		"in Clk Clk Clk Clk", "in b b b b",
		"in Up[3] Up(0) Up[0] Up(3)", "out dn[1] dn(3) dn[0] dn(2)",
		"out one one one one", `in Lo \Lo\ Lo \Lo\`,
		`in \a-b\ \a-b\ \a-b\ \a-b\`, "in ar[3] ar ar[0] ar",
		"in r[a] r.a r[a] r.a",
		"in e[1] e e[0] e", "in f f f f", "in i[31] i i[0] i",
		"in n[2] n n[0] n", "in s[3] s s[0] s", "in ?"}
	if got.Name != "Top" || !slices.Equal(lines, want) {
		t.Errorf("%s\ngot\n%s\nwant\n%s", got.Name, strings.Join(lines,
			"\n"), strings.Join(want, "\n"))
	}
	if p := got.Ports[1]; p.Path != "top.vhd" || p.Line != 11 ||
		p.Col != 14 || p.EndCol != 15 {
		t.Errorf("b is at %+v", p)
	}
	if PortDecl(top, 99) != nil {
		t.Error("PortDecl(99)")
	}
}

func TestNotClock(t *testing.T) {
	res := analyze(t, libs+`entity ff is port (c, d : in std_logic;
  q : out std_logic); end;
architecture a of ff is begin
  process (c) begin if rising_edge(c) then q <= d; end if; end process;
end;
`+libs+`entity top is port (clk, old, sub, fwd, mux, w,
  btn, rst, sel, unused : in std_logic; o : out std_logic_vector(6 downto 0));
end;
architecture a of top is signal g, m : std_logic; begin
  g <= fwd;
  u : entity work.ff port map (c => sub, d => btn, q => o(0));
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then o(1) <= '0'; else o(1) <= sel; end if;
    end if;
  end process;
  process (old) begin
    if old = '1' and old'event then o(2) <= btn; end if;
  end process;
  process (all) begin if sel = '1' then m <= mux; else m <= g; end if;
  end process;
  process begin wait until w = '1'; o(3) <= m; end process;
end;
`)
	for _, u := range res.Units {
		if u.Kind != sema.UnitEntity || u.Name != "top" {
			continue
		}
		not := notClock(res, u, Ports(res, u))
		var got []string
		for i, p := range Ports(res, u).Ports {
			if not(i) {
				got = append(got, p.Ident)
			}
		}
		// btn is not listed: it reaches ff, where it could be a clock.
		// o is not listed for the same reason.
		if want := []string{"rst", "sel", "unused"}; !slices.Equal(got, want) {
			t.Errorf("not clocks: %v, want %v", got, want)
		}
		if not(99) {
			t.Error("notClock(99)")
		}
	}
}

func parse(t *testing.T, src string) config.Config {
	t.Helper()
	c, ds := config.Parse(config.FileName, []byte(src))
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	return c
}

func TestCheck(t *testing.T) {
	res := analyze(t, libs+`entity blinky is port (clk : in std_logic;
  led : out std_logic_vector(1 downto 0)); end;
`)
	files := map[string]string{
		"b/ok.pcf":   "set_io clk 35\nset_io led[0] 11\nset_io led[1] 37\n",
		"b/i.pcf":    "set_io clk 35\n",
		"b/bad.pcf":  "set_io clk 35\nset_io led[0] 99\n",
		"b/t.sdc":    "create_clock -period 83.3 [get_ports clk]\n",
		"b/junk.xz":  "junk",
		"b/part.lpf": "",
	}
	l := &Loader{Read: func(p string) ([]byte, error) {
		if s, ok := files[Clean(p)]; ok {
			return []byte(s), nil
		}
		return nil, &fs.PathError{Op: "open", Path: p,
			Err: fs.ErrNotExist}
	}}
	cfg := parse(t, `targets:
  a: {top: blinky, board: icebreaker, constraints: [b/ok.pcf, b/t.sdc]}
  b: {top: work.Blinky, part: iCE40UP5K-SG48, constraints: [./b/bad.pcf]}
  c: {top: nope, part: iCE40UP5K-XX, constraints: [b/none.pcf, x.txt]}
  d: {top: blinky, board: nope}
  e: {top: other.blinky, part: GW1N-LV1QN48C6/I5, chipdb: b/junk.xz}
  f: {top: blinky, part: 5CSEBA6U23I7}
  g: {top: blinky, board: icebreaker, constraints: [b/i.pcf, b/gone.pcf]}
`)
	ts, ds := Check(l, cfg, res)
	var got []string
	for _, d := range ds {
		got = append(got, fmt.Sprintf("%s:%d:%d %s %s", d.Path, d.Line,
			d.Col, d.Code, d.Message))
	}
	want := []string{
		"b/bad.pcf:2:15 constraint/unknown-pin iCE40UP5K-SG48 has no " +
			"user pin 99",
		"gohard.yaml:4:12 constraint/unknown-top target c: the " +
			"project has no entity nope",
		"gohard.yaml:4:24 constraint/unknown-part target c: " +
			"iCE40UP5K-XX: unknown package; choose one of sg48, uwg30",
		"gohard.yaml:4:52 constraint/unreadable cannot read " +
			"b/none.pcf: it does not exist",
		"gohard.yaml:4:64 constraint/unreadable cannot read x.txt: a " +
			"constraint file ends in .cst, .lpf, .pcf, .pdc, .qsf, " +
			".sdc, .xdc",
		"gohard.yaml:5:27 constraint/unknown-part target d: unknown " +
			"board nope; the boards are " + strings.Join(
			parts.BoardNames(), ", "),
		"gohard.yaml:6:12 constraint/unknown-top target e: the " +
			"project has no entity other.blinky",
		"gohard.yaml:6:59 constraint/unreadable cannot read b/junk.xz: " +
			parts.ErrChipDB.Error(),
		// b/gone.pcf may place led, so g reports nothing else.
		"gohard.yaml:8:62 constraint/unreadable cannot read " +
			"b/gone.pcf: it does not exist",
		"top.vhd:3:3 constraint/unconstrained-port led[1] has no pin " +
			"in target b",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"),
			strings.Join(want, "\n"))
	}
	if len(ts) != 7 || ts[0].Board == nil || ts[0].Entity == nil ||
		len(ts[0].Files) != 2 || ts[0].Part.Device != "up5k" ||
		ts[1].Files[0].Path != "b/bad.pcf" {
		t.Errorf("targets: %+v", ts)
	}
	// Without an analysis only syntax, pins and paths are checked.
	if _, ds := Check(l, cfg, nil); len(ds) != 7 {
		t.Errorf("without VHDL: %v", ds)
	}
	if _, _, err := Resolve(config.Target{Part: "iCE40"}); !errors.Is(
		err, parts.ErrDevice) {
		t.Errorf("Resolve: %v", err)
	}
}

// TestInvalidChipDB: a file that is no chip database is decoded once,
// and again only when it changes.
func TestInvalidChipDB(t *testing.T) {
	src := []byte("\xfd7zXZ junk")
	l := &Loader{Read: func(string) ([]byte, error) { return src, nil }}
	c := config.Target{Name: "a", Part: "GW1N-LV1QN48C6/I5",
		ChipDB: config.Folder{Path: "x.xz"}}
	var first error
	for i := range 3 {
		if i == 2 {
			src = []byte("\xfd7zXZ other")
		}
		_, ds := l.Load(c)
		if len(ds) != 1 || ds[0].Code != diag.ConstraintUnreadable {
			t.Fatalf("load %d: %v", i, ds)
		}
		err := l.bad["x.xz"].err
		if i == 0 {
			first = err
			continue
		}
		// The very same error: neither only wraps the other.
		same := errors.Is(err, first) && errors.Is(first, err)
		if same != (i == 1) {
			t.Errorf("load %d decoded: %v", i, !same)
		}
	}
}
