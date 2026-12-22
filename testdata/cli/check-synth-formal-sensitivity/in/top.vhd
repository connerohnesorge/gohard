-- Sensitivity lists (#103, check 2). p omits b, which matters. q omits
-- it too, but reads it only if n is 7, which it never is.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, a, b : in std_logic;
    x, y, z        : out std_logic
  );
end entity;

architecture rtl of top is
  signal n : unsigned(2 downto 0);
begin
  p : process (a)
  begin
    x <= a and b;
  end process;

  q : process (a, n)
  begin
    if n = 7 then
      y <= b;
    else
      y <= a;
    end if;
  end process;

  r : process (a, b)
  begin
    z <= a xor b;
  end process;

  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        n <= (others => '0');
      elsif n = 5 then
        n <= (others => '0');
      else
        n <= n + 1;
      end if;
    end if;
  end process;
end architecture;
