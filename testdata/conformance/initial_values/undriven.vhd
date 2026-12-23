-- A port of mode out, inout or buffer is a source of its actual, also
-- when nothing in the entity drives it: 'U', or its default. The port
-- reads the value of the net if its mode is inout, else its own.
--
-- std: 2008
-- ghdl-differs: a buffer port that nothing drives is no source
-- nvc-differs: warns about the sources that are always 'U'

library ieee;
use ieee.std_logic_1164.all;

entity e is
  port (a : out std_logic; b : inout std_logic; c : buffer std_logic;
    d : out std_logic := '0'; v : out std_logic_vector(0 to 2); w :
      inout std_logic);
end;

architecture x of e is
begin
  v(1) <= '1';
  process begin
    wait for 1 ns;
    report "in w=" & std_logic'image(w) & " d=" &
      std_logic'image(d) & " a=" & std_logic'image(a);
    wait;
  end process;
end;

library ieee;
use ieee.std_logic_1164.all;

entity undriven_tb is
end;

architecture sim of undriven_tb is
  signal a, b, c, d, w : std_logic := '1';
  signal v : std_logic_vector(0 to 2) := "000";
  signal n : std_logic := 'H';
begin
  u : entity work.e port map (a, b, c, d, v, w);
  a <= '1';
  b <= '1';
  c <= 'Z';
  d <= 'Z';
  v <= "010";
  w <= '1' after 500 ps;
  process begin
    for i in 0 to 1 loop
      report to_string(a) & to_string(b) & to_string(c) &
        to_string(d) & " " & to_string(v) & " " & to_string(w) &
        to_string(n);
      wait for 2 ns;
    end loop;
    wait;
  end process;
end;
