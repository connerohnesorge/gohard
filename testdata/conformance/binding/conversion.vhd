-- Conversions in the port map of a binding indication: of the actual, of
-- the formal and of a formal to another type, and a port in parts.
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity leaf is
  port (
    u : in unsigned(3 downto 0);
    v : out signed(3 downto 0);
    n : out integer;
    b : in bit_vector(1 downto 0)
  );
end entity leaf;

architecture a of leaf is
begin
  v <= signed(not u);
  n <= to_integer(u);

  show : process (u, b) is
  begin
    report "u = " & to_string(u) & " b = " & to_string(b);
  end process show;
end architecture a;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity conversion_tb is
end entity conversion_tb;

architecture sim of conversion_tb is
  component c is
    port (
      i : in std_logic_vector(3 downto 0);
      o : out std_logic_vector(3 downto 0);
      r : out real;
      s1, s0 : in bit
    );
  end component c;

  signal i, o : std_logic_vector(3 downto 0) := "0110";
  signal r : real;
  signal p : bit := '1';
  signal q : bit;

  for all : c use entity work.leaf(a) port map (u => unsigned(i),
    std_logic_vector(v) => o, real(n) => r, b(1) => s1, b(0) => s0);
begin
  u : c port map (i, o, r, p, q);

  stim : process is
  begin
    wait for 1 ns;
    report to_string(o) & " " & integer'image(integer(r));
    i <= "1100";
    q <= '1';
    wait for 1 ns;
    report to_string(o) & " " & integer'image(integer(r));
    wait;
  end process stim;
end architecture sim;
