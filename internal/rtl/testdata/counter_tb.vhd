library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, rst_n, en : std_logic := '0';
  signal count : std_logic_vector(3 downto 0);
begin
  clk <= not clk after 5 ns when now < 300 ns;
  rst_n <= '0', '1' after 12 ns, '0' after 251 ns, '1' after 253 ns;
  en <= '1' after 22 ns, '0' after 62 ns, '1' after 82 ns;
  dut : entity work.counter port map (clk, rst_n, en, count);
end architecture;
