-- Two instances always drive one resolved net (#103, check 1).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity drv is
  port (clk, d : in std_logic; q : out std_logic);
end entity;

architecture rtl of drv is
begin
  process (clk)
  begin
    if rising_edge(clk) then
      q <= d;
    end if;
  end process;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, a, b : in std_logic; x : out std_logic);
end entity;

architecture rtl of top is
  signal net : std_logic;
begin
  u0 : entity work.drv port map (clk => clk, d => a, q => net);
  u1 : entity work.drv port map (clk => clk, d => b, q => net);
  x <= net;
end architecture;
