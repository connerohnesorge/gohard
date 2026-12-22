library ieee;
use ieee.std_logic_1164.all;

entity core is
  port (a : in std_logic; y : out std_logic);
end entity;

architecture sim of core is
begin
  y <= a after 1 ns;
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
