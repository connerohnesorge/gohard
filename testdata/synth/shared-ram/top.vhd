-- A true dual-port memory: a VHDL-93 shared variable and two clocks.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clka, clkb : in  std_logic;
    wea, web   : in  std_logic;
    addra      : in  std_logic_vector(3 downto 0);
    addrb      : in  std_logic_vector(3 downto 0);
    da, db     : in  std_logic_vector(7 downto 0);
    qa, qb     : out std_logic_vector(7 downto 0)
  );
end entity;

architecture rtl of top is
  type mem_t is array (0 to 15) of std_logic_vector(7 downto 0);
  shared variable mem : mem_t := (others => x"00");
begin
  process (clka)
  begin
    if rising_edge(clka) then
      qa <= mem(to_integer(unsigned(addra)));
      if wea = '1' then
        mem(to_integer(unsigned(addra))) := da;
      end if;
    end if;
  end process;

  process (clkb)
  begin
    if rising_edge(clkb) then
      if web = '1' then
        mem(to_integer(unsigned(addrb))) := db;
      end if;
      qb <= mem(to_integer(unsigned(addrb)));
    end if;
  end process;
end architecture;
