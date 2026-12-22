library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, rst : in std_logic; q : out unsigned(2 downto 0));
end entity;

architecture rtl of top is
  type state_t is (off, warm, hot);
  signal state : state_t := off;
  signal count : unsigned(2 downto 0);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        count <= "000";
      else
        count <= count + 1;
      end if;
      if state /= hot then
        state <= state_t'succ(state);
      end if;
    end if;
  end process;
  q <= count when state = hot else "000";
end architecture;
