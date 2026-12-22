-- Two processes drive a resolved signal without 'Z'.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (clk, a, b : in std_logic; q : out std_logic);
end entity;

architecture rtl of top is
begin
  process (clk)
  begin
    if rising_edge(clk) then
      q <= a;
    end if;
  end process;
  q <= b when a = '1' else '0';
end architecture;
