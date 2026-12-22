library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, rst, go, stop, busy : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 160 ns;
  rst <= '0', '1' after 12 ns, '0' after 22 ns;
  go <= '1' after 42 ns, '0' after 52 ns, '1' after 102 ns;
  stop <= '1' after 72 ns, '0' after 82 ns;
  dut : entity work.fsm port map (clk, rst, go, stop, busy);
end architecture;
