library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity cnt is
  generic (limit : natural := 3);
  port (clk, rst, en : in std_logic;
        d : in std_logic_vector(1 downto 0);
        q : out unsigned(3 downto 0));
end entity;
architecture rtl of cnt is
  signal r : unsigned(3 downto 0);
  signal seen : std_logic_vector(1 downto 0);
begin
  process (clk, rst) begin
    if rst = '1' then
      r <= "0000";
    elsif rising_edge(clk) then
      assert r /= limit report "limit reached" severity error;
      if en = '1' then
        r <= r + 1;
      end if;
      seen <= d;
    end if;
  end process;
  q <= r;
end architecture;
