library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    g : in  std_ulogic;
    d : in  std_ulogic_vector(1 downto 0);
    q : out std_ulogic_vector(1 downto 0)
  );
end entity;

architecture rtl of top is
  signal keep : std_ulogic_vector(1 downto 0) := "10";
begin
  process (g, d)
  begin
    if g = '1' then
      keep <= d;
    end if;
  end process;

  q <= keep;
end architecture;
