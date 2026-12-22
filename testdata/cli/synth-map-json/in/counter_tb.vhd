library ieee;
use ieee.std_logic_1164.all;

entity counter_tb is
end entity;

architecture sim of counter_tb is
  signal clk : std_logic := '0';
  signal q   : std_logic_vector(3 downto 0);
begin
  clk <= not clk after 5 ns when now < 100 ns;
  dut : entity work.counter generic map (step => 1)
    port map (clk => clk, q => q);
  assert q /= "1111" severity note;
end architecture;
