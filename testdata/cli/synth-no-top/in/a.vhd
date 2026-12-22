library ieee;
use ieee.std_logic_1164.all;

entity one is
  port (a : in std_logic; y : out std_logic);
end entity;

architecture sim of one is
begin
  y <= a;
end architecture;

