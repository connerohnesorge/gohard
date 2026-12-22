library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity counter is
  generic (WIDTH : positive);
  port (
    clk, en : in  std_ulogic;
    q       : out unsigned(WIDTH - 1 downto 0)
  );
end entity;

architecture rtl of counter is
  signal n : unsigned(WIDTH - 1 downto 0) := (others => '0');
begin
  n <= n + 1 when rising_edge(clk) and en = '1';
  q <= n;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, en : in  std_ulogic;
    a, b    : out unsigned(15 downto 0);
    c       : out std_ulogic
  );
end entity;

architecture rtl of top is
begin
  u_a : entity work.counter generic map (16) port map (clk, en, a);
  g : for i in 0 to 0 generate
    signal n : unsigned(7 downto 0);
  begin
    u_b : entity work.counter generic map (8) port map (clk, en, n);
    b <= resize(n, 16);
  end generate;
  c <= a(0) xor b(0) xor en;
end architecture;
