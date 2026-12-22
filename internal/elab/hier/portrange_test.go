package hier

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

const rangePkg = `
package p is
  subtype small is integer range 0 to 7;
  type colour is (red, green, blue);
  subtype warm is colour range red to green;
  type vec is array (natural range <>) of integer range 0 to 15;
  type pair is record a : integer range 0 to 15; b : small; end record;
  function twice (x : integer) return integer;
  function crop (x : integer) return small;
end;
package body p is
  function twice (x : integer) return integer is
  begin return 2 * x; end;
  function crop (x : integer) return small is
  begin return x mod 8; end;
end;
`

// TestPortRange: the rule of LRM 14.3.5 for a signal of subtype act on a
// port of mode and subtype form, associated as assoc. want is the start
// of the message, "" if the association is legal. GHDL 6.1.0 has the
// same verdict on every case except the one with inertial, which it
// does not parse; NVC 1.23.1 elaborates all of them.
func TestPortRange(t *testing.T) {
	const wide, small = "integer range 0 to 15", "integer range 0 to 7"
	for _, c := range []struct {
		mode, form, act, assoc, want string
	}{
		{"in", small, wide, "p => n", "the range 0 to 15 of n is not " +
			"within the range 0 to 7 of port p"},
		{"in", wide, small, "p => n", ""},
		{"in", small, "integer range 7 downto 0", "p => n", ""},
		{"in", small, "integer range 3 to 2", "p => n", ""},
		{"in", "integer", "natural", "p => n", ""},
		{"in", "natural", "integer", "p => n", "the range -2147483648 to"},
		{"out", small, wide, "p => n", ""},
		{"out", wide, small, "p => n", "the range 0 to 15 of port p is " +
			"not within the range 0 to 7 of its actual n"},
		{"buffer", wide, small, "p => n", "the range 0 to 15 of port p"},
		{"buffer", small, wide, "p => n", ""},
		{"inout", small, small, "p => n", ""},
		{"inout", small, wide, "p => n", "the range 0 to 15 of n"},
		{"inout", wide, small, "p => n", "the range 0 to 15 of port p"},
		{"in", "warm", "colour", "p => n", "the range red to blue of n " +
			"is not within the range red to green of port p"},
		{"in", "colour", "warm", "p => n", ""},
		{"in", "real range 0.0 to 1.0", "real", "p => n", "the range "},
		{"in", "delay_length", "time", "p => n", "the range "},
		// Elements of the actual, and of the formal.
		{"in", small, wide, "p => n'delayed", "the range 0 to 15 of " +
			"n'delayed is not within the range 0 to 7 of port p"},
		{"in", small, small, "p => n'delayed(1 ns)", ""},
		{"in", small, "vec(0 to 3)", "p => n(2)", "the range 0 to 15 of " +
			"n(2) is not within the range 0 to 7 of port p"},
		{"in", small, "pair", "p => n.a", "the range 0 to 15 of n.a"},
		{"in", small, "pair", "p => n.b", ""},
		{"in", "pair", wide, "p.a => n, p.b => n", "the range 0 to 15 " +
			"of n is not within the range 0 to 7 of port p.b"},
		{"in", "vec(0 to 1)", "integer", "p(0) => n, p(1) => n",
			"the range -2147483648 to 2147483647 of n is not within " +
				"the range 0 to 15 of port p(0)"},
		// Conversions: the subtype after the conversion counts.
		{"in", small, wide, "p => small(n)", ""},
		{"in", small, wide, "p => crop(n)", ""},
		{"in", small, small, "p => twice(n)", "the range -2147483648 " +
			"to 2147483647 of twice(n)"},
		{"out", wide, small, "small(p) => n", ""},
		{"out", small, small, "integer(p) => n", "the range -2147483648 " +
			"to 2147483647 of port p"},
		// Expressions and values are assigned, which checks the value.
		{"in", small, wide, "p => n + 1", ""},
		{"in", small, wide, "p => inertial n", ""},
		{"in", small, wide, "p => 3", ""},
		{"in", small, wide, "p => open", ""},
	} {
		def := ""
		if strings.HasSuffix(c.assoc, "open") {
			def = " := 1"
		}
		src := rangePkg + fmt.Sprintf(`
use work.p.all;
entity e is port (p : %s %s%s); end;
architecture a of e is begin end;
use work.p.all;
entity t is end;
architecture a of t is signal n : %s;
begin u : entity work.e port map (%s); end;
`, c.mode, c.form, def, c.act, c.assoc)
		name := c.mode + " " + c.form + " <- " + c.act + ": " + c.assoc
		var got []string
		for _, d := range Build(analyze(t, map[string]string{
			"a.vhd": src}), Options{}).Diagnostics {
			if d.Code == diag.SemaMultipleSources {
				continue
			}
			got = append(got, d.Message)
			if d.Code != diag.SemaStaticError || d.Line == 0 ||
				!strings.HasSuffix(d.Message, " in t.u") {
				t.Errorf("%s: %+v", name, d)
			}
		}
		if c.want == "" && len(got) > 0 || c.want != "" &&
			(len(got) == 0 || !strings.HasPrefix(got[0], c.want)) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestPortRangeComponent: the ports of a component are checked against
// the signal, and those of the entity that the default binding gives
// them against it too, once for each instance.
func TestPortRangeComponent(t *testing.T) {
	const src = `
entity e is generic (m : natural); port (p : in integer range 0 to m); end;
architecture a of e is begin end;
entity t is end;
architecture a of t is
  signal n : integer range 0 to 15;
  component e is
    generic (m : natural); port (p : in integer range 0 to %s);
  end component;
begin
  g : for i in 7 to 8 generate
    u : e generic map (m => 2 * i) port map (p => n);
  end generate;
end;
`
	for max, want := range map[string]int{"15": 1, "9": 2, "m": 1} {
		var got []string
		for _, d := range Build(analyze(t, map[string]string{
			"a.vhd": fmt.Sprintf(src, max)}), Options{}).Diagnostics {
			got = append(got, d.Message)
		}
		if len(got) != want || !strings.Contains(strings.Join(got, "\n"),
			" in t.g(7).u") {
			t.Errorf("0 to %s: %q, want %d", max, got, want)
		}
	}
}

// TestPortRangeLenient: every standard has the rule, and lenient
// analysis makes it a warning.
func TestPortRangeLenient(t *testing.T) {
	const src = `
entity e is port (p : in integer range 0 to 7); end;
architecture a of e is begin end;
entity t is end;
architecture a of t is signal n : integer range 0 to 15;
begin u : entity work.e port map (p => n); end;
`
	for _, std := range []string{"1993", "2002", "2008", "2019"} {
		for _, lenient := range []bool{false, true} {
			cfg := config.Defaults()
			cfg.Standard, cfg.Lenient = std, lenient
			ds := Build(sema.Analyze(sema.Input{Config: cfg,
				Files: []sema.Source{{Path: "a.vhd",
					Text: []byte(src)}}}), Options{}).Diagnostics
			code, sev := diag.SemaStaticError, diag.Error
			if lenient {
				code, sev = diag.SemaRelaxed, diag.Warning
			}
			if len(ds) != 1 || ds[0].Code != code ||
				ds[0].Severity != sev {
				t.Errorf("%s, lenient %v: %v", std, lenient, ds)
			}
		}
	}
}
