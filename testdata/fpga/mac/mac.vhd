-- A signed 8 x 8 multiply-accumulate, for a DSP block.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity mac is
  port (
    clk : in  std_logic;
    rst : in  std_logic;
    a   : in  std_logic_vector(7 downto 0);
    b   : in  std_logic_vector(7 downto 0);
    acc : out std_logic_vector(15 downto 0)
  );
end entity;

architecture rtl of mac is
  signal sum : signed(31 downto 0) := (others => '0');
  signal x   : signed(15 downto 0) := (others => '0');
  signal y   : signed(15 downto 0) := (others => '0');
begin
  process (clk)
  begin
    if rising_edge(clk) then
      x <= resize(signed(a), 16);
      y <= resize(signed(b), 16);
      if rst = '1' then
        sum <= (others => '0');
      else
        sum <= sum + x * y;
      end if;
    end if;
  end process;
  acc <= std_logic_vector(sum(15 downto 0));
end architecture;
