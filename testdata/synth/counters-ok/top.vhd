-- Counters and shift registers, and registers that are neither.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, en, load, d : in  std_ulogic;
    x                     : in  std_ulogic_vector(7 downto 0);
    up, down, both        : out std_ulogic_vector(7 downto 0);
    sum                   : out std_ulogic_vector(7 downto 0);
    left, right, bytes    : out std_ulogic_vector(15 downto 0);
    late                  : out std_ulogic_vector(7 downto 0);
    tapped                : out std_ulogic_vector(7 downto 0);
    swapped               : out std_ulogic_vector(7 downto 0)
  );
end entity;

architecture rtl of top is
  signal cu, cd, cb, acc        : unsigned(7 downto 0);
  signal sl, sr, sb             : std_ulogic_vector(15 downto 0);
  signal d1, d2, d3, t1, t2, sw : std_ulogic_vector(7 downto 0);
begin
  process (clk, rst)
  begin
    if rst = '1' then
      cu <= (others => '0');
      cd <= x"ff";
      cb <= (others => '0');
      sl <= (others => '0');
    elsif rising_edge(clk) then
      if en = '1' then
        cu <= cu + 1;
      end if;
      if load = '1' then
        cd <= unsigned(x);
      else
        cd <= cd - 3;
      end if;
      if en = '1' then
        cb <= cb + 1;
      elsif load = '1' then
        cb <= cb - 1;
      end if;
      sl <= sl(14 downto 0) & d;
    end if;
  end process;

  process (clk)
  begin
    if rising_edge(clk) then
      if load = '1' then
        sr <= x & x;
      elsif en = '1' then
        sr <= d & sr(15 downto 1);
      end if;
      sb  <= sb(7 downto 0) & x;
      acc <= acc + unsigned(x);
      -- A delay line, and one with a tap in the middle.
      d1 <= x;
      d2 <= d1;
      d3 <= d2;
      t1 <= x;
      t2 <= t1;
      sw <= sw(3 downto 0) & x(7 downto 4);
    end if;
  end process;

  up      <= std_ulogic_vector(cu);
  down    <= std_ulogic_vector(cd);
  both    <= std_ulogic_vector(cb);
  sum     <= std_ulogic_vector(acc);
  left    <= sl;
  right   <= sr;
  bytes   <= sb;
  late    <= d3;
  tapped  <= t1 xor t2;
  swapped <= sw;
end architecture;
