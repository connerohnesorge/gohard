library ieee;
use ieee.std_logic_1164.all;

entity leaf is
  generic (hold : boolean);
  port (en, d : in std_ulogic; q : out std_ulogic);
end entity;

architecture rtl of leaf is
begin
  -- The lint rule guesses a latch in both branches; the design has the
  -- second branch only.
  keep : if hold generate
    process (all)
    begin
      if en = '1' then
        q <= d;
      end if;
    end process;
  else generate
    q <= d and en;
  end generate;
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity one is
  port (en, d : in std_ulogic; q : out std_ulogic);
end entity;

architecture rtl of one is
begin
  u : entity work.leaf generic map (hold => false) port map (en, d, q);
end architecture;

library ieee;
use ieee.std_logic_1164.all;

entity two is
  port (en, d : in std_ulogic; q : out std_ulogic);
end entity;

architecture rtl of two is
  signal x : std_ulogic;
begin
  u : entity work.leaf generic map (hold => false) port map (en, d, x);
  process (all)
  begin
    if en = '1' then
      q <= x;
    end if;
  end process;
end architecture;
