package check_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
)

// TestSettledStarts: a simulation shows a run although a signal has a
// value for a moment, before the logic that drives it runs, with which it
// resets or clocks a register. The trace shows it to a later simulation
// too.
func TestSettledStarts(t *testing.T) {
	const top = `library ieee;
use ieee.std_logic_1164.all;
entity top is port (clk, d : in std_logic; y : out std_logic); end;
architecture rtl of top is
  %s
  signal q : std_logic := '1';
begin
  default clock is rising_edge(clk);
  %s
  y <= q;
  p : assert always (%s);
end;
`
	reset := func(q, c string) string {
		return fmt.Sprintf(" process (all) begin if %s then %s <= '0'; "+
			"elsif rising_edge(clk) then %[2]s <= %[2]s; end if; "+
			"end process;", c, q)
	}
	const sig = "signal r : std_logic := '1'; "
	for _, c := range []struct{ name, decl, body, prop string }{
		{"declared", sig, "r <= '0';" + reset("q", "r = '1'"), "q = '0'"},
		{"boolean", "signal r : boolean;",
			"r <= true;" + reset("q", "not r"), "q = '0'"},
		{"bit", "signal r : bit;", "r <= '1';" + reset("q", "r = '0'"),
			"q = '0'"},
		{"U", "signal r : std_logic;",
			"r <= '1';" + reset("q", "r /= '1'"), "q = '0'"},
		{"input", sig, "r <= d and not d;" + reset("q", "r = '1'"),
			"q = '0'"},
		{"register", sig + "signal k : std_logic := '0';",
			"r <= k; process (clk) begin if rising_edge(clk) then " +
				"k <= k; end if; end process;" + reset("q", "r = '1'"),
			"k = '1' or q = '0'"},
		// The second reset is right only once the first one is.
		{"two", sig + "signal k, s : std_logic := '1';",
			"r <= '0'; s <= not k;" + reset("k", "r = '1'") +
				reset("q", "s = '1'"), "k = '0' or q = '0'"},
		{"record", "type t is record a, b : std_logic; end record; " +
			"signal c : t := ('1', '1');",
			"c.a <= '0'; c.b <= d;" + reset("q", "c.a = '1'"),
			"q = '0'"},
		{"half a register", "signal n : std_logic_vector(1 downto 0) " +
			":= \"11\";",
			"n(0) <= '0';" + reset("n(1)", "n(0) = '1'") +
				reset("q", "n(0) = '1'"), "q = '0' or n(1) = '0'"},
		{"clock", "signal ck : std_logic := '0';",
			"ck <= '1'; process (ck) begin if rising_edge(ck) then " +
				"q <= '0'; end if; end process;", "q = '0'"},
		{"latch", sig, "r <= '0'; process (all) begin if r = '1' then " +
			"q <= '0'; end if; end process;", "q = '0'"},
	} {
		for _, first := range []string{"free", "declared"} {
			t.Run(c.name+" "+first, func(t *testing.T) {
				cfg := config.Defaults()
				cfg.Formal.InitialValues = first
				o := sourceOptions(t, fmt.Sprintf(top, c.decl, c.body,
					c.prop), cfg)
				r, err := check.Run(o)
				if err != nil {
					t.Fatal(err)
				}
				i := slices.IndexFunc(r.Findings,
					func(f check.Finding) bool { return f.Name == "p" })
				if i < 0 || r.Findings[i].Status != prove.Refuted {
					t.Fatal(all(r))
				}
				f := r.Findings[i]
				if first == "free" && strings.Contains(
					f.Diagnostic.Message, "cannot set the value of n$part") {
					return // no trace has a part of a signal
				}
				repeat(t, o, f)
			})
		}
	}
}

// TestFlickers: the reset of q is active for a moment in a simulation if d
// falls, as b follows it. The model has no such moment, and says so.
func TestFlickers(t *testing.T) {
	const src = `library ieee;
use ieee.std_logic_1164.all;
entity top is port (clk, d : in std_logic; y : out std_logic); end;
architecture rtl of top is
  signal b, q : std_logic;
begin
  default clock is rising_edge(clk);
  b <= d;
  process (all) begin
    if b = '1' and d = '0' then q <= '1';
    elsif rising_edge(clk) then q <= q; end if;
  end process;
  y <= q;
  p : assert always d = '1' -> next (d = '1' or q = '1');
end;
`
	r, err := check.Run(sourceOptions(t, src, config.Defaults()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range r.Findings {
		if f.Name == "p" && f.Status == prove.Refuted && !f.Confirmed &&
			strings.Contains(f.Diagnostic.Message, "the reset of q may "+
				"be active for a moment") {
			return
		}
	}
	t.Error(all(r))
}
