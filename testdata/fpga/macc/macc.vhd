-- A signed multiply-accumulate with registered operands, for one
-- SB_MAC16 of the UP5K (#107). The block has no known value at power-up,
-- so the sum has no initial one.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity macc is
  port (
    clk   : in std_logic;
    clear : in std_logic;
    en    : in std_logic;
    a     : in std_logic_vector(7 downto 0);
    b     : in std_logic_vector(7 downto 0);
    acc   : out std_logic_vector(17 downto 0)
  );
end entity;

architecture rtl of macc is
  signal x : signed(7 downto 0);
  signal y : signed(7 downto 0);
  signal clr : std_logic;
  signal valid : std_logic;
  signal sum : signed(17 downto 0);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      x     <= signed(a);
      y     <= signed(b);
      clr   <= clear;
      valid <= en;
      if clr = '1' then
        sum <= (others => '0');
      elsif valid = '1' then
        sum <= sum + x * y;
      end if;
      acc <= std_logic_vector(sum);
    end if;
  end process;
end architecture;
