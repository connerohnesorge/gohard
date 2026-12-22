-- One block RAM of 512 bytes with contents, a write and a read port and
-- a read enable (#107). A read of the word that is written gives the old
-- one.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity bram is
  port (
    clk   : in std_logic;
    we    : in std_logic;
    waddr : in std_logic_vector(8 downto 0);
    wdata : in std_logic_vector(7 downto 0);
    re    : in std_logic;
    raddr : in std_logic_vector(8 downto 0);
    rdata : out std_logic_vector(7 downto 0)
  );
end entity;

architecture rtl of bram is
  type mem_t is array (0 to 511) of std_logic_vector(7 downto 0);

  function contents return mem_t is
    variable m : mem_t;
  begin
    for i in m'range loop
      m(i) := std_logic_vector(to_unsigned((i * 37 + 11) mod 256, 8));
    end loop;
    return m;
  end function;

  signal mem : mem_t := contents;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        mem(to_integer(unsigned(waddr))) <= wdata;
      end if;
      if re = '1' then
        rdata <= mem(to_integer(unsigned(raddr)));
      end if;
    end if;
  end process;
end architecture;
