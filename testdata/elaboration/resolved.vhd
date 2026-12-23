-- Two processes drive a resolved signal: VHDL allows it, and only
-- synthesis (synth/multi-driver) does not.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (a, b : in std_logic; q : out std_logic);
end entity;

architecture rtl of top is
  signal s : std_logic;
begin
  s <= a;
  s <= b;
  q <= s;
end architecture;
