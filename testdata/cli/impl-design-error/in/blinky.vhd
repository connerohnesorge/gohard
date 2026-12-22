library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity blinky is
  generic (
    WIDTH : positive := 24
  );
  port (
    clk : in  std_logic;
    led : out std_logic
  );
end entity blinky;

architecture rtl of blinky is
  signal count : unsigned(WIDTH - 1 downto 0) := (others => '0');
begin
  tick : process (clk)
  begin
    if rising_edge(clk) then
      count <= cuont + 1;
    end if;
  end process tick;

  led <= count(WIDTH - 1);
end architecture rtl;
