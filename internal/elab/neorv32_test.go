package elab

import "testing"

// NEORV32's testbench (#19, #25) writes conditions in parentheses: a
// parenthesized expression is the expression it encloses (LRM 9.1),
// in a concurrent or sequential conditional assignment alike.
func TestParenthesizedCondition(t *testing.T) {
	src := prelude + `
entity tb is end entity;
architecture a of tb is
  signal d : std_ulogic := '1';
  signal b : boolean := false;
  signal y, w, v : std_logic;
begin
  w <= '1' when (b) else '0';
  v <= '0' when ((d = '0')) else 'Z';
  p : process
    variable l : line;
  begin
    y <= '0' when (d = '0') else 'Z';
    wait for 1 ns;
    write(l, std_logic'image(y) & std_logic'image(w) &
      std_logic'image(v));
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "'Z''0''Z'")
}

// A port associated subelement by subelement (LRM 6.5.7.1), as
// NEORV32's slink FIFO is, shares each actual's net elements; a type
// conversion actual that changes only the subtype (std_logic of a
// std_ulogic) shares its operand's.
func TestPartialPortAssociation(t *testing.T) {
	src := prelude + `
entity sub is
  port (a : in std_logic_vector(5 downto 0); c : in std_logic;
        y : out std_ulogic_vector(5 downto 0));
end entity;
architecture r of sub is
begin
  y <= std_ulogic_vector(a) when c = '1' else (others => '0');
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  type rec is record
    d : std_ulogic_vector(3 downto 0);
    l, m : std_ulogic;
  end record;
  signal r_in, r_out : rec := ((others => '0'), '0', '0');
  signal clk : std_ulogic := '0';
begin
  u : entity work.sub port map (
    a(3 downto 0) => r_in.d, a(4) => r_in.l, a(5) => r_in.m,
    c => std_logic(clk),
    y(5) => r_out.l, y(4) => r_out.m, y(3 downto 0) => r_out.d);
  p : process
    variable l : line;
  begin
    r_in <= ("1010", '1', '0');
    wait for 1 ns;
    write(l, to_string(r_out.d) & std_ulogic'image(r_out.l) &
      std_ulogic'image(r_out.m));
    writeline(output, l);
    clk <= '1';
    wait for 1 ns;
    write(l, to_string(r_out.d) & std_ulogic'image(r_out.l) &
      std_ulogic'image(r_out.m));
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "0000'0''0'", "1010'0''1'")
}

// The logical name of a file declaration is any string expression
// (LRM 6.4.2.5), such as NEORV32's sim_uart_rx NAME & ".log".
func TestFileNameExpression(t *testing.T) {
	src := prelude + `
entity tb is generic (NAME : string := "uart0"); end entity;
architecture a of tb is
begin
  p : process
    file f : text open write_mode is NAME & ".log";
    variable l : line;
  begin
    write(l, string'("hi"));
    writeline(f, l);
    file_close(f);
    file_open(f, "uart0.log", read_mode);
    readline(f, l);
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "hi")
}

// The direction of an aggregate with named choices is that of its
// context's index constraint (LRM 9.3.3.3); GHDL and NVC print the same.
func TestNamedAggregateDirection(t *testing.T) {
	src := `
entity sub is
  generic (w : positive);
  port (p : in bit_vector(w - 1 downto 0));
end entity;
architecture a of sub is
begin
  process
    variable l : std.textio.line;
  begin
    wait for 1 ns;
    std.textio.write(l, to_string(p) & " ");
    std.textio.writeline(std.textio.output, l);
    wait;
  end process;
end architecture;

entity tb is end entity;
architecture a of tb is
  signal v : bit_vector(1 downto 0) := (0 => '1', 1 => '0');
  signal o : bit := '1';
  signal z : bit;
begin
  u : entity work.sub generic map (2) port map (
    p => (0 => o, 1 => z));
  process
    variable l : std.textio.line;
    variable w : bit_vector(1 downto 0);
    variable x : bit_vector(0 to 1);
  begin
    w := (0 => '1', 1 => '0');
    x := (0 => '1', 1 => '0');
    std.textio.write(l, to_string(v) & to_string(w) & to_string(x) &
      " ");
    std.textio.writeline(std.textio.output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "010110 \n01 ")
}

// An aggregate with others takes its range from the port, whose subtype
// names a generic of the instance (LRM 9.3.3.3).
func TestOthersActual(t *testing.T) {
	src := prelude + `
entity sub is
  generic (w : positive);
  port (v, c : in std_logic_vector(w - 1 downto 0);
        y : out std_logic_vector(2 * w - 1 downto 0));
end entity;
architecture r of sub is
begin
  y <= v & c;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  signal p : std_logic := '0';
  signal y : std_logic_vector(5 downto 0);
begin
  u : entity work.sub generic map (w => 3) port map (
    v => (0 => '0', others => p), c => (2 => '0', others => '1'),
    y => y);
  process
    variable l : line;
  begin
    for i in 0 to 1 loop
      wait for 1 ns;
      write(l, to_string(y) & " ");
      p <= '1';
    end loop;
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "000011 110011 ")
}

// An actual that is an expression of signals (VHDL-2008, LRM 6.5.6.3)
// is an implicit process: open-logic's error correction is wired so.
func TestExpressionActual(t *testing.T) {
	src := prelude + `
entity sub is
  port (a, b : in std_logic; v : in std_logic_vector(1 downto 0);
        y : out std_logic_vector(3 downto 0));
end entity;
architecture r of sub is
begin
  y <= a & b & v;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  signal p, q : std_logic := '0';
  signal y : std_logic_vector(3 downto 0);
begin
  u : entity work.sub port map (a => not p, b => p and q,
    v => q & '1', y => y);
  process
    variable l : line;
  begin
    for i in 0 to 2 loop
      wait for 1 ns;
      write(l, to_string(y) & " ");
      if i = 0 then p <= '1'; else q <= '1'; end if;
    end loop;
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "1001 0001 0111 ")
}

// An alias is a view of its object: a process waits on the object, and
// the alias's own index ranges select its elements (LRM 6.6.2).
func TestAliasView(t *testing.T) {
	src := `
entity sub is
  port (p : in bit_vector(3 downto 0); o : out bit_vector(3 downto 0));
end entity;
architecture a of sub is begin o <= p; end architecture;

use std.textio.all;
entity tb is end entity;
architecture a of tb is
  signal v, u, z, k : bit_vector(0 to 7);
  alias w  : bit_vector(7 downto 0) is v;
  alias hi : bit_vector(3 downto 0) is u(0 to 3);
  alias zl : bit_vector(3 downto 0) is z(4 to 7);
  signal r, s : bit_vector(7 downto 0);
begin
  r <= w;
  process (w) begin s <= w; end process;
  i : entity work.sub port map (p => hi, o => zl);
  process
    variable x : bit_vector(0 to 7);
    alias y  : bit_vector(7 downto 0) is x;
    alias kk : bit_vector(7 downto 0) is k;
    variable l : line;
  begin
    wait for 1 ns;
    w(0) <= '1';
    hi(1 downto 0) <= "10";
    y(1) := '1';
    y(7 downto 6) := "01";
    kk(3 downto 2) <= "11";
    wait for 1 ns;
    write(l, to_string(v) & " " & to_string(u) & " " & to_string(r)
      & " " & to_string(s) & " " & to_string(x) & " " & to_string(z)
      & " " & to_string(k) & " " & to_string(y));
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "00000001 00100000 00000001 00000001 01000010 "+
		"00000010 00001100 01000010")
}

// So is an expression for a part of a port.
func TestExpressionPartActual(t *testing.T) {
	src := prelude + `
entity sub is
  port (v : in std_logic_vector(3 downto 0);
        y : out std_logic_vector(3 downto 0));
end entity;
architecture r of sub is begin y <= v; end architecture;

library ieee;
use ieee.std_logic_1164.all;
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  signal p, q : std_logic := '0';
  signal y : std_logic_vector(3 downto 0);
begin
  u : entity work.sub port map (v(0) => not p, v(1) => q,
    v(3 downto 2) => q & '1', y => y);
  process
    variable l : line;
  begin
    for i in 0 to 2 loop
      wait for 1 ns;
      write(l, to_string(y) & " ");
      if i = 0 then p <= '1'; else q <= '1'; end if;
    end loop;
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "0101 0100 1110 ")
}

// An alias of an alias has its own index ranges, also in a wait.
func TestAliasOfAlias(t *testing.T) {
	src := `
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  signal v : bit_vector(7 downto 0) := "10100101";
  alias up : bit_vector(0 to 7) is v;
  alias mid : bit_vector(3 downto 0) is up(2 to 5);
  alias same is mid;
  alias far : bit_vector(10 to 13) is same;
  alias two is far(11 to 12);
begin
  process
    variable l : line;
  begin
    wait for 1 ns;
    write(l, to_string(far) & " " & to_string(mid));
    far(10) <= '0';
    mid(0) <= '0';
    two <= "11";
    wait on two;
    write(l, " " & to_string(v) & " " & to_string(far(12 to 13)));
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	r := simulate(t, src, "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "1001 1001 10011001 10")
}

// An element of a variable aggregate target may be a slice of the value
// (VHDL-2008, LRM 10.6.2.1); the lengths must add up.
func TestSliceInAggregateTarget(t *testing.T) {
	src := func(value string) string {
		return `
use std.textio.all;
entity tb is end entity;
architecture a of tb is
  type words is array (natural range <>) of bit_vector(1 downto 0);
begin
  process
    variable c : bit;
    variable s : bit_vector(3 downto 0);
    variable w : words(0 to 1);
    variable x : bit_vector(1 downto 0);
    variable y : words(0 to 2) := ("01", "10", "11");
    variable l : line;
  begin
    (c, s) := bit_vector'("` + value + `");
    (x, w) := y;
    write(l, to_string(c) & " " & to_string(s) & " " & to_string(x)
      & " " & to_string(w(0)) & " " & to_string(w(1)));
    writeline(output, l);
    wait;
  end process;
end architecture;
`
	}
	r := simulate(t, src("10110"), "tb", runOpts{})
	r.clean(t)
	r.wantOut(t, "1 0110 01 10 11")
	for _, v := range []string{"101", "101101"} {
		if r := simulate(t, src(v), "tb", runOpts{}); len(r.diags) == 0 {
			t.Errorf("a value of %d bits fits", len(v))
		}
	}
}
