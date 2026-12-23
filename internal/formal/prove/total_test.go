package prove_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

const ranges = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst : in std_ulogic; d : in unsigned(7 downto 0);
    q : out unsigned(7 downto 0));
end entity;
architecture rtl of top is
  type t is array (0 to 9) of natural range 0 to 200;
  signal r : t;
begin
  gen : for i in t'range generate
    process (clk) begin
      if rising_edge(clk) then
        if rst = '1' then r(i) <= 0;
        elsif r(i) + to_integer(d) <= 190 + 2 * i then
          r(i) <= r(i) + to_integer(d);
        end if;
      end if;
    end process;
  end generate;
  q <= to_unsigned(r(0), 8);
end architecture;
`

// TestCheckTotal: what all checks may take together leaves out the last
// of them, says so, and leaves out the same ones in any order.
func TestCheckTotal(t *testing.T) {
	x, why := parse(text(ranges))
	if why != "" {
		t.Fatal(why)
	}
	d, _ := synth.Elaborate(x.res, synth.Options{Top: "top",
		Properties: true, Checks: true})
	run := func(total int64, order func(n int) []int) string {
		r, err := prove.Start(d, prove.Options{Budget: 50_000_000,
			Checks: true, CheckBudget: 4_000_000, CheckTotal: total})
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range order(r.Len()) {
			if err := r.Decide(i); err != nil {
				t.Fatal(err)
			}
		}
		res := r.Result()
		var b strings.Builder
		over := 0
		for _, p := range res.Props {
			fmt.Fprintf(&b, "%s %s\n", p.Name, p.Status)
			if strings.Contains(p.Reason, "budget of all checks") {
				if over++; p.Status != prove.Unknown || p.Proof != nil ||
					!strings.Contains(p.Reason, "formal.step_budget") {
					t.Errorf("%s: %s %s", p.Name, p.Status, p.Reason)
				}
			} else if over > 0 || p.Status == prove.Unknown {
				t.Errorf("%d: %s: %s after %d left out: %s", total,
					p.Name, p.Status, over, p.Reason)
			}
		}
		if over != res.Over {
			t.Errorf("%d left out, not %d", over, res.Over)
		}
		fmt.Fprint(&b, over)
		return b.String()
	}
	up := func(n int) (out []int) {
		for i := range n {
			out = append(out, i)
		}
		return out
	}
	down := func(n int) []int {
		out := up(n)
		slices.Reverse(out)
		return out
	}
	mixed := func(n int) []int {
		out := up(n)
		slices.SortStableFunc(out, func(a, b int) int {
			return a*7%n - b*7%n
		})
		return out
	}
	seen := map[string]bool{}
	for _, total := range []int64{0, 1, 5_000, 20_000, 50_000, 90_000, 1 << 40} {
		want := run(total, up)
		seen[want] = true
		t.Logf("%d: %s", total, want[strings.LastIndex(want, "\n")+1:])
		if run(total, down) != want || run(total, mixed) != want {
			t.Errorf("%d: the order matters", total)
		}
	}
	if len(seen) < 4 {
		t.Errorf("the totals gave only %d results", len(seen))
	}
}

// TestFreeMemory: a run is shown although a memory has no model, if it
// does not depend on what the memory holds.
func TestFreeMemory(t *testing.T) {
	x := read(t, "top", text(`library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, we : in std_ulogic; a : in unsigned(3 downto 0);
    d : in std_ulogic_vector(1 downto 0));
end entity;
architecture rtl of top is
  type ram_t is array (0 to 15) of std_ulogic_vector(1 downto 0);
  signal ram : ram_t;
  signal q : std_ulogic_vector(1 downto 0);
  signal n : unsigned(1 downto 0);
begin
  process (clk) begin
    if rising_edge(clk) then
      if we = '1' then ram(to_integer(a)) <= "0" & d(0); end if;
      q <= ram(to_integer(a));
      if rst = '1' then n <= "00"; else n <= n + 1; end if;
    end if;
  end process;
  default clock is rising_edge(clk);
  alone : assert always n /= 3;
  either : assert always n /= 2 or q(1) /= q(1);
  held : assert always q(1) = '0' or n /= 2;
end architecture;
`))
	r := x.run(t, prove.Options{Model: model.Options{MemBits: 8}})
	got := statuses(r)
	for i, want := range []prove.Status{prove.Refuted, prove.Refuted,
		prove.Unknown} {
		if r.Props[i].Status != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	if !strings.Contains(r.Props[2].Reason, "too large for the model") {
		t.Error(r.Props[2].Reason)
	}
}
