-- Q3: three registers without a reset: with a default, without one, and
-- of an enumeration type, which VHDL starts at its leftmost value. Each
-- only ever loads the value the assertion wants, so the assertion holds
-- if and only if the power-up value is honoured.
library ieee;
use ieee.std_logic_1164.all;

entity q3_init is
  port (
    clk  : in  std_logic;
    load : in  std_logic;
    hold : out std_logic_vector(2 downto 0)
  );
end entity;

architecture rtl of q3_init is
  type state_t is (idle, run);
  signal with_default : std_logic := '1';
  signal without      : std_logic;
  signal state        : state_t;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if load = '1' then
        with_default <= '1';
        without <= '1';
        state <= idle;
      end if;
    end if;
  end process;
  hold <= with_default & without & '1' when state = run else
          with_default & without & '0';

  default clock is rising_edge(clk);
  a_default : assert always with_default = '1';
  a_without : assert always without = '1';
  a_state : assert always state = idle;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, load : std_logic := '0';
  signal hold      : std_logic_vector(2 downto 0);
begin
  clk <= not clk after 5 ns when now < 30 ns;
  dut : entity work.q3_init port map (clk, load, hold);
  process
  begin
    wait until falling_edge(clk);
    report "hold = " & std_logic'image(hold(2)) &
      std_logic'image(hold(1)) & std_logic'image(hold(0));
    wait;
  end process;
end architecture;
