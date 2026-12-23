library ieee;
use ieee.std_logic_1164.all;

entity top is
  generic (fast : boolean := false);
  port (a, b : in std_ulogic; x, y : out std_ulogic);
end entity;

architecture rtl of top is
begin
  -- This top has the second branch only: the other list is wrong too, and
  -- only the lint rule can say so.
  gen : if fast generate
    process (a)
    begin
      x <= a and b;
    end process;
  else generate
    process (a)
    begin
      x <= a or b;
    end process;
  end generate;

  y <= b;

  -- No hardware comes from this one.
  process (a)
  begin
    assert a = '0' or b = '0' report "both" severity error;
  end process;
end architecture;
