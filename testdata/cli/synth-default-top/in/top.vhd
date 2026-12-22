-- A signal that depends on itself through gates and an instance.
library ieee;
use ieee.std_logic_1164.all;

entity gate is
  port (a, b : in std_ulogic; y : out std_ulogic);
end entity;

architecture rtl of gate is
begin
  y <= a nor b;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (s, r : in std_ulogic; q : out std_ulogic);
end entity;

architecture rtl of top is
  signal x, y : std_ulogic;
begin
  one : entity work.gate port map (s, r, y);
  x <= y nor r;
  q <= x;
end architecture;
