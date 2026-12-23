-- A ring through two instances that the select never closes (#103,
-- check 3): it is a loop of the structure and none of the hardware.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity stage is
  port (sel, d, ring : in std_logic; q : out std_logic);
end entity;

architecture rtl of stage is
begin
  q <= d when sel = '1' else ring;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (s, a, b : in std_logic; x, y : out std_logic);
end entity;

architecture rtl of top is
  signal ns, p, q : std_logic;
begin
  ns <= not s;
  u0 : entity work.stage port map (sel => s, d => a, ring => q, q => p);
  u1 : entity work.stage port map (sel => ns, d => b, ring => p, q => q);
  x <= p;
  y <= q;
end architecture;
