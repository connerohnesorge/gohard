package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// The counter goes from 0 to 5 and stays there. %s are the ports that
// clear it and the condition.
const counting = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, a, %s : in std_logic; q : out unsigned(2 downto 0));
end;
architecture rtl of top is
  signal n : unsigned(2 downto 0);
  default clock is rising_edge(clk);
begin
  q <= n;
  process (clk) begin
    if rising_edge(clk) then
      if %s then n <= "000";
      elsif n /= 5 then n <= n + 1; end if;
    end if;
  end process;
`

// counter returns a check of the counter that also covers the left
// sides.
func counter(t *testing.T, reset, ports, clears, body string,
) check.Options {
	t.Helper()
	cfg := config.Defaults()
	cfg.Formal.Reset = reset
	text := []byte(fmt.Sprintf(counting, ports, clears) + body + "end;\n")
	o := lower(t, sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "top.vhd", Text: text}}}, "top",
		map[string][]byte{"top.vhd": text})
	o.D, _ = synth.Elaborate(o.Sim.Result, synth.Options{Top: "top",
		Properties: true, Antecedents: true})
	return o
}

// TestVacuous: an implication that is proved since nothing meets its
// left side is reported, once, and no other property is.
func TestVacuous(t *testing.T) {
	for _, c := range []struct {
		body    string
		status  prove.Status
		vacuous bool
	}{
		{"always (n = 6 -> a = '1')", prove.Proved, true},
		{"always (n = 5 -> next (n /= 4))", prove.Proved, false},
		{"always (n = 5 -> a = '1')", prove.Refuted, false},
		{"always {n = 1; n = 3} |-> a = '1'", prove.Proved, true},
		{"always {n = 1; n = 3} |=> {a = '1'; a = '0'}", prove.Proved,
			true},
		{"always {n = 1; n = 2} |=> {n = 3 or n = 0}", prove.Proved, false},
		{"always (n = 6 -> eventually! (a = '1'))", prove.Proved, true},
		// The reset has just cleared it, and only the first cycle counts.
		{"(n = 3 -> a = '1')", prove.Proved, true},
		{"(n = 0 -> next (n <= 1))", prove.Proved, false},
		{"(always (n = 7 -> a = '1')) abort rst", prove.Proved, true},
		{"(always (n = 5 -> next (n = 5))) abort rst", prove.Proved, false},
		{"always n <= 5", prove.Proved, false},
		{"never {n = 6}", prove.Proved, false},
	} {
		o := counter(t, "first", "rst", "rst = '1'",
			"  p : assert "+c.body+";\n")
		r, err := check.Run(o)
		if err != nil {
			t.Fatal(c.body, err)
		}
		if len(r.Findings) != 1 {
			t.Fatalf("%s: %d findings", c.body, len(r.Findings))
		}
		f := r.Findings[0]
		if f.Status != c.status || f.Vacuous != c.vacuous {
			t.Errorf("%s: %s %s, vacuous %v", c.body, f.Status, f.Reason,
				f.Vacuous)
		}
		said := f.Diagnostic != nil &&
			f.Diagnostic.Code == diag.FormalVacuous
		if said != c.vacuous {
			t.Errorf("%s: %v", c.body, f.Diagnostic)
		}
		if want := "1 " + c.status.String(); r.Summary != want {
			t.Errorf("%s: %q", c.body, r.Summary)
		}
	}
}

// TestVacuousAssume: what no run does since an assumption forbids it is
// no less vacuous.
func TestVacuousAssume(t *testing.T) {
	o := counter(t, "first", "rst", "rst = '1'",
		"  m : assume always a = '0';\n"+
			"  p : assert always (a = '1' -> n = 6);\n")
	r, err := check.Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Findings[0].Vacuous {
		t.Error(r.Findings[0].Status)
	}
}

// TestResets: the report says which inputs are taken for resets. An
// input that clears a register at the clock edge looks like one. If its
// name does not say so it is none: what would be proved of the counter
// is not true of one that starts at 7.
func TestResets(t *testing.T) {
	for _, c := range []struct {
		reset, ports, clear, want string
		status                    prove.Status
	}{
		{"first", "rst", "rst = '1'", "rst active first", prove.Proved},
		{"first", "rst_n", "rst_n = '0'", "rst_n (low) active first",
			prove.Proved},
		{"first", "clear", "clear = '1'", "none found; not clear, as " +
			"the name does not say reset", prove.Refuted},
		{"once", "rst", "rst = '1'",
			"rst active first and never again (formal.reset)", prove.Proved},
		// A word that ends in rst.
		{"first", "burst", "burst = '1'", "none found; not burst, as " +
			"the name does not say reset", prove.Refuted},
		{"free", "clear", "clear = '1'", "none (formal.reset)",
			prove.Refuted},
		// Logic is in front of it.
		{"first", "rst, en", "rst = '1' and en = '1'", "none found",
			prove.Refuted},
	} {
		o := counter(t, c.reset, c.ports, c.clear,
			"  p : assert always n <= 5;\n")
		r, err := check.Run(o)
		if err != nil {
			t.Fatal(err)
		}
		if r.Resets != c.want {
			t.Errorf("%s: %q, want %q", c.clear, r.Resets, c.want)
		}
		if s := r.Findings[0].Status; s != c.status {
			t.Errorf("%s %s: %s", c.reset, c.clear, s)
		}
	}
	// Nor does "once" keep a clear away: the counter is cleared while it
	// runs.
	o := counter(t, "once", "clear", "clear = '1'",
		"  p : assert always (n = 5 -> next (n = 5));\n")
	r, err := check.Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Findings[0].Status != prove.Refuted {
		t.Errorf("%s: %q", r.Findings[0].Status, r.Resets)
	}
}

// TestUndecidedLeftSide: whether the counter ever gets that far is not
// decided with the budget. The proof stands, but the report says so.
func TestUndecidedLeftSide(t *testing.T) {
	o := counter(t, "first", "rst", "rst = '1'", `
  far : block
    signal m : unsigned(31 downto 0);
  begin
    process (clk) begin
      if rising_edge(clk) then
        if rst = '1' then m <= x"00000000"; else m <= m + 1; end if;
      end if;
    end process;
    p : assert always (m = x"fffffff0" -> m /= 3);
  end block;
  p2 : assert always (n = 5 -> next (n /= 4));
`)
	o.Budget, o.Depth = 100_000, 4
	r, err := check.Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Findings[0].Status != prove.Proved ||
		!strings.Contains(r.Undecided, "left side of far.p, which") {
		t.Errorf("%s %q", r.Findings[0].Status, r.Undecided)
	}
}

// TestResetRules: the shapes in which TestResetJudge found an input that
// was taken for a reset and is none, or for longer than it has to be.
func TestResetRules(t *testing.T) {
	const edge = " process (clk) begin if rising_edge(clk) then "
	const end = " end if; end process; "
	for _, c := range []struct{ name, body, resets string }{
		{"plain", edge + "if rst = '1' then q <= '0'; else q <= a; end if;" +
			end, "rst active first"},
		{"a constant at the other level, by cases", edge +
			"if rst = '1' then q <= '0'; else q <= a; end if; " +
			"if b = '0' then r <= '1'; elsif b = '1' xor rst = '1' then " +
			"r <= '1'; else r <= '0'; end if;" + end, "none found"},
		{"by loading or keeping it", edge +
			"if rst = '1' then q <= '0'; else q <= a; end if; " +
			"if r = '1' and rst = '0' then r <= '0'; end if;" + end,
			"none found"},
		{"by a latch", edge +
			"if rst = '0' then q <= '0'; else q <= a; end if;" + end +
			"process (all) begin if rst = '1' then r <= '1'; end if; " +
			"end process; ", "none found"},
		{"by a register that follows", edge + "s <= rst; " +
			"if rst = '1' then q <= '0'; else q <= a; end if; " +
			"if s = '0' then r <= '0'; else r <= b; end if;" + end,
			"none found"},
		{"both constants are the same", edge +
			"if rst = '1' then q <= '1'; elsif q = '0' then q <= '1'; " +
			"end if;" + end, "none found"},
		{"gated", edge + "if a = '1' then if rst = '1' then n <= \"01\"; " +
			"else n <= b & a; end if; end if;" + end, "rst active first"},
		{"gated by itself", edge + "if rst = '0' then if rst = '1' then " +
			"q <= '0'; else q <= b; end if; end if;" + end, "none found"},
		{"gated at both levels", edge +
			"if a = '1' then if rst = '1' then n <= \"01\"; " +
			"else n <= b & q; end if; end if; if b = '1' then if rst = '0' then " +
			"r <= '0'; else r <= a; end if; end if;" + end, "none found"},
		{"data through a register", edge + "s <= a;" + end +
			"process (all) begin if s = '1' then q <= '0'; elsif " +
			"rising_edge(clk) then q <= b; end if; end process; ",
			"none found; not a, as the name does not say reset"},
		{"a reset through a register", edge + "s <= rst;" + end +
			"process (all) begin if s = '1' then q <= '0'; elsif " +
			"rising_edge(clk) then q <= b; end if; end process; ",
			"rst active first"},
		{"a load", "process (all) begin if a = '1' then q <= b; elsif " +
			"rising_edge(clk) then q <= not q;" + end,
			"none found; not a, as the name does not say reset"},
		{"a load that is called a reset", "process (all) begin " +
			"if rst = '1' then q <= b; elsif " +
			"rising_edge(clk) then q <= not q;" + end, "rst active first"},
		{"a load with a constant bit", "process (all) begin " +
			"if a = '1' then n <= b & '0'; elsif rising_edge(clk) then " +
			"n <= not n;" + end, "a active first; no run starts without a, " +
			"though the name does not say reset"},
		{"a load and a reset", "process (all) begin if a = '1' then " +
			"q <= b; r <= '0'; elsif rising_edge(clk) then q <= not q; " +
			"r <= b;" + end, "a active first; no run starts without a, " +
			"though the name does not say reset"},
		{"a load at the level that resets nothing", "process (all) begin " +
			"if a = '0' then q <= b; elsif rising_edge(clk) then " +
			"q <= not q;" + end + "process (all) begin if a = '1' then " +
			"r <= '0'; elsif rising_edge(clk) then r <= b;" + end,
			"none found"},
		{"its enable", edge + "if a = '1' then s <= rst; end if; " +
			"if s = '1' then q <= '0'; else q <= b; end if;" + end,
			"none found"},
	} {
		o := sourceOptions(t, "library ieee; use ieee.std_logic_1164.all;\n"+
			"entity top is port (clk, rst, a, b : in std_logic; "+
			"y : out std_logic_vector(4 downto 0)); end;\n"+
			"architecture rtl of top is signal q, r, s : std_logic; "+
			"signal n : std_logic_vector(1 downto 0); "+
			"default clock is rising_edge(clk); begin\n"+c.body+
			"y <= q & r & s & n;\n p : assert always q = '0'; end;",
			config.Defaults())
		r, err := check.Run(o)
		if err != nil {
			t.Fatal(err)
		}
		if r.Resets != c.resets {
			t.Errorf("%s: %q, want %q", c.name, r.Resets, c.resets)
		}
	}
}

// TestResetRulesMore: contradictions that no single register of one bit
// shows, each of which was overlooked once.
func TestResetRulesMore(t *testing.T) {
	const clocked = "process (clk) begin if rising_edge(clk) then "
	const end = " end if; end process; "
	const plain = clocked +
		"if rst(0) = '1' then q <= '0'; else q <= a; end if;" + end
	for _, c := range []struct{ name, decl, body, resets string }{
		{"only one bit is a reset", "", plain, "rst[0] active first"},
		{"in the other branch of another bit", "signal r : std_logic;",
			plain + "process (all) begin if rst(1) = '1' then r <= '0'; " +
				"elsif rising_edge(clk) then if rst(0) = '0' then " +
				"r <= '0'; else r <= b; end if; end if; end process; " +
				"y <= r;", "rst[1] active first"},
		{"where a part of it resets", "signal r : std_logic;",
			plain + "process (all) begin if rst(0) = '1' and b = '1' " +
				"then r <= '1'; elsif rising_edge(clk) then if rst(0) = " +
				"'0' then r <= '0'; else r <= e(1); end if; end if; " +
				"end process; y <= r;", "none found"},
		{"as its own reset is released", "signal r : std_logic;",
			plain + "process (all) begin if b = '1' then r <= '0'; " +
				"elsif rising_edge(clk) then if rst(0) = '0' then " +
				"r <= b; end if; end if; end process; y <= r;",
			"b active first; no run starts without b, though the name " +
				"does not say reset"},
		{"a field of a record", "type r_t is record x, z : std_logic; " +
			"end record; signal r : r_t;", plain + clocked +
			"r.z <= b; if rst(0) = '0' then r.x <= '0'; else " +
			"r.x <= a; end if;" + end + "y <= r.x xor r.z;", "none found"},
		{"behind an enable that is rare", "signal r : std_logic; " +
			"signal n : std_logic_vector(1 downto 0);",
			clocked + "if a = '1' then if rst(0) = '1' then n <= \"01\"; " +
				"else n <= b & n(1); end if; end if; if e = x\"5A5A3C\" then " +
				"if rst(0) = '0' then r <= '0'; else r <= b; end if; " +
				"end if;" + end + "y <= r xor n(0) xor n(1);", "none found"},
		{"in the register of a memory", "type m_t is array (0 to 15) of " +
			"std_logic_vector(7 downto 0); signal m : m_t; " +
			"signal r : std_logic_vector(7 downto 0);", plain + clocked +
			"if a = '1' then m(to_integer(unsigned(e(3 downto 0)))) <= " +
			"e(11 downto 4); end if; if rst(0) = '0' or b = '1' then " +
			"r <= x\"00\"; else r <= m(to_integer(unsigned(e(3 downto " +
			"0)))); end if;" + end + "y <= r(0) xor r(7);", "none found"},
	} {
		r, err := check.Run(sourceOptions(t, "library ieee; "+
			"use ieee.std_logic_1164.all; use ieee.numeric_std.all;\n"+
			"entity top is port (clk, a, b : in std_logic; "+
			"rst : in std_logic_vector(1 downto 0); "+
			"e : in std_logic_vector(23 downto 0); "+
			"y, z : out std_logic); end;\n"+
			"architecture rtl of top is signal q : std_logic; "+c.decl+
			" default clock is rising_edge(clk); begin\n"+c.body+
			"z <= q;\n p : assert always q = '0'; end;",
			config.Defaults()))
		if err != nil {
			t.Fatal(err)
		}
		if r.Resets != c.resets {
			t.Errorf("%s: %q, want %q", c.name, r.Resets, c.resets)
		}
	}
}

// TestReleaseAtEdge: a register that is released at the moment of an edge
// reads what released it as it is by then, although s samples its old
// value. A simulation shows each of these if clk reaches s one delta
// cycle before it reaches q, so none of them is proved.
func TestReleaseAtEdge(t *testing.T) {
	for _, c := range []struct{ name, body, p string }{
		{"the reset", "if rst = '1' then q <= '0'; elsif " +
			"rising_edge(clk) then q <= not rst; end if;",
			"not (s = '1' and q = '1')"},
		{"or", "if rst = '1' or b = '1' then q <= '0'; elsif " +
			"rising_edge(clk) then q <= not rst; end if;",
			"not (s = '1' and q = '1')"},
		{"and", "if rst = '1' and b = '1' then q <= '0'; elsif " +
			"rising_edge(clk) then q <= not (rst and b); end if;",
			"not (s = '1' and u = '1' and q = '1')"},
		{"a load", "if rst = '1' then q <= u; elsif " +
			"rising_edge(clk) then q <= not rst; end if;",
			"not (s = '1' and u = '0' and q = '1' and rst = '0')"},
		{"one each", "if rst = '1' then q <= '0'; r <= '0'; elsif " +
			"rising_edge(clk) then q <= not rst; r <= n; end if;",
			"not (s = '1' and r = '0' and q = '1' and rst = '0')"},
	} {
		cfg := config.Defaults()
		cfg.Formal.InitialValues = "declared"
		r, err := check.Run(sourceOptions(t, "library ieee; "+
			"use ieee.std_logic_1164.all;\n"+
			"entity top is port (clk, rst, b : in std_logic; "+
			"y : out std_logic); end;\n"+
			"architecture rtl of top is "+
			"signal q, r, s, u, n : std_logic := '0'; "+
			"default clock is rising_edge(clk); begin n <= not rst;\n"+
			"process (clk) begin if rising_edge(clk) then s <= rst; "+
			"u <= b; end if; end process;\n"+
			"process (all) begin "+c.body+" end process;\n"+
			"y <= q xor r; p : assert always "+c.p+"; end;",
			cfg))
		if err != nil {
			t.Fatal(err)
		}
		if p := r.Findings[0].Property; p.Status != prove.Unknown ||
			!strings.Contains(p.Reason, "at the very moment of a clock") {
			t.Errorf("%s: %s %q", c.name, p.Status, p.Reason)
		}
	}
}
