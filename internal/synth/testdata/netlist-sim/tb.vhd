library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, go, stop : std_ulogic := '0';
  signal rst   : std_ulogic := '1';
  signal busy  : std_ulogic_vector(9 downto 0);
  signal order : std_ulogic;
begin
  dut : entity work.top
    port map (clk => clk, rst => rst, go => go, stop => stop,
      busy => busy, order => order);

  process
    variable r : unsigned(6 downto 0) := "1001101";
  begin
    for i in 0 to 39 loop
      wait for 3 ns;
      if i = 2 then
        rst <= '0';
      end if;
      go   <= r(0);
      stop <= r(3);
      r    := r(5 downto 0) & (r(6) xor r(5));
      wait for 2 ns;
      clk <= '1';
      wait for 5 ns;
      clk <= '0';
    end loop;
    wait;
  end process;
end architecture;
