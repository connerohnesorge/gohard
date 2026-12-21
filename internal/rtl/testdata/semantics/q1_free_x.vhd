-- Q1: a register that nothing initialises. The simulator shows U and
-- takes the else branch; the chip has 0 or 1, so known is always 1.
library ieee;
use ieee.std_logic_1164.all;

entity q1_free_x is
  port (
    clk   : in  std_logic;
    load  : in  std_logic;
    d     : in  std_logic;
    known : out std_logic
  );
end entity;

architecture rtl of q1_free_x is
  signal r : std_logic;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if load = '1' then
        r <= d;
      end if;
    end if;
  end process;
  known <= '1' when r = '0' or r = '1' else '0';

  default clock is rising_edge(clk);
  a_known : assert always known = '1';
  a_low : assert always r = '0';
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, load, d, known : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 40 ns;
  dut : entity work.q1_free_x port map (clk, load, d, known);
  process
  begin
    wait until falling_edge(clk);
    report "before the load: known = " & std_logic'image(known);
    load <= '1';
    wait until falling_edge(clk);
    report "after the load: known = " & std_logic'image(known);
    wait;
  end process;
end architecture;
