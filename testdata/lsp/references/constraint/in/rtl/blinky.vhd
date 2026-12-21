library ieee;
use ieee.std_logic_1164.all;

entity blinky is
  port (
    -- The board clock.
    clk : in std_logic;
    btn : in std_logic;
    led : out std_logic_vector(0 to 1)
  );
end entity;

architecture rtl of blinky is
begin
  process (clk) is
  begin
    if rising_edge(clk) then
      led <= btn & '1';
    end if;
  end process;
end architecture;
