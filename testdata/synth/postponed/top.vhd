-- A postponed process may only assign with a delay, which synthesis
-- ignores.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    a, b : in  std_ulogic;
    q    : out std_ulogic
  );
end entity;

architecture rtl of top is
begin
  postponed process (all)
  begin
    q <= a and b after 1 ns;
  end process;
end architecture;
