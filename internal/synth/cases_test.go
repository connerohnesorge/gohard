package synth_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/synth"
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
	// Functions that look at the bounds of an array and not only at its
	// elements, where the bounds depend on signals.
	"bounds that are signals": `
  port (a, b : in std_logic_vector(7 downto 0); s : in boolean;
        i : in integer range 0 to 5;
        n0, n1, n2, n3, n4, n5, n6 : out integer range -99 to 99;
        p : out std_logic; q : out std_logic_vector(3 downto 0));
end entity;
architecture rtl of top is
  function last (x : std_logic_vector) return integer is
    variable n : integer := -1;
  begin
    for k in x'range loop
      if x(k) = '1' then
        n := k mod 12;
      end if;
    end loop;
    return n;
  end function;
  function ends (x : std_logic_vector) return integer is
  begin
    return x'left + 2 * x'right + 4 * x'high - x'low;
  end function;
  function parity (x : std_logic_vector) return std_logic is
    variable v : std_logic_vector(x'range) := (x'range => '0');
    variable r : std_logic := '0';
  begin
    for k in x'low to x'high loop
      v(k) := x(k);
    end loop;
    for k in x'reverse_range loop
      r := r xor v(k);
    end loop;
    return r;
  end function;
  function flip (x : std_logic_vector) return std_logic_vector is
    alias y : std_logic_vector(1 to x'length) is x;
    variable v : std_logic_vector(x'reverse_range);
  begin
    for k in x'range loop
      v(k) := x(k);
    end loop;
    v(v'left) := y(2);
    return v;
  end function;
  function sel (c : boolean; x, y : std_logic_vector)
    return std_logic_vector is
  begin
    if c then
      return x;
    end if;
    return y;
  end function;
  function third (x : std_logic_vector) return std_logic_vector is
  begin
    for k in x'range loop
      if x(k) = '1' and k > 1 then
        return x(k - 1 to k);
      end if;
    end loop;
    return "00";
  end function;
begin
  n0 <= last(a(i + 2 downto i));
  n1 <= last(sel(s, a(7 downto 4), b(3 downto 0)));
  n2 <= ends(sel(s, a(i + 2 downto i), b(2 downto 0)));
  n3 <= ends(a(i + 1 downto i));
  n4 <= last(sel(s, a(i + 1 downto i), b(7 downto 6)));
  n5 <= last(flip(a(i + 2 downto i)));
  n6 <= last(third(a(i + 2 downto i) & b(i downto i)));
  p <= parity(a(i + 2 downto i));
  q <= '0' & flip(a(i + 2 downto i));
end architecture;
`,

	// A part of a port with a static actual has it from power-up on, as
	// the first clock edge sees.
	"parts of a port": `
  port (clk : in std_logic; d : in std_logic;
    q : out std_logic_vector(9 downto 0));
end entity;
architecture rtl of top is
  type rec is record
    v : std_logic;
    d : std_logic_vector(2 downto 0);
  end record;
  type recs is array (natural range <>) of rec;
begin
  u : block is
    port (i : in recs(0 to 1);
      q : out std_logic_vector(9 downto 0) := "1100110011");
    port map (i(0).v => '1', i(0).d => "101", i(1).v => d,
      i(1).d(2) => not d, i(1).d(1 downto 0) => (others => '1'),
      q => q);
  begin
    process (clk) begin
      if rising_edge(clk) then
        q <= i(0).d & i(1).d & q(2 downto 0) & (i(0).v xor i(1).v);
      end if;
    end process;
  end block;
end architecture;
`,
}

func init() {
	// A net starts with the value of its source: of the port that a
	// register drives, also in a block and in a component, and of a port
	// that nothing drives.
	agreeing["initial values of ports"] = `
  port (clk, a : in std_logic; b, c, d, e, f, g : out std_logic;
        n, m : out integer range 0 to 15);
end entity;
library ieee;
use ieee.std_logic_1164.all;
entity sub is
  port (ck, en : in std_logic; q : out std_logic := '1';
        r : out std_logic := '1'; n : out integer range 0 to 15 := 7;
        k : out integer range 0 to 15 := 5);
end entity;
architecture rtl of sub is
begin
  process (ck) begin
    if rising_edge(ck) then
      if en = '1' then q <= not q; n <= (n + 1) mod 16; end if;
    end if;
  end process;
end architecture;
architecture rtl of top is
  signal s, t : std_logic := '0';
  signal u, v : std_logic;
begin
  i : entity work.sub port map (clk, a, s, t, n, m);
  b <= s; c <= t;
  k : block is
    port (ck : in std_logic; q : out std_logic := '1';
          r : out std_logic := '1');
    port map (ck => clk, q => u, r => v);
  begin
    process (ck) begin
      if rising_edge(ck) and a = '1' then q <= not q; end if;
    end process;
  end block;
  d <= u; e <= v;
  f <= u xor s; g <= v and t;
end architecture;
`

	// The ports and generics of a block: another name of the actual, a
	// slice, a conversion, an expression and a partial association.
	agreeing["ports of blocks"] = `
  port (clk : in std_logic; a, b : in std_logic_vector(3 downto 0);
        c, d, e : out std_logic_vector(3 downto 0);
        n : out integer range 0 to 15);
end entity;
architecture rtl of top is
  signal s : std_logic_vector(3 downto 0);
begin
  k : block is
    generic (w : positive; step : integer := 3);
    generic map (w => 4);
    port (ck : in std_logic; x : in unsigned(w - 1 downto 0);
          y : in std_logic_vector(w - 1 downto 0);
          z : in std_logic; q : out unsigned(w - 1 downto 0);
          r, t : out std_logic_vector(0 to w - 1);
          v : out integer range 0 to 15);
    port map (ck => clk, x => unsigned(a), y => a and b, z => b(2),
              std_logic_vector(q) => s, r(0) => c(3),
              r(1 to 3) => c(2 downto 0), t => d, v => n);
  begin
    process (ck) begin
      if rising_edge(ck) then
        if z = '1' then q <= x + step; end if;
        r <= y;
      end if;
    end process;
    t <= y xor b;
    v <= to_integer(x);
  end block;
  e <= s;
end architecture;
`
	// The port map of a binding indication renames, converts, reorders
	// and splits the ports of the component, also differently for two
	// instances of one entity.
	agreeing["binding port maps"] = `
  port (clk : in std_logic; a : in std_logic_vector(7 downto 0);
        b, c, d : out std_logic_vector(7 downto 0);
        n : out integer range 0 to 15; e : out std_logic_vector(3 downto 0));
end entity;
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity sub is
  generic (width : positive);
  port (ck : in std_logic; d : in unsigned(width - 1 downto 0);
        en : in std_logic := '0'; q : out unsigned(width - 1 downto 0);
        v : out integer range 0 to 15);
end entity;
architecture rtl of sub is
begin
  process (ck) begin
    if rising_edge(ck) then
      if en = '1' then q <= d + 3; end if;
    end if;
  end process;
  v <= to_integer(d);
end architecture;
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity pair is
  port (ck : in std_logic; d : in std_logic_vector(7 downto 0);
        q : out std_logic_vector(7 downto 0));
end entity;
architecture rtl of pair is
  component half is
    port (k : in std_logic; x, y : in std_logic_vector(3 downto 0);
          z : out std_logic_vector(3 downto 0));
  end component;
begin
  l : half port map (ck, d(3 downto 0), d(7 downto 4), q(3 downto 0));
  h : half port map (ck, d(7 downto 4), d(3 downto 0), q(7 downto 4));
end architecture;
configuration straight of pair is for rtl
  for all : half use entity work.sub generic map (4)
    port map (ck => k, d => unsigned(x), en => y(0),
      std_logic_vector(q) => z); end for;
end for; end configuration;
configuration crossed of pair is for rtl
  for l : half use entity work.sub generic map (4)
    port map (ck => k, d => unsigned(y), en => x(3),
      std_logic_vector(q) => z); end for;
  for h : half use entity work.sub generic map (width => 4)
    port map (ck => k, d => unsigned(x), en => '1',
      std_logic_vector(q) => z); end for;
end for; end configuration;
architecture rtl of top is
  component cell is
    generic (w : positive := 4);
    port (i : in std_logic_vector(0 to w - 1); k : in std_logic;
          o : out std_logic_vector(0 to w - 1);
          m : out integer range 0 to 15);
  end component;
  component two is
    port (k : in std_logic; i : in std_logic_vector(7 downto 0);
          o : out std_logic_vector(7 downto 0));
  end component;
  signal m0 : integer range 0 to 15;
  signal inv : std_logic := '0';
  for lo, hi : cell use entity work.sub(rtl) generic map (width => w)
    port map (ck => k, d(3 downto 1) => unsigned(i(0 to w - 2)),
      d(0) => i(w - 1), std_logic_vector(q) => o, v => m, en => '1');
  for odd : cell use entity work.sub(rtl) generic map (width => w)
    port map (ck => k, d => unsigned(not i), q(3) => o(0),
      q(2) => o(1), q(1) => o(2), q(0) => o(3), v => open, en => inv);
  for x : two use configuration work.straight port map (k, i, o);
  for y : two use configuration work.crossed port map (k, i, o);
begin
  inv <= a(7);
  lo : cell port map (a(3 downto 0), clk, b(3 downto 0), m0);
  hi : cell port map (k => clk, i(0 to 1) => a(7 downto 6),
    i(2) => a(5), i(3) => a(4), o => b(7 downto 4), m => n);
  odd : cell port map (a(5 downto 2), clk, e, open);
  x : two port map (clk, a, c);
  y : two port map (clk, a, d);
end architecture;
`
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
