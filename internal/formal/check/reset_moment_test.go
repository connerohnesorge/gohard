package check_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
)

// TestResetFields: a reset in a record is one by the name of its field. The
// name of the port says nothing about the fields.
func TestResetFields(t *testing.T) {
	const pkg = "library ieee; use ieee.std_logic_1164.all;\n" +
		"package pk is type in_t is record rst, start : std_logic; " +
		"v, rst_v : std_logic_vector(2 downto 1); end record; " +
		"type arr_t is array (0 to 1) of in_t; type out_t is record " +
		"i : in_t; clear : std_logic; end record; end package;\n" +
		"library ieee; use ieee.std_logic_1164.all; use work.pk.all;\n"
	for _, c := range []struct{ port, typ, by, resets string }{
		{"i", "in_t", "rst", "i.rst active first"},
		{"i", "in_t", "start", "none found; not i.start, as the name " +
			"does not say reset"},
		{"rst_ctl", "in_t", "start", "none found; not rst_ctl.start, as " +
			"the name does not say reset"},
		{"rst_ctl", "in_t", "rst", "rst_ctl.rst active first"},
		{"rst", "in_t", "v(1)", "none found; not rst.v(1), as the name " +
			"does not say reset"},
		{"i", "in_t", "rst_v(2)", "i.rst_v(2) active first"},
		{"rst", "arr_t", "(1).start", "none found; not rst(1).start, as " +
			"the name does not say reset"},
		{"i", "arr_t", "(1).rst", "i(1).rst active first"},
		{"rst", "out_t", "clear", "none found; not rst.clear, as the " +
			"name does not say reset"},
		{"i", "out_t", "i.rst", "i.i.rst active first"},
	} {
		by := c.port + "." + c.by
		if strings.HasPrefix(c.by, "(") {
			by = c.port + c.by
		}
		r, err := check.Run(sourceOptions(t, pkg+
			"entity top is port (clk : in std_logic; "+c.port+" : in "+
			c.typ+"; y : out std_logic); end;\n"+
			"architecture rtl of top is signal n : "+
			"std_logic_vector(1 downto 0); "+
			"default clock is rising_edge(clk); begin\n"+
			"process (clk) begin if rising_edge(clk) then if "+by+
			" = '1' then n <= \"01\"; else n <= not n(0) & not n(1); "+
			"end if; end if; end process; y <= n(0);\n"+
			"p : assert always n = \"01\"; end;", config.Defaults()))
		if err != nil {
			t.Fatal(err)
		}
		want := prove.Refuted
		if strings.HasSuffix(c.resets, "active first") {
			want = prove.Proved
		}
		if s := r.Findings[0].Status; r.Resets != c.resets || s != want {
			t.Errorf("%s: %s, %q, want %q", by, s, r.Resets, c.resets)
		}
	}
}

// TestResetByTwoWays: a register that reads its own reset more than once
// may see it as active one way and as released another way at the edge at
// which it is released. GHDL, NVC and the simulator show "a signal".
func TestResetByTwoWays(t *testing.T) {
	for _, c := range []struct {
		name, body, load string
		want             prove.Status
	}{
		{"a signal", "t <= not rst;", "q <= t xor not rst;",
			prove.Unknown},
		{"a signal that is the same", "t <= rst;", "q <= t xor rst;",
			prove.Unknown},
		{"a part of a vector", "v <= rst & a;",
			"if v(1) /= rst then q <= '1'; end if;", prove.Unknown},
		{"an enable", "t <= rst;",
			"if rst = '0' then if t = '1' then q <= '1'; end if; end if;",
			prove.Unknown},
		{"a longer way", "t <= rst; u <= t;", "q <= t xor u;",
			prove.Unknown},
		{"a pulse", "t <= rst; u <= t xor rst;", "q <= u;", prove.Unknown},
		{"ways that take the same time", "t <= rst; u <= not rst;",
			"q <= t xnor u;", prove.Proved},
		{"one way", "t <= rst;", "if t = '1' then q <= '0'; end if;",
			prove.Proved},
		{"within the process", "",
			"if rst = '1' then q <= rst and not rst; end if;",
			prove.Proved},
	} {
		r, err := check.Run(sourceOptions(t, "library ieee; "+
			"use ieee.std_logic_1164.all;\nentity top is port ("+
			"clk, rst, a : in std_logic; y : out std_logic); end;\n"+
			"architecture rtl of top is signal q, t, u : std_logic; "+
			"signal v : std_logic_vector(1 downto 0); "+
			"default clock is rising_edge(clk); begin\n"+c.body+
			"process (all) begin if rst = '1' then q <= '0'; elsif "+
			"rising_edge(clk) then "+c.load+" end if; end process; "+
			"y <= q;\np : assert always q = '0'; end;", config.Defaults()))
		if err != nil {
			t.Fatal(err)
		}
		p := r.Findings[0].Property
		if p.Status != c.want || p.Status == prove.Unknown &&
			!strings.Contains(p.Reason, "rst does not change at the very") {
			t.Errorf("%s: %s %q", c.name, p.Status, p.Reason)
		}
	}
}

// TestDeclaredForAMoment: a signal that logic drives has its declared
// value in a simulation until the logic has run. If that resets a
// register nothing is proved that needs the register's own declared value.
func TestDeclaredForAMoment(t *testing.T) {
	for _, c := range []struct {
		name, body, reset string
		want              prove.Status
	}{
		{"a reset that is always active", "process (all) begin if rst = " +
			"'1' or rst = '0' then r <= '0'; elsif rising_edge(clk) then " +
			"r <= a; end if; end process;", "r = '1'", prove.Unknown},
		{"a constant", "r <= '0';", "r = '1'", prove.Unknown},
		{"through a signal", "r <= '0'; s <= r;", "s = '1'",
			prove.Unknown},
		{"through logic", "r <= '0';", "r = '1' and a = '1'",
			prove.Unknown},
		{"for a moment of that", "r <= '0'; s <= r;",
			"s = '1' and r = '0'", prove.Unknown},
		{"at the other level", "r <= '1';", "r = '0'", prove.Proved},
		{"no declared value", "s <= '0';", "s = '1'", prove.Proved},
	} {
		cfg := config.Defaults()
		cfg.Formal.InitialValues = "declared"
		r, err := check.Run(sourceOptions(t, "library ieee; "+
			"use ieee.std_logic_1164.all;\nentity top is port ("+
			"clk, rst, a : in std_logic; y : out std_logic); end;\n"+
			"architecture rtl of top is signal q, r, l : std_logic := '1'; "+
			"signal s : std_logic; default clock is rising_edge(clk); "+
			"begin\n"+c.body+" process (all) begin if "+c.reset+
			" then q <= '0'; elsif rising_edge(clk) then q <= q; end if; "+
			"end process;\nprocess (all) begin if "+c.reset+
			" then l <= '0'; end if; end process; y <= q xor l;\n"+
			"p : assert always q = '1'; pl : assert always l = '1'; end;",
			cfg))
		if err != nil {
			t.Fatal(err)
		}
		for i, f := range r.Findings {
			p := f.Property
			if p.Status != c.want || p.Status == prove.Unknown &&
				!strings.Contains(p.Reason, " change q or l at time 0") {
				t.Errorf("%s, %d: %s %q", c.name, i, p.Status, p.Reason)
			}
		}
	}
}

// TestEdgeAtTimeZero: a clock whose logic is not at its declared level has
// an edge at time 0 in a simulation. Nothing is proved that needs the
// declared values of what it clocks, and all else is.
func TestEdgeAtTimeZero(t *testing.T) {
	const load = "process (ck) begin if rising_edge(ck) then " +
		"q <= '0'; m(0) <= '0'; end if; end process; "
	for _, c := range []struct {
		name, body, cond string
		want             prove.Status
	}{
		{"a constant", "ck <= '1'; " + load, "q = '1'", prove.Unknown},
		{"a register", "ck <= not d; " + load, "q = '1'", prove.Unknown},
		{"through a signal", "c2 <= not d; ck <= c2; " + load, "q = '1'",
			prove.Unknown},
		{"a memory", "ck <= not d; process (ck) begin if rising_edge(ck)" +
			" then w(to_integer(i)) <= '0'; end if; end process;",
			"w(to_integer(i)) = '1'", prove.Unknown},
		{"another clock from there", "ck <= not d; process (ck) begin " +
			"if rising_edge(ck) then e <= '1'; end if; end process; " +
			"process (e) begin if rising_edge(e) then q <= '0'; " +
			"end if; end process;", "q = '1'", prove.Unknown},
		{"what no edge changes", "ck <= not d; process (ck) begin " +
			"if rising_edge(ck) then q <= q; end if; end process;",
			"q = '1' or q = '0'", prove.Proved},
		{"another register", "ck <= not d; " + load, "d = '0'",
			prove.Proved},
		{"at its level", "ck <= d; " + load, "q = '1'", prove.Proved},
		{"a gate that is closed", "ck <= clk and d; " + load, "q = '1'",
			prove.Proved},
		{"the other edge", "ck <= not d; process (ck) begin " +
			"if falling_edge(ck) then q <= '0'; end if; end process;",
			"q = '1'", prove.Proved},
		// A run in which clk falls first has the edge.
		{"an inverse", "ck <= not clk; " + load, "q = '1'",
			prove.Refuted},
	} {
		cfg := config.Defaults()
		cfg.Formal.InitialValues = "declared"
		r, err := check.Run(sourceOptions(t, "library ieee; "+
			"use ieee.std_logic_1164.all; use ieee.numeric_std.all;\n"+
			"entity top is port ("+
			"clk, a : in std_logic; i : in unsigned(4 downto 0)); end;\n"+
			"architecture rtl of top is signal q : std_logic := '1'; "+
			"signal d, e, ck, c2 : std_logic := '0'; "+
			"signal m : std_logic_vector(1 downto 0) := \"11\"; "+
			"type ram is array (0 to 31) of std_logic; "+
			"signal w : ram := (others => '1');\nbegin\n"+
			"process (clk) begin if rising_edge(clk) then d <= d; end if; "+
			"end process;\n"+c.body+
			"\np : assert "+c.cond+"; end;", cfg))
		if err != nil {
			t.Fatal(err)
		}
		p := r.Findings[0].Property
		if p.Status != c.want || p.Status == prove.Unknown &&
			!strings.Contains(p.Reason, " at time 0") {
			t.Errorf("%s: %s %q", c.name, p.Status, p.Reason)
		}
	}
}
