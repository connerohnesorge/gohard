-- Q6: the simulator decides on a U. While sel is U it takes the else
-- branch, which is one of the two values the hardware can have; when
-- sel is known the two agree.
library ieee;
use ieee.std_logic_1164.all;

entity q6_optimism is
  port (
    clk : in  std_logic;
    sel : in  std_logic;
    q   : out std_logic
  );
end entity;

architecture rtl of q6_optimism is
  signal s : std_logic;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      s <= sel;
      if s = '1' then
        q <= '1';
      else
        q <= '0';
      end if;
    end if;
  end process;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, sel, q : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 40 ns;
  dut : entity work.q6_optimism port map (clk, sel, q);
  process
  begin
    sel <= '1';
    wait until falling_edge(clk);
    report "s was U: q = " & std_logic'image(q);
    wait until falling_edge(clk);
    report "s was 1: q = " & std_logic'image(q);
    wait;
  end process;
end architecture;
