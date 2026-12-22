library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    clk, en, d : in  std_ulogic;
    q, r       : out std_ulogic
  );
end entity;

architecture rtl of top is
begin
  p : process (en, d) begin
    if en = '1' then
      q <= d;
    end if;
  end process;
  r <= d when rising_edge(clk);
end architecture;
