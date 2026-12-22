-- Latches: with an enable, with a reset, and of some bits only.
library ieee;
use ieee.std_logic_1164.all;

entity top is
  port (
    en, arst, load : in  std_logic;
    d              : in  std_logic_vector(7 downto 0);
    lat            : out std_logic_vector(3 downto 0);
    latrst         : out std_logic_vector(3 downto 0);
    part           : out std_logic_vector(3 downto 0)
  );
end entity;

architecture rtl of top is
begin
  process (en, d)
  begin
    if en = '1' then
      lat <= d(3 downto 0);
    end if;
  end process;

  process (all)
  begin
    if arst = '1' then
      latrst <= "0000";
    elsif load = '1' then
      latrst <= d(7 downto 4);
    end if;
  end process;

  process (all)
  begin
    part(3 downto 2) <= d(1 downto 0);
    if load = '1' then
      part <= d(5 downto 2);
    end if;
  end process;
end architecture;
