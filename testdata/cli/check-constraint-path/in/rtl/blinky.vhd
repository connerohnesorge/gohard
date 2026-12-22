library ieee;
use ieee.std_logic_1164.all;

entity blinky is
  port (
    clk : in std_logic;
    btn : in std_logic;
    led : out std_logic_vector(2 downto 0)
  );
end entity;

architecture rtl of blinky is
  signal n : std_logic_vector(2 downto 0) := "000";
begin
  process (clk) is
  begin
    if rising_edge(clk) then
      if btn = '0' then
        n <= n(1 downto 0) & not n(2);
      end if;
    end if;
  end process;
  led <= n;
end architecture;
