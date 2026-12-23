-- Directives with sampled values, for the formal section of
-- tools/oracle. GHDL keeps registers of its own for each call, and their
-- first values need not agree with each other or with the signal.
library ieee;
use ieee.std_logic_1164.all;

entity samples is
  port (
    clk : in std_logic;
    a   : in std_logic;
    b   : in std_logic
  );
end entity samples;

architecture rtl of samples is
  signal q : std_logic := '0';

  default clock is rising_edge(clk);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      q <= a;
    end if;
  end process;

  fell_was_high : assert always (fell(a) -> (prev(a) = '1' and a = '0'));
  rose_was_low  : assert always (rose(a) -> (prev(a) = '0' and a = '1'));
  after_high    : assert always ({a = '1'; a = '0'} |-> fell(a));
  after_low     : assert always ({a = '0'; a = '1'} |-> rose(a));
  fell_low      : assert always (fell(a) -> b = '0');
  stable_same   : assert always (a = '1' -> next (stable(a) or a = '0'));
  prev_is_q     : assert always (b = '1' -> next (prev(a) = q));
  prev2         : assert always (b = '1' -> next[2] (prev(a, 2) = q));
  toggles       : cover {rose(a); fell(a); rose(a)};
end architecture rtl;
