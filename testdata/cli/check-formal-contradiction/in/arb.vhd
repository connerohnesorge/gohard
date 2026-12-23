library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity arb is
  port (
    clk, rst : in  std_logic;
    req      : in  std_logic_vector(1 downto 0);
    gnt      : out std_logic_vector(1 downto 0)
  );
end entity arb;

architecture rtl of arb is
  signal g : std_logic_vector(1 downto 0);
  default clock is rising_edge(clk);
begin
  gnt <= g;

  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        g <= "00";
      elsif req(0) = '1' then
        g <= "01";
      else
        g <= req;
      end if;
    end if;
  end process;

  one   : assert always onehot0(g);
  both  : cover {g = "11"};
  first : cover {g = "10"; g = "01"};
  hi : assume always req(0) = '1';
  lo : assume always req(0) = '0';
end architecture rtl;
