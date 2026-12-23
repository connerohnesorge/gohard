-- A signal of a wider range than its port (#103, check 4). Lenient analysis
-- allows it, and the simulation stops at a value that does not fit.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity leaf is
  port (
    n : in natural range 0 to 7;
    q : out unsigned(2 downto 0)
  );
end entity;

architecture rtl of leaf is
begin
  q <= to_unsigned(n, 3);
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    d    : in unsigned(3 downto 0);
    q, r : out unsigned(2 downto 0)
  );
end entity;

architecture rtl of top is
  signal wide, small : natural range 0 to 15;
begin
  wide  <= to_integer(d);
  small <= to_integer(d) / 2;
  u0 : entity work.leaf
    port map (n => wide, q => q);
  -- This one always fits.
  u1 : entity work.leaf
    port map (n => small, q => r);
end architecture;
