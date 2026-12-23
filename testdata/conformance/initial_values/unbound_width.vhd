-- The width of a port of a component without an entity may come from a
-- generic that is an array: the port is a source all the same.
--
-- std: 2008
-- nvc-differs: warns about the missing entity
-- ghdl-differs: warns about the missing entity

library ieee;
use ieee.std_logic_1164.all;

entity unbound_width_tb is
end;

architecture sim of unbound_width_tb is
  type widths is array (natural range <>) of positive;
  component c is
    generic (w : widths := (1, 2); name : string := "ab";
      mem : string := "not used");
    port (a : out std_logic_vector(w(1) - 1 downto 0) := (others => '1');
      b : out std_logic_vector(name'length - 1 downto 0));
  end component;
  signal a : std_logic_vector(3 downto 0) := "0000";
  signal b : std_logic_vector(2 downto 0) := "000";
begin
  u : c generic map ((3, 4), "abc") port map (a, b);
  process begin
    report to_string(a) & " " & to_string(b);
    wait;
  end process;
end;
