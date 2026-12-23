library ieee;
use ieee.std_logic_1164.all;

-- An iCE40 part loads the first value of a register, not of a latch.
entity power is
  port (clk, en : in std_logic; q : out std_logic);
end entity;

architecture rtl of power is
  signal reg, held : std_logic := '1';
  default clock is rising_edge(clk);
begin
  process (clk) begin
    if rising_edge(clk) and en = '1' then
      reg <= '1';
    end if;
  end process;

  process (en) begin
    if en = '1' then
      held <= '1';
    end if;
  end process;

  q <= reg and held;

  a_reg : assert always reg = '1';
  a_held : assert always held = '1';
end architecture;
