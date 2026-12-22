package check_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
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
func counter(t *testing.T, reset, ports, clear, body string,
) check.Options {
	t.Helper()
	cfg := config.Defaults()
	cfg.Formal.Reset = reset
	text := []byte(fmt.Sprintf(counting, ports, clear) + body + "end;\n")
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
