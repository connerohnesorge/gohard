-- Memories read through a registered address: a clocked read port where
-- that is the same hardware, and a register where it is not.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, clk2, rst, we, en : in  std_ulogic;
    addr                   : in  unsigned(2 downto 0);
    d                      : in  std_ulogic_vector(3 downto 0);
    q0, q1, q2, q3         : out std_ulogic_vector(3 downto 0);
    q4, q5                 : out std_ulogic_vector(31 downto 0);
    pos                    : out unsigned(2 downto 0)
  );
end entity;

architecture rtl of top is
  type mem_t is array (0 to 7) of std_ulogic_vector(3 downto 0);
  -- Large enough to be a memory and not logic.
  type rom_t is array (0 to 7) of std_ulogic_vector(31 downto 0);
  constant table : rom_t := (x"31415926", x"53589793", x"23846264",
    x"33832795", x"02884197", x"16939937", x"51058209", x"74944592");
  signal m0, m1, m2, m3         : mem_t                := (others => x"0");
  signal a0, a2, a3, a4, a5     : unsigned(2 downto 0) := "010";
  signal a1                     : unsigned(2 downto 0) := "101";
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        m0(to_integer(addr)) <= d;
        m1(to_integer(addr)) <= d;
        m2(to_integer(addr)) <= d;
      end if;
      a0 <= addr; -- merged
      if rst = '1' then
        a1 <= "101"; -- merged, with the reset in the address
      else
        a1 <= addr + 1;
      end if;
      if en = '1' then
        a2 <= addr; -- the word changes while the address waits
        a4 <= addr; -- merged: a ROM does not change
      end if;
    end if;
  end process;

  process (clk2)
  begin
    if rising_edge(clk2) then
      if we = '1' then
        m3(to_integer(addr)) <= d;
      end if;
    end if;
  end process;

  process (clk, rst)
  begin
    if rst = '1' then
      a5 <= "010"; -- an asynchronous reset
    elsif rising_edge(clk) then
      a5 <= addr;
    end if;
  end process;

  process (clk)
  begin
    if rising_edge(clk) then
      a3 <= addr; -- written at another clock
    end if;
  end process;

  q0  <= m0(to_integer(a0));
  q1  <= m1(to_integer(a1));
  q2  <= m2(to_integer(a2));
  q3  <= m3(to_integer(a3));
  q4  <= table(to_integer(a4));
  q5  <= table(to_integer(a5));
  pos <= a0;
end architecture;
