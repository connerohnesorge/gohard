-- A 256 x 16 block RAM with initial contents and a write port. Every
-- initial word is different, so a wrong bit order shows.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity rom is
  port (
    clk  : in  std_logic;
    we   : in  std_logic;
    addr : in  std_logic_vector(7 downto 0);
    din  : in  std_logic_vector(1 downto 0);
    dout : out std_logic_vector(15 downto 0)
  );
end entity;

architecture rtl of rom is
  type mem_t is array (0 to 255) of std_logic_vector(15 downto 0);
  function fill return mem_t is
    variable m : mem_t;
  begin
    for i in m'range loop
      m(i) := std_logic_vector(to_unsigned((i * 40503 + 4660)
                                           mod 65536, 16));
    end loop;
    return m;
  end function;
  signal mem : mem_t := fill;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        mem(to_integer(unsigned(addr))) <= (15 downto 2 => din(1)) & din;
      end if;
      dout <= mem(to_integer(unsigned(addr)));
    end if;
  end process;
end architecture;
