-- A type conversion or a function call of a signal is a conversion, whose
-- value is there at time 0. Any other expression is a signal of its own:
-- the port starts with its default (LRM 6.5.7.1).
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity e is
  generic (n : string);
  port (d : in integer := -7);
end;

architecture x of e is
begin
  process (d) begin
    report n & " " & to_string(d);
  end process;
end;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity actuals_tb is
end;

architecture sim of actuals_tb is
  function two (x, y : integer) return integer is
  begin
    return x + y;
  end;
  function one (x : integer) return integer is
  begin
    return x + 1;
  end;
  signal v : std_logic_vector(1 downto 0) := "10";
  signal u : unsigned(1 downto 0) := "11";
  signal a, b : integer := 5;
  signal r : real := 3.0;
begin
  c0 : entity work.e generic map ("one") port map (one(a));
  c1 : entity work.e generic map ("type") port map (integer(r));
  c2 : entity work.e generic map ("nested") port map
    (to_integer(unsigned(v)));
  c3 : entity work.e generic map ("two") port map (two(a, b));
  c4 : entity work.e generic map ("twoconst") port map (two(a, 1));
  c5 : entity work.e generic map ("oneone") port map (one(one(a)));
  c7 : entity work.e generic map ("toint") port map (to_integer(u));
end;
