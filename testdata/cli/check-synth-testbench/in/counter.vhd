library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity counter is
  generic (width : positive := 4; step : natural := 1);
  port (
    clk : in  std_logic;
    q   : out std_logic_vector(width - 1 downto 0)
  );
end entity;

architecture rtl of counter is
  signal c : unsigned(width - 1 downto 0) := (others => '0');
begin
  process (clk)
  begin
    if rising_edge(clk) then
      c <= c + step;
      -- synthesis translate_off
      report "tick";
      -- synthesis translate_on
    end if;
  end process;
  q <= std_logic_vector(c);
end architecture;
