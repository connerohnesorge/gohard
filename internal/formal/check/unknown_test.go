package check_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
)

const unknownTop = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (sel, a, b : in std_logic; k : in std_logic_vector(1 downto 0));
end;
architecture rtl of top is
  signal x, y, z, w, v : std_logic;
begin
  x <= '-';
  y <= '1' when sel = '1' else '-';
  z <= a when sel = '1' else 'X';
  with k select w <= a when "00", b when "01", 'X' when others;
  v <= x and a;
`

// TestUnknownValues: a proof does not choose the value of an X or '-'
// that the design writes, as synthesis does to save gates: it is any 0
// or 1 (docs/semantics.md, Q1).
func TestUnknownValues(t *testing.T) {
	for _, c := range []struct {
		cond string
		want prove.Status
	}{
		{"x = '0'", prove.Refuted},
		{"x = '1'", prove.Refuted},
		{"sel = '1' or y = '0'", prove.Refuted},
		{"sel = '1' or y = '1'", prove.Refuted},
		{"sel = '0' or y = '1'", prove.Proved},
		{"z = a", prove.Refuted},
		{"sel = '0' or z = a", prove.Proved},
		{"k(1) = '0' or w = a", prove.Refuted},
		{"k(1) = '0' or w = b", prove.Refuted},
		{"k /= \"01\" or w = b", prove.Proved},
		{"v = '0'", prove.Refuted},
		{"v = a", prove.Refuted},
		{"a = '1' or v = '0'", prove.Proved},
	} {
		src := unknownTop + "  p : assert " + c.cond + ";\nend;\n"
		r, err := check.Run(sourceOptions(t, src, config.Defaults()))
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Findings) != 1 || r.Findings[0].Status != c.want {
			t.Errorf("%s: %s, want %s", c.cond, r.Summary, c.want)
		}
	}
}

// TestElseAsserts: an assertion in an else that has nothing else in it
// is checked, or said not to be. None is left out.
func TestElseAsserts(t *testing.T) {
	const text = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, a, b : in std_logic; y : out std_logic);
end;
architecture rtl of top is
begin
  process (all) begin
    y <= '0';
    if a = '1' then %s
    else %s "x"%s; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then
      if a = '1' then null; elsif b = '1' then null;
      else %s "x"%s; end if;
    end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then null; else %s "x"%s; end if;
  end process;
end;
`
	for _, then := range []string{"null;", "y <= '1';"} {
		for _, s := range [][2]string{{"assert false report", ""},
			{"report", " severity error"}} {
			src := fmt.Sprintf(text, then, s[0], s[1], s[0], s[1], s[0],
				s[1])
			r, err := check.Run(sourceOptions(t, src, config.Defaults()))
			if err != nil {
				t.Fatal(err)
			}
			if r.Summary != "2 refuted, 1 unknown" {
				t.Errorf("%s\n%s", r.Summary, src)
			}
		}
	}
}

// TestUnlabeledNames: the statements of an entity and of its
// architecture have different names, so no trace or certificate takes
// the place of another.
func TestUnlabeledNames(t *testing.T) {
	src := strings.Replace(unknownTop, "\nend;", "\nbegin\n"+
		"  assert a = '1';\nend;", 1) +
		"  assert b = '1';\n  assert a = '1' or a = '0';\nend;\n"
	r, err := check.Run(sourceOptions(t, src, config.Defaults()))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range r.Findings {
		got = append(got, fmt.Sprintf("%s %s %v", f.Name, f.Status,
			f.Confirmed))
	}
	// _p1 to _p5 are the assignments.
	want := []string{"_p0 refuted true", "_p6 refuted true",
		"_p7 proved false"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

// TestLatchAtEdge: an input may change together with the clock that opens
// a latch. A trace cannot say it, and that is no error of the engines.
func TestLatchAtEdge(t *testing.T) {
	const text = `library ieee;
use ieee.std_logic_1164.all;
entity top is port (clk, sel, d : in std_logic); end;
architecture rtl of top is
  signal l : std_logic;
begin
  process (all) begin
    if clk = '1' and sel = '1' then l <= d; end if;
  end process;
  a : assert always (sel = '1' and d = '1' -> next (l = '1'))
    @rising_edge(clk);
end;
`
	r, err := check.Run(sourceOptions(t, text, config.Defaults()))
	if err != nil {
		t.Fatal(err)
	}
	f := r.Findings[0]
	if f.Diagnostic == nil || f.Diagnostic.Code != diag.FormalRefuted ||
		!strings.Contains(f.Diagnostic.Message, "together with a clock") {
		t.Errorf("%s: %+v", r.Summary, f.Diagnostic)
	}
}

// TestShownUnknowns: a simulation shows a run that needs a value which
// nothing in the design gives. It cannot where such a value is only a
// part of what a signal has, and then that is no contradiction.
func TestShownUnknowns(t *testing.T) {
	const top = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, d : in std_logic; q : out std_logic; pad : inout std_logic);
end;
architecture rtl of top is
  component pin is port (io : inout std_logic); end component;
  component pins is port (io : inout std_logic_vector(1 downto 0));
  end component;
  signal n, r : std_logic;
  signal v : std_logic_vector(3 downto 0);
  signal u, w : unsigned(2 downto 0);
begin
  default clock is rising_edge(clk);
  process (clk) begin
    if rising_edge(clk) then r <= d; q <= r; end if;
  end process;
  %s
  p : assert always (%s);
end;
`
	const pin = "x : pin port map (n);"
	const tri = pin + " n <= r when d = '1' else 'Z';"
	const part = "u(0) <= r; u(1) <= d; w <= u + 1;"
	for _, c := range []struct {
		body, prop string
		shown      bool
	}{
		{"", "d = '1' -> n /= '0'", true},
		{"", "d = '1' -> n /= '1'", true},
		{"", "v /= \"0110\"", true},
		// The design writes the unknown value itself.
		{"n <= 'X';", "n /= '0'", true},
		{"n <= '-';", "d = '1' -> n /= '1'", true},
		{"v <= \"--01\";", "v /= \"0101\"", false},
		{"v <= \"----\";", "v /= \"0101\"", true},
		{pin, "d = '1' -> n /= '0'", true},
		{pin, "d = '1' -> n /= '1'", true},
		{pin, "n = '1' -> next (n = '1')", true},
		{pin, "stable(n)", true},
		{pin + " y : pin port map (n);", "r = '1' -> n /= '0'", true},
		{tri, "(d = '1' and r = '1') -> n /= '0'", true},
		{tri, "(d = '1' and r = '0') -> n /= '1'", true},
		{"x : pin port map (pad);", "d = '1' -> pad /= '0'", true},
		{"x : pins port map (v(2 downto 1));",
			"d = '1' -> v(2 downto 1) /= \"00\"", false},
		{"u(1) <= r;", "u /= \"000\"", false},
		{part, "d = '1' -> w(0) /= '0'", false},
		{part, "d = '1' -> w(0) /= '1'", false},
		{"n <= '-' when d = '1' else '1';", "n /= '0'", false},
	} {
		src := fmt.Sprintf(top, c.body, c.prop)
		r, err := check.Run(sourceOptions(t, src, config.Defaults()))
		if err != nil {
			t.Fatal(err)
		}
		i := slices.IndexFunc(r.Findings,
			func(f check.Finding) bool { return f.Name == "p" })
		if i < 0 {
			t.Fatalf("%s; %s: %s", c.body, c.prop, all(r))
		}
		f := r.Findings[i]
		if f.Status != prove.Refuted || f.Confirmed != c.shown ||
			f.Diagnostic.Code != "formal/refuted" {
			t.Errorf("%s; %s: shown %v, want %v: %s", c.body, c.prop,
				f.Confirmed, c.shown, f.Diagnostic.Message)
		}
	}
}
