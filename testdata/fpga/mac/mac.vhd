-- A signed multiply-add with registered operands and result, which
-- fits one DSP block of the UP5K. The operand registers have no initial
-- value: those of the block power up unknown to synthesis, so Yosys
-- moves only registers without one into it.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity mac is
  port (
    clk : in  std_logic;
    a   : in  std_logic_vector(7 downto 0);
    b   : in  std_logic_vector(7 downto 0);
    q   : out std_logic_vector(15 downto 0)
  );
end entity;

architecture rtl of mac is
  signal x   : signed(15 downto 0);
  signal y   : signed(15 downto 0);
  signal sum : signed(31 downto 0);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      x   <= signed(a) & signed(b);
      y   <= signed(b xor a) & signed(a);
      sum <= x * y + resize(signed(a), 32);
    end if;
  end process;
  -- Every bit of the sum shows on the 16 pins.
  q <= std_logic_vector(sum(31 downto 16) xor sum(15 downto 0));
end architecture;
