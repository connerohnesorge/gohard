-- Drivers in different instances of a port map (#103, check 1). bad is
-- driven by both, bus_bad can be enabled twice, bus_ok cannot, and same
-- is driven twice from the same place.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity drv is
  port (en, d : in std_logic; q : inout std_logic);
end entity;

architecture rtl of drv is
begin
  q <= d when en = '1' else 'Z';
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    a, b, s, t : in std_logic;
    x, y       : out std_logic
  );
end entity;

architecture rtl of top is
  signal bus_ok, bus_bad : std_logic;
  signal ns              : std_logic;
begin
  ns <= not s;
  u0 : entity work.drv port map (en => s, d => a, q => bus_ok);
  u1 : entity work.drv port map (en => ns, d => b, q => bus_ok);
  u2 : entity work.drv port map (en => s, d => a, q => bus_bad);
  u3 : entity work.drv port map (en => t, d => b, q => bus_bad);
  x <= bus_ok;
  y <= bus_bad;
end architecture;
