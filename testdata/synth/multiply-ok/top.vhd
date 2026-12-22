-- Multipliers with and without the adder and registers of a DSP block.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, en : in  std_ulogic;
    a, b         : in  signed(7 downto 0);
    c            : in  signed(15 downto 0);
    u, v         : in  unsigned(5 downto 0);
    acc          : out signed(19 downto 0);
    sum          : out signed(15 downto 0);
    diff         : out signed(15 downto 0);
    pipe         : out unsigned(11 downto 0);
    both         : out unsigned(12 downto 0);
    twice        : out unsigned(11 downto 0);
    scaled       : out unsigned(11 downto 0)
  );
end entity;

architecture rtl of top is
  signal total  : signed(19 downto 0);
  signal ar, br : unsigned(5 downto 0);
  signal prod   : unsigned(11 downto 0);
  signal common : unsigned(11 downto 0);
begin
  -- An accumulator.
  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        total <= (others => '0');
      elsif en = '1' then
        total <= total + a * b;
      end if;
    end if;
  end process;
  acc <= total;

  -- A sum and a difference, without registers.
  sum  <= a * a + c;
  diff <= c - b * b;

  -- Registers at the operands and the result.
  process (clk)
  begin
    if rising_edge(clk) then
      ar   <= u;
      br   <= v;
      prod <= ar * br;
    end if;
  end process;
  pipe <= prod;

  -- A product that is read twice keeps its own multiplier.
  common <= u * v;
  both   <= resize(common, 13) + u;
  twice  <= common;

  -- A product with a constant is logic.
  scaled <= u * to_unsigned(5, 6);
end architecture;
