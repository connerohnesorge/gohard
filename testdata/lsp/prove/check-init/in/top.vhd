-- Initial values without a reset (#103, check 6). An output shows seen.
-- quiet is loaded before anything reads it, and the reset clears count.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, a : in std_logic;
    x, y        : out std_logic;
    z           : out unsigned(1 downto 0)
  );
end entity;

architecture rtl of top is
  signal seen  : std_logic := '0';
  signal quiet : std_logic := '0';
  signal ready : std_logic := '0';
  signal count : unsigned(1 downto 0) := "00";
begin
  process (clk)
  begin
    if rising_edge(clk) then
      seen <= seen or a;
      if rst = '1' or a = '1' then
        quiet <= a;
      end if;
      if rst = '1' then
        ready <= '0';
        count <= "00";
      else
        count <= count + 1;
        ready <= ready or a;
      end if;
    end if;
  end process;
  x <= seen;
  y <= quiet and ready;
  z <= count;
end architecture;
