-- Q2: an internal tri-state bus whose drivers can conflict.
library ieee;
use ieee.std_logic_1164.all;

entity q2_bus is
  port (
    clk    : in  std_logic;
    en_a   : in  std_logic;
    en_b   : in  std_logic;
    a      : in  std_logic;
    b      : in  std_logic;
    y      : out std_logic
  );
end entity;

architecture rtl of q2_bus is
  signal wires : std_logic;
begin
  wires <= a when en_a = '1' else 'Z';
  wires <= b when en_b = '1' else 'Z';
  process (clk)
  begin
    if rising_edge(clk) then
      y <= wires;
    end if;
  end process;

  default clock is rising_edge(clk);
  a_one_driver : assert always not (en_a = '1' and en_b = '1');
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity tb is
end entity;

architecture sim of tb is
  signal clk, en_a, en_b, a, b, y : std_logic := '0';
begin
  clk <= not clk after 5 ns when now < 60 ns;
  dut : entity work.q2_bus port map (clk, en_a, en_b, a, b, y);
  process
  begin
    a <= '1';
    en_a <= '1';
    wait until falling_edge(clk);
    report "one driver: y = " & std_logic'image(y);
    en_b <= '1';
    wait until falling_edge(clk);
    report "conflict: y = " & std_logic'image(y);
    en_a <= '0';
    en_b <= '0';
    wait until falling_edge(clk);
    report "no driver: y = " & std_logic'image(y);
    wait;
  end process;
end architecture;
