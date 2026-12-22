library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk  : in  std_ulogic;
    we   : in  std_ulogic;
    addr : in  unsigned(11 downto 0);
    d    : in  std_ulogic_vector(7 downto 0);
    q    : out std_ulogic_vector(7 downto 0)
  );
end entity;

architecture rtl of top is
  type ram_t is array (0 to 4095) of std_ulogic_vector(7 downto 0);
  signal ram : ram_t;
begin
  process (clk)
  begin
    if rising_edge(clk) then
      if we = '1' then
        ram(to_integer(addr)) <= d;
      end if;
    end if;
  end process;

  -- A block RAM has a register here.
  q <= ram(to_integer(addr));
end architecture;
