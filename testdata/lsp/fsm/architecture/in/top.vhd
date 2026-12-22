-- State machines with states that are never entered or left, and
-- registers of an enumeration that are no state machine.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    clk, rst, go : in  std_ulogic;
    sel          : in  std_ulogic;
    failed       : out std_ulogic;
    copied       : out std_ulogic;
    ready        : out std_ulogic
  );
end entity;

architecture rtl of top is
  type state_t is (idle, run, never, failure);
  signal state, copy, held : state_t;
  signal start              : state_t := run;
begin
  process (clk, rst)
  begin
    if rst = '1' then
      state <= idle;
      copy  <= idle;
      held  <= idle;
      start <= idle;
    elsif rising_edge(clk) then
      case state is
        when idle =>
          if go = '1' then
            state <= run;
          end if;
        when run =>
          state <= idle;
          if sel = '1' then
            state <= failure;
          end if;
        when never =>
          state <= idle;
        when failure =>
          null;
      end case;
      copy  <= state;
      held  <= held;
      if start = idle then
        start <= run;
      elsif start = run then
        start <= failure;
      elsif start = failure then
        start <= never;
      else
        start <= idle;
      end if;
    end if;
  end process;
  failed <= '1' when state = failure else '0';
  copied <= '1' when copy = failure or held = run else '0';
  ready  <= '1' when start = run else '0';
end architecture;
