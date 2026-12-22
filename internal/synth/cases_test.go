package synth_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

const caseHead = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
`

// agreeing are designs at the edges of the language that must do what
// the simulation does.
var agreeing = map[string]string{
	// Choices that the expression cannot reach do not make others
	// superfluous.
	"unreachable choices": `
  port (u : in unsigned(1 downto 0); i : in integer range -3 to 4;
        x, y, z : out std_logic; n : out integer range 0 to 9);
end entity;
architecture rtl of top is
begin
  process (all)
  begin
    case to_integer(u) is
      when 0 | 1 | 5 | 6 => x <= '1';
      when others => x <= '0';
    end case;
    case to_integer(u) is
      when 8 to 15 => y <= '1';
      when others => y <= '0';
    end case;
    case to_integer(u) is
      when 0 to 15 => z <= '1';
      when others => z <= '0';
    end case;
    case i + i is
      when -6 | -4 | -5 => n <= 1;
      when 0 to 2 => n <= 2;
      when 3 to 100 => n <= 7;
      when others => n <= 9;
    end case;
  end process;
end architecture;
`,
	// numeric_std computes a quotient in the bits of the vector.
	"signed division": `
  port (a : in signed(3 downto 0); i, j : in integer range -10 to 9;
        r : in signed(2 downto 0); q1, q2, q3 : out signed(3 downto 0);
        q4, q5, q6 : out signed(2 downto 0));
end entity;
architecture rtl of top is
  signal rr : signed(2 downto 0);
  signal jj : integer range -10 to 9;
begin
  rr <= "001" when r = 0 else r;
  jj <= j when j /= 0 else 3;
  q1 <= a / 8;
  q2 <= a / jj;
  q3 <= a / (-1);
  q4 <= i / rr;
  q5 <= (-4) / rr;
  q6 <= (-8) / rr;
end architecture;
`,
	// The matching relations cut the integer to the vector's length.
	"matching relations": `
  port (a : in signed(4 downto 0); b : in unsigned(3 downto 0);
        i : in integer range -20 to 20; n : in natural range 0 to 40;
        c : out std_logic_vector(7 downto 0));
end entity;
architecture rtl of top is
begin
  c <= (a ?< i) & (a ?<= i) & (i ?> a) & (i ?>= a) &
       (b ?< n) & (b ?<= n) & (n ?> b) & (n ?>= b);
end architecture;
`,
	// An element of an aggregate target may be a slice.
	"slices in aggregate targets": `
  port (a, b : in unsigned(3 downto 0);
        c, e : out std_logic; s, t : out unsigned(3 downto 0));
end entity;
architecture rtl of top is
begin
  (c, s) <= ('0' & a) + b;
  process (all)
    variable x : std_logic;
    variable v : unsigned(4 downto 0);
  begin
    (v(4), v(3 downto 2), v(1 downto 0)) := ('0' & a) - b;
    (x, v(3 downto 0)) := v;
    (e, t) <= x & v(3 downto 0);
  end process;
end architecture;
`,
	// An alias of an alias has index ranges of its own.
	"alias of an alias": `
  port (a : in std_logic_vector(7 downto 0);
        i : in integer range 0 to 3;
        q : out std_logic_vector(3 downto 0); r : out std_logic);
end entity;
architecture rtl of top is
  alias up : std_logic_vector(0 to 7) is a;
  alias mid : std_logic_vector(3 downto 0) is up(2 to 5);
  alias far : std_logic_vector(10 to 13) is mid;
begin
  q <= far(11 to 13) & mid(i);
  r <= far(10 + i);
end architecture;
`,
}

func TestAgreeing(t *testing.T) {
	for name, text := range agreeing {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := file(caseHead + text[1:])
			d := p.lower(t, "top")
			for seed := range uint64(2) {
				a, err := agree(t, p, d, seed, 300, warmUp)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.Err(); err != nil {
					t.Errorf("seed %d: %v", seed, err)
				}
			}
		})
	}
}

// Designs that are no hardware, or too much of it, have one error at the
// construct to blame.
func TestRefused(t *testing.T) {
	for _, c := range []struct{ name, text, want string }{
		{"converted output", `
  port (d : in integer range 0 to 7; q : out integer);
end entity;
architecture rtl of top is
  function twice (x : integer) return integer is
  begin
    return 2 * x;
  end function;
  component sub is
    port (d : in integer; p : out integer);
  end component;
begin
  u : sub port map (d => d, twice(p) => q);
end architecture;
entity sub is
  port (d : in integer; p : out integer);
end entity;
architecture rtl of sub is
begin
  p <= d;
end architecture;
`, "a conversion of a port in a port map\n"},
		{"process constant of a signal", `
  port (clk, d : in std_logic; q : out std_logic);
end entity;
architecture rtl of top is
begin
  process (clk)
    constant c : std_logic := d;
  begin
    if rising_edge(clk) then
      q <= c;
    end if;
  end process;
end architecture;
`, "top.vhd:10:5: synth/unsupported: not synthesizable: an initial " +
			"value that reads a signal: a process computes it only " +
			"once, at the start\n"},
		{"endless exit", `
  port (d : in std_logic_vector(3 downto 0); q : out natural);
end entity;
architecture rtl of top is
begin
  process (all)
    variable n : natural;
  begin
    n := 0;
    for i in 0 to 5000000 loop
      exit when d(i mod 4) = '1';
      n := i mod 4;
    end loop;
    q <= n;
  end process;
end architecture;
`, "nested decisions"},
		{"endless recursion", `
  port (d : in unsigned(3 downto 0); q : out unsigned(3 downto 0));
end entity;
architecture rtl of top is
  function f(x : unsigned(3 downto 0)) return unsigned is
  begin
    if x = 0 then
      return x;
    end if;
    return f(x - 1);
  end function;
begin
  q <= f(d);
end architecture;
`, "synth/budget-exceeded"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := file(caseHead + c.text[1:])
			d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
			if d != nil || len(ds) != 1 ||
				!strings.Contains(show(ds), c.want) {
				t.Errorf("got %q, want %q", show(ds), c.want)
			}
		})
	}
}
