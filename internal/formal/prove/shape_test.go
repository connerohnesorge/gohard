package prove_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
)

const shapeHead = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, clk2, r, a, b : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  type three is (red, green, blue);
  signal en, q, z, w, g, l : std_logic := '1';
  signal v1, v2 : std_logic_vector(1 downto 0) := "11";
  default clock is rising_edge(clk);
begin
  y <= q;
`

// oddShapes are designs outside of what the encoding with cycles is for,
// or for which the reset does not do what it seems to. p fails in each.
var oddShapes = []struct {
	name, body string
	o          model.Options
}{
	{"an input changes before the first edge",
		"p : assert {not fell(a)};", model.Options{}},
	{"the same, and the reset is not active first", `
  process (clk, r) begin
    if r = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  p : assert {not rose(r)};`, model.Options{Reset: model.ResetFree}},
	{"a latch is open at the start", `
  process (all) begin if clk = '1' then l <= not q; end if; end process;
  process (clk) begin if rising_edge(clk) then q <= '1'; end if;
  end process;
  p : assert {l = '1'};`, model.Options{KeepInit: true}},
	{"a gated clock falls before the first edge", `
  g <= clk and en;
  process (clk) begin if rising_edge(clk) then en <= '0'; end if;
  end process;
  process (g) begin if falling_edge(g) then w <= '0'; end if;
  end process;
  p : assert {w = '1'};`, model.Options{KeepInit: true}},
	{"a reset while the clock is high", `
  process (clk, r) begin
    if r = '1' then v1 <= "00";
    elsif rising_edge(clk) then v1 <= v2; end if;
  end process;
  process (clk) begin
    if falling_edge(clk) and r = '0' then v2 <= v1; end if;
  end process;
  p : assert always (v2 = "11" -> next v2 = "11");`,
		model.Options{Reset: model.ResetFree}},
	{"the enable gates the reset", `
  process (clk) begin
    if rising_edge(clk) and a = '1' then
      if r = '1' then v1 <= "11"; else v1 <= a & b; end if;
    end if;
  end process;
  p : assert {v1 = "11"};`, model.Options{}},
	{"a clock stands still during the reset", `
  process (clk) begin
    if rising_edge(clk) then
      if r = '1' then v2 <= "01"; else v2 <= v2(0) & v2(1); end if;
    end if;
  end process;
  w <= v2(1);
  process (w) begin
    if rising_edge(w) then
      if r = '1' then v1 <= "11"; else v1 <= a & b; end if;
    end if;
  end process;
  p : assert {v1 = "11"};`, model.Options{}},
	{"an assumption about a reset that comes only once", `
  process (clk, r) begin
    if r = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then z <= q; w <= not r; end if;
  end process;
  m : assume always (r = '0' or a = '1');
  p : assert always next[3] ((r = '0' and w = '1' and q = '1' and
    prev(r) = '0' and prev(r, 2) = '0') -> z = '1');`,
		model.Options{Reset: model.ResetOnce}},
	{"an input changes with the clock of a clock", `
  process (clk) begin
    if rising_edge(clk) then
      if r = '1' then v2 <= "00"; else v2 <= (v2(0) & not v2(0)); end if;
      z <= a;
    end if;
  end process;
  process (all) begin if rising_edge(v2(0)) then q <= a; end if;
  end process;
  p : assert always next[3] (v2 = "01" -> q = z);`, model.Options{}},
	{"a reset needs an input", `
  process (clk) begin if rising_edge(clk) then w <= b; end if;
  end process;
  l <= w and a;
  process (all) begin
    if l = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin if rising_edge(clk) then z <= l; end if;
  end process;
  p : assert always next[3] ((w = '1' and prev(w) = '1' and z = '0' and
    l = '0') -> q = '1');`,
		model.Options{}},
	{"a reset loads an input", `
  process (all) begin
    if r = '1' then q <= a; elsif rising_edge(clk) then q <= q; end if;
  end process;
  p : assert always next[3] (q = prev(q) or q = a);`,
		model.Options{Reset: model.ResetFree}},
	{"four resets that make a clock come one after the other", `
  process (all) begin
    if r = '1' then en <= '0'; elsif rising_edge(clk) then en <= '1';
    end if;
    if a = '1' then w <= '0'; elsif rising_edge(clk) then w <= '1'; end if;
    if b = '1' then z <= '0'; elsif rising_edge(clk) then z <= '1'; end if;
    if clk2 = '1' then l <= '0'; elsif rising_edge(clk) then l <= '1';
    end if;
  end process;
  g <= en xor w xor z xor l;
  process (g) begin
    if rising_edge(g) then v1 <= (v1(1) xor v1(0)) & not v1(0); end if;
  end process;
  p : assert always next[3] ((prev(r) = '0' and prev(a) = '0' and
    prev(b) = '0' and prev(clk2) = '0') -> not (v1 = "00" and
    prev(v1) = "10"));`, model.Options{Reset: model.ResetFree}},
	{"an assumption is broken during the reset", `
  process (clk) begin
    if rising_edge(clk) then
      if r = '1' then v1 <= "00"; else v1 <= v2; end if;
      w <= a;
    end if;
  end process;
  process (clk2) begin if rising_edge(clk2) then z <= b; end if;
  end process;
  m : assume always a = '0';
  p : assert {w = '0' or z = '0'};`, model.Options{}},
}

// TestShapes: what these designs do is not proved away.
func TestShapes(t *testing.T) {
	for _, c := range oddShapes {
		x := read(t, "top", text(shapeHead+c.body+"\nend;\n"))
		r := x.run(t, prove.Options{Model: c.o})
		if got := r.Props[0].Status; got != prove.Refuted {
			t.Errorf("%s: %v (%s)", c.name, got, strings.TrimSpace(
				r.Props[0].Reason))
		}
	}
}

// TestResetAtEdge: a register that samples a reset which is released at
// the very moment of an edge sees its old value, and one that it resets
// loads (docs/semantics.md, Q4). What is true but for that is not proved,
// and what is false without that is refuted by a better run.
func TestResetAtEdge(t *testing.T) {
	src := shapeHead + `
  process (clk, r) begin
    if r = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin if rising_edge(clk) then w <= r; end if;
  end process;
  p0 : assert always next[3] (w = '1' -> q = '0');
  p1 : assert always next[3] (w = '0' -> q = '1');
  p2 : assert always next[3] (w = '1' or w = '0');
end;
`
	for _, c := range []model.Clocking{model.Auto, model.Instant} {
		r := read(t, "top", text(src)).run(t, prove.Options{
			Model: model.Options{Clocking: c}})
		for i, want := range []prove.Status{prove.Unknown, prove.Refuted,
			prove.Proved} {
			p := &r.Props[i]
			if p.Status != want || want == prove.Unknown &&
				!strings.Contains(p.Reason, "r does not change at") {
				t.Errorf("%v: %s is %v %q, want %v", c, p.Name, p.Status,
					p.Reason, want)
			}
		}
	}
}
