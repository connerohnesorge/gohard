library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, rst : std_logic := '1';
  signal q        : unsigned(2 downto 0);
begin
  dut : entity work.top
    port map (clk => clk, rst => rst, q => q);

  process
  begin
    for i in 0 to 5 loop
      clk <= '0';
      wait for 5 ns;
      clk <= '1';
      wait for 5 ns;
      rst <= '0';
    end loop;
    wait;
  end process;
end architecture;
