-- A port of mode out or buffer keeps, inside the entity, the value that
-- the entity drives, an inout port has that of the net (LRM 14.7.3.3).
--
-- std: 2008
-- ghdl-differs: a port shares the net of its actual

library ieee;
use ieee.std_logic_1164.all;

entity e is
  port (a : out std_logic := '1'; b : inout std_logic; c : buffer
    std_logic);
end;

architecture x of e is
begin
  a <= '1';
  b <= '1';
  c <= '1';
  process (a, b, c) begin
    report "in " & to_string(a) & to_string(b) & to_string(c);
  end process;
end;

library ieee;
use ieee.std_logic_1164.all;

entity own_value_tb is
end;

architecture sim of own_value_tb is
  signal a, b, c : std_logic := '0';
begin
  u : entity work.e port map (a, b, c);
  a <= '0' after 1 ns, 'Z' after 2 ns;
  b <= '0' after 1 ns, 'Z' after 2 ns;
  c <= '0' after 1 ns, 'Z' after 2 ns;
  process (a, b, c) begin
    report "out " & to_string(a) & to_string(b) & to_string(c);
  end process;
end;
