-- A counter and a machine of three states (#99, #107).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity blinky_fsm is
  port (
    clk : in  std_logic;
    rst : in  std_logic;
    go  : in  std_logic;
    led : out std_logic_vector(1 downto 0)
  );
end entity;

architecture rtl of blinky_fsm is
  type state_t is (idle, run, pause);
  signal state : state_t;
  signal count : unsigned(3 downto 0);
begin
  led(0) <= '1' when state = run else '0';
  led(1) <= count(3);

  p_state : process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        state <= idle;
        count <= (others => '0');
      else
        case state is
          when idle =>
            if go = '1' then
              state <= run;
            end if;
          when run =>
            count <= count + 1;
            if count = 15 then
              state <= pause;
            end if;
          when pause =>
            if go = '0' then
              state <= idle;
            end if;
        end case;
      end if;
    end if;
  end process;
end architecture;
