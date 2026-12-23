-- State machines (#103, check 5). In fsm, err is entered only when n is
-- over 5, which it never is, and lost and stuck lead to each other and
-- never back. The other machine is as it should be.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, a, b : in std_logic;
    x, y           : out std_logic
  );
end entity;

architecture rtl of top is
  type state_t is (idle, run, lost, stuck, err);
  type good_t is (g0, g1, g2);
  signal fsm : state_t;
  signal ok  : good_t;
  signal n   : unsigned(2 downto 0);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        fsm <= idle;
        ok  <= g0;
        n   <= (others => '0');
      else
        if n = 5 then
          n <= (others => '0');
        else
          n <= n + 1;
        end if;
        case fsm is
          when idle =>
            if a = '1' then
              fsm <= run;
            end if;
          when run =>
            if n > 5 then
              fsm <= err;
            elsif b = '1' then
              fsm <= lost;
            else
              fsm <= idle;
            end if;
          when lost =>
            if a = '1' then
              fsm <= stuck;
            elsif n = 7 then
              fsm <= idle;
            end if;
          when stuck =>
            fsm <= lost;
          when err =>
            fsm <= idle;
        end case;
        case ok is
          when g0 => ok <= g1;
          when g1 =>
            if a = '1' then
              ok <= g2;
            end if;
          when g2 => ok <= g0;
        end case;
      end if;
    end if;
  end process;
  x <= '1' when fsm = stuck or fsm = err else '0';
  y <= '1' when ok = g2 else '0';
end architecture;
