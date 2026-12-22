package prove_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
)

const shapeHead = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, clk2, rst, a, b : in std_logic; y : out std_logic);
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
  process (clk, rst) begin
    if rst = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  p : assert {not rose(rst)};`, model.Options{Reset: model.ResetFree}},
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
  process (clk, rst) begin
    if rst = '1' then v1 <= "00";
    elsif rising_edge(clk) then v1 <= v2; end if;
  end process;
  process (clk) begin
    if falling_edge(clk) and rst = '0' then v2 <= v1; end if;
  end process;
  p : assert always (v2 = "11" -> next v2 = "11");`,
		model.Options{Reset: model.ResetFree}},
	{"the enable gates the reset", `
  process (clk) begin
    if rising_edge(clk) and a = '1' then
      if rst = '1' then v1 <= "11"; else v1 <= a & b; end if;
    end if;
  end process;
  p : assert {v1 = "11"};`, model.Options{}},
	{"a clock stands still during the reset", `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then v2 <= "01"; else v2 <= v2(0) & v2(1); end if;
    end if;
  end process;
  w <= v2(1);
  process (w) begin
    if rising_edge(w) then
      if rst = '1' then v1 <= "11"; else v1 <= a & b; end if;
    end if;
  end process;
  p : assert {v1 = "11"};`, model.Options{}},
	{"an assumption about a reset that comes only once", `
  process (clk, rst) begin
    if rst = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then z <= q; w <= not rst; end if;
  end process;
  m : assume always (rst = '0' or a = '1');
  p : assert always next[3] ((rst = '0' and w = '1' and q = '1' and
    prev(rst) = '0' and prev(rst, 2) = '0') -> z = '1');`,
		model.Options{Reset: model.ResetOnce}},
	{"an input changes with the clock of a clock", `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then v2 <= "00"; else v2 <= (v2(0) & not v2(0)); end if;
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
    if rst = '1' then q <= a; elsif rising_edge(clk) then q <= q; end if;
  end process;
  p : assert always next[3] (q = prev(q) or q = a);`,
		model.Options{Reset: model.ResetFree}},
	{"four resets that make a clock come one after the other", `
  process (all) begin
    if rst = '1' then en <= '0'; elsif rising_edge(clk) then en <= '1';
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
  p : assert always next[3] ((prev(rst) = '0' and prev(a) = '0' and
    prev(b) = '0' and prev(clk2) = '0') -> not (v1 = "00" and
    prev(v1) = "10"));`, model.Options{Reset: model.ResetFree}},
	{"an assumption is broken during the reset", `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then v1 <= "00"; else v1 <= v2; end if;
      w <= a;
    end if;
  end process;
  process (clk2) begin if rising_edge(clk2) then z <= b; end if;
  end process;
  m : assume always a = '0';
  p : assert {w = '0' or z = '0'};`, model.Options{}},
	{"the only reset is longer than it has to be", `
  process (clk, rst) begin
    if rst = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then v1 <= v1(0) & not v1(1); end if;
  end process;
  p : assert always (q = '1' or v1 /= "01");`,
		model.Options{Reset: model.ResetOnce, KeepInit: true}},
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
  process (clk, rst) begin
    if rst = '1' then q <= '0'; elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin if rising_edge(clk) then w <= rst; end if;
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
				!strings.Contains(p.Reason, "rst does not change at") {
				t.Errorf("%v: %s is %v %q, want %v", c, p.Name, p.Status,
					p.Reason, want)
			}
		}
	}
	// No register samples rst in these.
	for _, body := range []string{
		// Its release alone changes w, which q then loads only at an edge
		// at the same moment.
		`
  process (clk, rst) begin
    if rst = '1' then q <= '1'; elsif rising_edge(clk) then q <= not w;
    end if;
  end process;
  process (clk, rst, q) begin
    if rst = '1' then w <= '1'; elsif q = '1' then w <= '0';
    elsif rising_edge(clk) then w <= '0'; end if;
  end process;
  p : assert always q = '1';`,
		// If it comes just after an edge, q is 1 in between and resets w,
		// but if it comes with the edge, w keeps what it samples.
		`
  process (clk, rst) begin
    if rst = '1' then z <= '0'; q <= '0';
    elsif rising_edge(clk) then z <= '1'; q <= z; end if;
  end process;
  process (clk, q) begin
    if q = '1' then w <= '0'; elsif rising_edge(clk) then w <= z; end if;
  end process;
  p : assert always w = '0';`,
	} {
		for _, c := range []model.Clocking{model.Auto, model.Instant} {
			r := read(t, "top", text(shapeHead+body+"\nend;\n")).run(t,
				prove.Options{Model: model.Options{Clocking: c}})
			if p := &r.Props[0]; p.Status != prove.Unknown ||
				!strings.Contains(p.Reason, "rst does not change at") {
				t.Errorf("%v: %v %q", c, p.Status, p.Reason)
			}
		}
	}
}

// TestSampleIsNoHardware: what prev holds is no register of the design.
// An input that chooses a constant for it is no reset, and with a memory
// word in it there is no read port.
func TestSampleIsNoHardware(t *testing.T) {
	x := read(t, "top", text(shapeHead+`
  v1 <= "00" when rst = '1' else a & b;
  p : assert always next (rst = '0');
  p1 : assert always (prev(v1) = "11" -> b = '1');
end;
`))
	r := x.run(t, prove.Options{Model: model.Options{
		Reset: model.ResetOnce}})
	if len(r.Model.Resets) > 0 || r.Props[0].Status != prove.Refuted {
		t.Error(statuses(r), r.Model.Resets)
	}
	x = read(t, "top", text(`library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, a : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  type words is array (0 to 1) of std_logic_vector(0 downto 0);
  signal ram : words := (others => "1");
  signal at : integer range 0 to 1;
  default clock is rising_edge(clk);
begin
  y <= a;
  at <= 1 when a = '1' else 0;
  process (clk) begin
    if rising_edge(clk) then ram(at)(0) <= a; end if;
  end process;
  p : assert {prev(ram(at)(0)) = '1'};
end;
`))
	r = x.run(t, prove.Options{Model: model.Options{KeepInit: true}})
	if r.Props[0].Status != prove.Proved {
		t.Error("the word before the first edge:", statuses(r))
	}
}

// TestResetSteps: a reset has to be active until it came through the
// registers in front of what it resets. With an edge less the design
// would start in a state that the reset leaves to nobody, and with one
// more, runs were left out.
func TestResetSteps(t *testing.T) {
	for want, body := range []string{
		"  p : assert always (a = a);",
		`
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then v1 <= "00"; else v1 <= a & b; end if;
    end if;
  end process;
  p : assert always (v1 = "00" or true);`,
		`
  process (clk) begin
    if rising_edge(clk) then
      w <= rst;
      if w = '1' then v1 <= "00"; else v1 <= v1(0) & v1(1);
      end if;
    end if;
  end process;
  p : assert always v1 /= "11";`,
		`
  process (clk) begin
    if rising_edge(clk) then
      z <= rst; w <= z;
      if w = '1' then v1 <= "00"; else v1 <= v1(0) & v1(1);
      end if;
    end if;
  end process;
  p : assert always v1 /= "11";`,
	} {
		for _, c := range []model.Clocking{model.Auto, model.Instant} {
			r := read(t, "top", text(shapeHead+body+"\nend;\n")).run(t,
				prove.Options{Model: model.Options{Clocking: c}})
			if n := r.Model.ResetSteps; n != want ||
				r.Props[0].Status != prove.Proved {
				t.Errorf("%d steps, want %d: %s", n, want, statuses(r))
			}
		}
	}
}

// TestResetLevels: an input that resets one register at one level and
// another at the other is no reset, whether the hardware shows either or
// it went into other gates. A proof that starts with one of the levels
// would leave out the runs that never have it.
func TestResetLevels(t *testing.T) {
	const (
		state = `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '%s' then v1 <= "00";
      else
        case v1 is
          when "00" => if a = '1' then v1 <= "01"; end if;
          when "01" => if b = '1' then v1 <= "00"; end if;
          when others => null;
        end case;
      end if;
    end if;
  end process;
  p : assert always v1 /= "11";`
		clear = `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '%s' then w <= '0'; else w <= %s; end if;
    end if;
  end process;`
		// The hardware shows this one.
		plain = `
  process (clk) begin
    if rising_edge(clk) then
      if rst = '%s' then v1 <= "00";
      else v1 <= v1(0) & v1(1); end if;
    end if;
  end process;
  p : assert always v1 /= "11";`
	)
	at := func(s string, a ...any) string { return fmt.Sprintf(s, a...) }
	for _, c := range []struct {
		body string
		want prove.Status
	}{
		{at(state, "1"), prove.Proved},
		{at(state, "0"), prove.Proved},
		{at(state, "0") + at(clear, "0", "w or a"), prove.Proved},
		{at(state, "0") + at(clear, "1", "w or a"), prove.Refuted},
		{at(state, "0") + at(clear, "1", "w"), prove.Refuted},
		{at(state, "1") + at(clear, "0", "w or a"), prove.Refuted},
		{at(state, "1") + "g <= rst and a when rising_edge(clk);",
			prove.Refuted},
		{at(plain, "0"), prove.Proved},
		{at(plain, "0") + at(clear, "0", "w or a"), prove.Proved},
		{at(plain, "0") + at(clear, "1", "w or a"), prove.Refuted},
		{at(plain, "1") + at(clear, "0", "w"), prove.Refuted},
	} {
		for _, k := range []model.Clocking{model.Auto, model.Instant} {
			r := read(t, "top", text(shapeHead+c.body+"\nend;\n")).run(t,
				prove.Options{Model: model.Options{Clocking: k}})
			if got := r.Props[0].Status; got != c.want {
				t.Errorf("%v, want %v: %s", got, c.want, c.body)
			}
		}
	}
}
