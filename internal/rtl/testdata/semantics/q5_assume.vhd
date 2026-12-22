-- Q5: an input that is free in every cycle, and an assumption on it.
library ieee;
use ieee.std_logic_1164.all;

entity q5_assume is
  generic (constrained : boolean := true);
  port (
    clk  : in  std_logic;
    req  : in  std_logic;
    busy : out std_logic
  );
end entity;

architecture rtl of q5_assume is
  signal b : std_logic := '0';
begin
  process (clk)
  begin
    if rising_edge(clk) then
      b <= req;
    end if;
  end process;
  busy <= b;

  default clock is rising_edge(clk);
  a_free : assert always b = '0';
  g : if constrained generate
    no_req : assume always req = '0';
  end generate;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, req, busy : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 40 ns;
  dut : entity work.q5_assume port map (clk, req, busy);
  process
  begin
    req <= '1';
    wait until falling_edge(clk);
    report "req breaks the assumption: busy = " & std_logic'image(busy);
    wait;
  end process;
end architecture;
