package target

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

const tally = "../../testdata/fpga/tally"

// tallyExceptions are the cases of tally/golden/constraints.txt where
// Check and nextpnr differ on purpose.
var tallyExceptions = map[string]string{
	// nextpnr passes the value on, and the packer then fails or
	// writes a wrong pad.
	"cases/bad-iotype.lpf": "stricter",
	"cases/bad-iotype.cst": "stricter",
	// GoHard ships no Gowin pin table (#83); chipdb finds it.
	"cases/unknown-pin.cst": "looser",
}

// TestTallyConstraints holds Check to what nextpnr said about the
// constraint files of testdata/fpga/tally (#88): an error exactly where
// nextpnr refuses the file or crashes.
func TestTallyConstraints(t *testing.T) {
	in := sema.Input{Config: config.Defaults()}
	for _, f := range []string{"tally_pkg.vhd", "tally_lane.vhd",
		"tally.vhd"} {
		text, err := os.ReadFile(filepath.Join(tally, f))
		if err != nil {
			t.Fatal(err)
		}
		in.Files = append(in.Files, sema.Source{Path: f, Text: text})
	}
	res := sema.Analyze(in)
	golden, err := os.ReadFile(filepath.Join(tally,
		"golden/constraints.txt"))
	if err != nil {
		t.Fatal(err)
	}
	header := regexp.MustCompile(
		`^file (\S+) \S+\ntool \S+ \S+\npart (\S+)\n(\w+)`)
	l := &Loader{Read: func(p string) ([]byte, error) {
		return os.ReadFile(filepath.Join(tally, p))
	}}
	n, used := 0, 0
	for _, c := range strings.Split(strings.TrimSpace(string(golden)),
		"\n\n") {
		m := header.FindStringSubmatch(c)
		if m == nil {
			t.Fatalf("no verdict in %q", c)
		}
		n++
		file, part, verdict := m[1], m[2], m[3]
		_, ds := Check(l, config.Config{Targets: []config.Target{{
			Name: "t", Top: "tally", Part: part, Family: "GW1N-9C",
			Constraints: []config.Folder{{Path: file}},
		}}}, res)
		refused := false
		for _, d := range ds {
			refused = refused || d.Severity == diag.Error
		}
		why := tallyExceptions[file]
		if why != "" {
			used++
		}
		want := verdict != "accept"
		if why == "stricter" && !want || why == "looser" && want {
			want = !want
		} else if why != "" {
			t.Errorf("%s: the exception is wrong", file)
		}
		if refused != want {
			t.Errorf("%s: nextpnr: %s\nGoHard: %v", file, c, ds)
		}
	}
	if n < 50 || used != len(tallyExceptions) {
		t.Errorf("%d cases, %d exceptions", n, used)
	}
}

// TestRecordPorts: the names Yosys gave the ports of
// testdata/fpga/ports are in golden/ports.txt, which tools/oracle
// compares; here are the VHDL names and a lookup.
func TestRecordPorts(t *testing.T) {
	res := analyze(t, libs+`package p is
  type in_t is record lo : bit_vector(1 downto 0); hi : bit; end record;
  type out_t is record Deep : in_t; n : integer range 0 to 9; end record;
  type ext_t is record \a b\ : bit; end record;
end package;
use work.p.all;
entity top is
  generic (W : positive := 2; B : boolean := false; C : string := "x");
  port (Rec : in out_t; clk : in bit; e : in ext_t;
    v : in bit_vector(W downto 1); s : in bit_vector(C'range));
end;
`)
	var u *sema.Unit
	for _, x := range res.Units {
		if x.Kind == sema.UnitEntity {
			u = x
		}
	}
	for _, c := range []struct{ generics, want string }{
		{"", "Rec[Deep][lo]=Rec.Deep.lo(1)@0 Rec[Deep][hi]=Rec.Deep.hi@0 " +
			"Rec[n]=Rec.n@0 clk=clk@1 e=? v=v(2)@3 s=s@4"},
		{"w=5 b=TRUE", "Rec[Deep][lo]=Rec.Deep.lo(1)@0 " +
			"Rec[Deep][hi]=Rec.Deep.hi@0 Rec[n]=Rec.n@0 clk=clk@1 e=? " +
			"v=v(5)@3 s=s@4"},
		{"W=x C=abc", "Rec[Deep][lo]=Rec.Deep.lo(1)@0 " +
			"Rec[Deep][hi]=Rec.Deep.hi@0 Rec[n]=Rec.n@0 clk=clk@1 e=? " +
			"v=? s=?"},
	} {
		var got []string
		for _, p := range Ports(res, u,
			strings.Fields(c.generics)...).Ports {
			s := p.Name() + "=?"
			if p.Shape != constraint.Unknown {
				s = p.Name() + "=" + p.Element(max(p.Width-1, 0)) +
					"@" + string(rune('0'+p.Decl))
			}
			got = append(got, s)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%q\ngot  %s\nwant %s", c.generics, g, c.want)
		}
	}
	top := Ports(res, u)
	for name, want := range map[string]constraint.Status{
		"Rec[Deep][lo][1]": constraint.Found,
		"Rec[Deep][lo][2]": constraint.BadIndex,
		"Rec[Deep][lo]":    constraint.Whole,
		"Rec[deep][hi]":    constraint.WrongCase,
		"Rec[Deep][hi]":    constraint.Found,
		"Rec":              constraint.NoPort,
	} {
		if m := top.Lookup(name); m.Status != want {
			t.Errorf("%s: %+v", name, m)
		}
	}
	if s := top.Suggest("Rec[Dep][hi]"); s != "Rec[Deep][hi]" {
		t.Errorf("Suggest: %s", s)
	}
	// Quartus and Vivado have their own names for elements.
	if m := top.For(constraint.XDC, 0).Lookup("Rec.Deep.hi"); m.Status !=
		constraint.Unchecked {
		t.Errorf("XDC: %+v", m)
	}
}
