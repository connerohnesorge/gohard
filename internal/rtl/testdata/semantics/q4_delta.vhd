-- Q4: the same clock through one more signal assignment. The simulator
-- moves its edge one delta later, so q2 sees the new q1; in hardware
-- both registers have the same clock and form a two-stage shift.
library ieee;
use ieee.std_logic_1164.all;

entity q4_delta is
  port (
    clk : in  std_logic;
    d   : in  std_logic;
    q2  : out std_logic
  );
end entity;

architecture rtl of q4_delta is
  signal clk_copy : std_logic;
  signal q1       : std_logic := '0';
  signal q        : std_logic := '0';
begin
  clk_copy <= clk;
  process (clk)
  begin
    if rising_edge(clk) then
      q1 <= d;
    end if;
  end process;
  process (clk_copy)
  begin
    if rising_edge(clk_copy) then
      q <= q1;
    end if;
  end process;
  q2 <= q;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, d, q2 : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 40 ns;
  dut : entity work.q4_delta port map (clk, d, q2);
  process
  begin
    d <= '1';
    wait until falling_edge(clk);
    report "after 1 edge: q2 = " & std_logic'image(q2);
    wait until falling_edge(clk);
    report "after 2 edges: q2 = " & std_logic'image(q2);
    wait;
  end process;
end architecture;
