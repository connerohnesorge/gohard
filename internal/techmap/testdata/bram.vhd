-- One block RAM with contents, a write enable for each byte and a read
-- enable.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity bram is
  port (
    clk   : in  std_logic;
    we    : in  std_logic_vector(1 downto 0);
    waddr : in  std_logic_vector(7 downto 0);
    wdata : in  std_logic_vector(15 downto 0);
    re    : in  std_logic;
    raddr : in  std_logic_vector(7 downto 0);
    rdata : out std_logic_vector(15 downto 0)
  );
end entity;

architecture rtl of bram is
  type mem_t is array (0 to 255) of std_logic_vector(15 downto 0);
  signal mem : mem_t := (0 => x"cafe", 1 => x"0123", others => x"0000");
begin
  process (clk)
  begin
    if rising_edge(clk) then
      for i in 0 to 1 loop
        if we(i) = '1' then
          mem(to_integer(unsigned(waddr)))(8 * i + 7 downto 8 * i) <=
            wdata(8 * i + 7 downto 8 * i);
        end if;
      end loop;
      if re = '1' then
        rdata <= mem(to_integer(unsigned(raddr)));
      end if;
    end if;
  end process;
end architecture;
