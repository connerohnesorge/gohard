-- A long carry chain between registers.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity adder is
  port (
    clk   : in  std_logic;
    a     : in  std_logic_vector(15 downto 0);
    b     : in  std_logic_vector(15 downto 0);
    minus : in  std_logic;
    sum   : out std_logic_vector(16 downto 0)
  );
end entity;

architecture rtl of adder is
  signal x : unsigned(15 downto 0);
  signal y : unsigned(15 downto 0);
  signal m : std_logic;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      x <= unsigned(a);
      y <= unsigned(b);
      m <= minus;
      if m = '1' then
        sum <= std_logic_vector(resize(x, 17) - resize(y, 17));
      else
        sum <= std_logic_vector(resize(x, 17) + resize(y, 17));
      end if;
    end if;
  end process;
end architecture;
