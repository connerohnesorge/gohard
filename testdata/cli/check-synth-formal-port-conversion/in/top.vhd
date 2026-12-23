-- Type conversions in a port map (#103, check 4): the ranges may differ,
-- and a value that does not fit stops the simulation.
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
  subtype few_t is natural range 0 to 7;
  signal wide, small : natural range 0 to 15;
begin
  wide  <= to_integer(d);
  small <= to_integer(d) / 2;
  u0 : entity work.leaf
    port map (n => few_t(wide), q => q);
  -- This one always fits.
  u1 : entity work.leaf
    port map (n => few_t(small), q => r);
end architecture;
