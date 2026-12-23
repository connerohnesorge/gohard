package prove_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
)

// TestStop: a check that is stopped at any moment never passes. Each of
// the designs has a check before or after the search that alone keeps p
// from being proved.
func TestStop(t *testing.T) {
	stops := 0
	for name, c := range map[string]struct {
		body string
		o    model.Options
	}{
		"contradiction": {`
  m : assume always (a = '1' and a = '0');
  p : assert always q = '1';`, model.Options{}},
		"every run ends": {`
  process (clk) begin
    if rising_edge(clk) then v1 <= v1(0) & not v1(1); end if;
  end process;
  m : assume always (v1 /= "10");
  p : assert always (a = a);`, model.Options{}},
		"reset at the edge": {`
  process (clk, rst) begin
    if rst = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin if rising_edge(clk) then w <= rst; end if;
  end process;
  p : assert always next[3] (w = '1' -> q = '0');`, model.Options{}},
		"liveness": {"p : assert always (a = '1' -> eventually! b = '1');",
			model.Options{}},
		"fails": {"p : assert always (a = '0' or b = '0');",
			model.Options{}},
	} {
		x := read(t, "top", text(shapeHead+c.body+"\nend;\n"))
		for polls := 0; ; polls++ {
			n, ended := 0, false
			// It is asked again after it said yes, and says no.
			r, err := prove.Run(x.d, prove.Options{Model: c.o,
				Stop: func() bool {
					n++
					ended = ended || n == polls+1
					return n == polls+1
				}})
			if err != nil {
				t.Fatal(name, err)
			}
			p := r.Props[0]
			if p.Status == prove.Proved || p.Status == prove.Unreachable ||
				p.Status == prove.Unknown && p.Reason == "" {
				t.Errorf("%s: %v (%s) after %d polls", name, p.Status,
					p.Reason, polls)
			}
			if !ended {
				t.Log(name, polls, p.Status, p.Reason)
				break
			}
			stops++
		}
	}
	if stops < 10 {
		t.Error("stopped only", stops, "times")
	}
}

// TestOverBudget: p holds, but it is a proof only if some run goes on for
// ever, and to find one takes as long as n needs to come round. That is
// more than the budget, so it is not proved, and the reason says what to
// raise.
func TestOverBudget(t *testing.T) {
	x := read(t, "top", text(`library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, a : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  signal n : unsigned(31 downto 0) := x"00000000";
  default clock is rising_edge(clk);
begin
  process (clk) begin if rising_edge(clk) then n <= n + 1; end if;
  end process;
  y <= n(31) and a;
  m : assume always n /= x"ffffffff" or a = '1';
  p : assert always y = '0' or a = '1';
end;
`))
	for capped, want := range map[bool]string{
		false: "(raise formal.step_budget)",
		true:  "gohard check --formal",
	} {
		r := x.run(t, prove.Options{Budget: 100_000, Depth: 4,
			Capped: capped})
		p := r.Props[0]
		if p.Status != prove.Unknown || p.Proof != nil ||
			!strings.Contains(p.Reason, "for ever") ||
			!strings.Contains(p.Reason, want) {
			t.Errorf("%v %q", p.Status, p.Reason)
		}
	}
}
