-- One saturating counter of the tally design.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.tally_pkg.all;

entity tally_lane is
  generic (LIMIT : positive);
  port (
    clk  : in  std_logic;
    rst  : in  std_logic;
    en   : in  std_logic;
    lane : out lane_t
  );
end entity;

architecture rtl of tally_lane is
  signal count : unsigned(3 downto 0) := (others => '0');
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        count <= (others => '0');
      elsif en = '1' and count /= LIMIT then
        count <= count + 1;
      end if;
    end if;
  end process;
  lane.count <= count;
  lane.full  <= '1' when count = LIMIT else '0';
end architecture;
