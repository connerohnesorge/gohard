-- Q1: a value the designer marks as don't care.
library ieee;
use ieee.std_logic_1164.all;

entity q1_const_x is
  port (
    clk : in  std_logic;
    sel : in  std_logic;
    y   : out std_logic
  );
end entity;

architecture rtl of q1_const_x is
begin
  y <= '1' when sel = '1' else '-';

  default clock is rising_edge(clk);
  a_zero : assert always sel = '1' or y = '0';
  a_one : assert always sel = '1' or y = '1';
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, sel, y : std_logic := '0';
begin
  clk <= not clk after 500 ps when now < 4 ns;
  dut : entity work.q1_const_x port map (clk, sel, y);
  process
  begin
    wait for 1 ns;
    report "sel = 0: y = " & std_logic'image(y);
    sel <= '1';
    wait for 1 ns;
    report "sel = 1: y = " & std_logic'image(y);
    wait;
  end process;
end architecture;
