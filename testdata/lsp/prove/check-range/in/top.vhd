-- Runtime checks (#103, check 4). good stays in its range. bad leaves
-- it. slot is guarded by the test before it, and loose is not. narrow
-- loses bits for this value of the generic; kept does not.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity part is
  generic (w : natural := 8);
  port (
    clk, rst, go : in std_logic;
    d            : in unsigned(7 downto 0);
    m            : in std_logic_vector(5 downto 0);
    narrow, kept : out unsigned(w - 1 downto 0);
    hit, free    : out std_logic;
    o1, o2       : out natural range 0 to 9
  );
end entity;

architecture rtl of part is
  signal good, bad : natural range 0 to 9;
  signal i         : unsigned(2 downto 0);
begin
  narrow <= resize(d, w);
  kept   <= resize(d and x"0f", w);
  hit    <= '1' when to_integer(i) <= 5 and m(to_integer(i)) = '1' else '0';
  free   <= m(to_integer(i));
  o1     <= good;
  o2     <= bad;

  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        good <= 0;
        bad  <= 0;
        i    <= (others => '0');
      elsif d(0) = '1' then
        i <= i + 1;
      elsif go = '1' then
        if good = 9 then
          good <= 0;
        else
          good <= good + 1;
        end if;
        bad <= bad + 1;
      end if;
    end if;
  end process;
end architecture;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, go : in std_logic;
    d            : in unsigned(7 downto 0);
    m            : in std_logic_vector(5 downto 0);
    narrow, kept : out unsigned(3 downto 0);
    hit, free    : out std_logic;
    o1, o2       : out natural range 0 to 9
  );
end entity;

architecture rtl of top is
begin
  u : entity work.part
    generic map (w => 4)
    port map (clk, rst, go, d, m, narrow, kept, hit, free, o1, o2);
end architecture;
