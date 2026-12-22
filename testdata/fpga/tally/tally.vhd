-- A state machine with one saturating counter per input, made with a
-- for generate, a package, a record and an enumeration: the constructs
-- of the simulation corpus on real pins.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.tally_pkg.all;

entity tally is
  generic (LANES : positive := 3);
  port (
    clk    : in  std_logic;
    rst    : in  std_logic;
    hit    : in  std_logic_vector(LANES - 1 downto 0);
    total  : out std_logic_vector(5 downto 0);
    ready  : out std_logic;
    parity : out std_logic
  );
end entity;

architecture rtl of tally is
  signal mode : mode_t := idle;
  signal lane : lanes_t(0 to LANES - 1);
  signal en   : std_logic_vector(LANES - 1 downto 0);
  signal sum  : unsigned(5 downto 0) := (others => '0');
begin
  lanes_g : for i in 0 to LANES - 1 generate
    en(i) <= hit(i) when mode = counting else '0';
    u_lane : entity work.tally_lane
      generic map (LIMIT => 5 + 2 * i)
      port map (clk => clk, rst => rst, en => en(i), lane => lane(i));
  end generate;

  process (clk)
    variable s    : unsigned(5 downto 0);
    variable full : std_logic;
  begin
    if rising_edge(clk) then
      s    := (others => '0');
      full := '1';
      for i in lane'range loop
        s    := s + lane(i).count;
        full := full and lane(i).full;
      end loop;
      sum <= s;
      case mode is
        when idle =>
          if unsigned(hit) /= 0 then
            mode <= counting;
          end if;
        when counting =>
          if full = '1' then
            mode <= done;
          end if;
        when done => null;
      end case;
      if rst = '1' then
        mode <= idle;
        sum  <= (others => '0');
      end if;
    end if;
  end process;

  total  <= std_logic_vector(sum);
  ready  <= '1' when mode = done else '0';
  parity <= work.tally_pkg.parity(std_logic_vector(sum));
end architecture;
