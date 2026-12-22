-- A signed multiply-accumulate that fits one SB_MAC16 of the UP5K. The
-- block has no known value at power-up, so the sum has no initial one.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity mac is
  port (
    clk   : in  std_logic;
    clear : in  std_logic;
    en    : in  std_logic;
    a     : in  std_logic_vector(7 downto 0);
    b     : in  std_logic_vector(7 downto 0);
    acc   : out std_logic_vector(19 downto 0)
  );
end entity;

architecture rtl of mac is
  signal sum : signed(19 downto 0);
begin
  acc <= std_logic_vector(sum);

  process (clk)
  begin
    if rising_edge(clk) then
      if clear = '1' then
        sum <= (others => '0');
      elsif en = '1' then
        sum <= sum + signed(a) * signed(b);
      end if;
    end if;
  end process;
end architecture;
