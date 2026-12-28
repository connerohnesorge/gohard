-- The mapper read a way from r to itself that needs a signal and its
-- inverse as an open one, and loaded a wrong bit (seed 840094 of
-- tools/synthfuzz).
-- seed: 840094
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, rst : in std_logic; q : out unsigned(16 downto 0));
end entity;

architecture rtl of top is
  signal r : unsigned(16 downto 0) := to_unsigned(78927, 17);
begin
  process (clk)
  begin
    if rising_edge(clk) and rst = '0' then
      r <= unsigned(-signed(resize((x"1" & r(2 downto 0)) *
        shift_right(to_unsigned(20, 5), to_integer(r(2 downto 0))), 17)));
    end if;
  end process;
  q <= r;
end architecture;
