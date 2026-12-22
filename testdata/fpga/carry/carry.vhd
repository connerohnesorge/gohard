-- A carry chain that adds or subtracts, between registers (#107).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity carry is
  port (
    clk   : in std_logic;
    a     : in std_logic_vector(10 downto 0);
    b     : in std_logic_vector(10 downto 0);
    minus : in std_logic;
    sum   : out std_logic_vector(11 downto 0)
  );
end entity;

architecture rtl of carry is
  signal x : unsigned(10 downto 0);
  signal y : unsigned(10 downto 0);
  signal m : std_logic;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      x <= unsigned(a);
      y <= unsigned(b);
      m <= minus;
      if m = '1' then
        sum <= std_logic_vector(resize(x, 12) - resize(y, 12));
      else
        sum <= std_logic_vector(resize(x, 12) + resize(y, 12));
      end if;
    end if;
  end process;
end architecture;
