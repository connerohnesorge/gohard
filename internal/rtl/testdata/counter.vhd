library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity counter is
  port (
    clk   : in  std_logic;
    rst_n : in  std_logic;
    en    : in  std_logic;
    count : out std_logic_vector(3 downto 0)
  );
end entity;

architecture rtl of counter is
  signal q : unsigned(3 downto 0) := "0000";
begin
  count <= std_logic_vector(q);

  p_count : process (clk, rst_n)
  begin
    if rst_n = '0' then
      q <= "0000";
    elsif rising_edge(clk) then
      if en = '1' then
        q <= q + 1;
      end if;
    end if;
  end process;
end architecture;
