library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity link is
  port (
    clk, rst  : in  std_ulogic;
    push, pop : in  std_ulogic;
    data      : in  unsigned(7 downto 0);
    gain      : in  unsigned(7 downto 0);
    power     : out unsigned(23 downto 0);
    busy      : out std_ulogic
  );
end entity;

architecture rtl of link is
  type state_t is (idle, load, run, spare);
  type fifo_t is array (0 to 31) of unsigned(7 downto 0);
  signal state                : state_t;
  attribute fsm_encoding      : string;
  attribute fsm_encoding of state : signal is "one-hot";
  signal fifo                 : fifo_t;
  signal head, tail           : unsigned(4 downto 0);
  signal word                 : unsigned(7 downto 0);
  signal total                : unsigned(23 downto 0);
  signal unused               : unsigned(7 downto 0);
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if push = '1' then
        fifo(to_integer(head)) <= data;
        head <= head + 1;
      end if;
      word <= fifo(to_integer(tail));
      unused <= unused xor data;
      if rst = '1' then
        state <= idle;
        head <= (others => '0');
        tail <= (others => '0');
        total <= (others => '0');
      else
        case state is
          when idle =>
            if pop = '1' then
              state <= load;
            end if;
          when load =>
            tail <= tail + 1;
            state <= run;
          when run =>
            total <= total + word * gain;
            state <= idle;
          when spare =>
            state <= idle;
        end case;
      end if;
    end if;
  end process;
  power <= total;
  busy <= '0' when state = idle else '1';
end architecture;
