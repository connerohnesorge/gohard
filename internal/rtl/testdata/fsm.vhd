library ieee;
use ieee.std_logic_1164.all;

entity fsm is
  port (
    clk  : in  std_logic;
    rst  : in  std_logic;
    go   : in  std_logic;
    stop : in  std_logic;
    busy : out std_logic
  );
end entity;

architecture rtl of fsm is
  type state_t is (idle, run, done);
  signal state : state_t;
begin
  busy <= '1' when state = run else '0';

  p_state : process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        state <= idle;
      else
        case state is
          when idle =>
            if go = '1' then
              state <= run;
            end if;
          when run =>
            if stop = '1' then
              state <= done;
            end if;
          when done =>
            state <= idle;
        end case;
      end if;
    end if;
  end process;
end architecture;
