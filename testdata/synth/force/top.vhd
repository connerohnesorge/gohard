-- A signal that a testbench statement overrides.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    a, b : in  std_ulogic;
    q    : out std_ulogic
  );
end entity;

architecture rtl of top is
  signal s : std_ulogic;
begin
  s <= a;
  process (all)
  begin
    if b = '1' then
      s <= force '0';
    else
      s <= release;
    end if;
  end process;
  q <= s;
end architecture;
