library ieee;
use ieee.std_logic_1164.all;

entity core is
  port (a : in std_logic; y : out std_logic);
end entity;

architecture sim of core is
begin
  process
  begin
    wait for 1 ns;
    y <= a;
  end process;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (a : in std_logic; y : out std_logic);
end entity;

architecture rtl of top is
begin
  u : entity work.core port map (a => a, y => y);
end architecture;
