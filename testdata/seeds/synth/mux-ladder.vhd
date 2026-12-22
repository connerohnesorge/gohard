-- The mapper took each of the 2**22 ways through the multiplexers from r
-- to itself (seed 11568 of tools/synthfuzz did not end).
-- seed: 11568
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, rst : in std_logic; a : in unsigned(21 downto 0);
    q : out unsigned(7 downto 0));
end entity;

architecture rtl of top is
  signal r : unsigned(7 downto 0) := x"01";
begin
  process (clk)
    variable v : unsigned(7 downto 0);
  begin
    if rising_edge(clk) then
      v := r;
      for i in a'range loop
        if a(i) = '1' then
          v := rotate_left(v, 1);
        end if;
      end loop;
      r <= v;
      if rst = '1' then
        r <= x"01";
      end if;
    end if;
  end process;
  q <= r;
end architecture;
