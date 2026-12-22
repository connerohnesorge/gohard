-- A signal read through the hierarchy.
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
  inner : block is
    signal s : std_ulogic;
  begin
    s <= a and b;
  end block;
  q <= <<signal inner.s : std_ulogic>>;
end architecture;
