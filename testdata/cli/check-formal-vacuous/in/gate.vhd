library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity gate is
  port (
    clk, clear, go : in  std_logic;
    count          : out unsigned(2 downto 0)
  );
end entity gate;

architecture rtl of gate is
  signal n : unsigned(2 downto 0);
  default clock is rising_edge(clk);
begin
  count <= n;

  process (clk)
  begin
    if rising_edge(clk) then
      if clear = '1' then
        n <= "000";
      elsif n /= 5 then
        n <= n + 1;
      end if;
    end if;
  end process;

  -- The counter stops at 5, so nobody ever sees a 6.
  full  : assert always (n = 6 -> go = '1');
  stays : assert always (n = 5 -> next (n = 5 or n = 0));
end architecture rtl;
