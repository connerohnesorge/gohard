-- Records and arrays, whole and associated element by element.
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;

package p is
  type r is record
    a : integer;
    b : std_logic;
    c : bit_vector(0 to 1);
  end record;
end;

library ieee;
use ieee.std_logic_1164.all;
use work.p.all;

entity e is
  generic (n : string);
  port (x : out r := (5, '1', "10"); y : out r := (6, '0', "01"));
end;

architecture x of e is
begin
  y.a <= 60 after 1 ns;
  process (x, y) begin
    report n & " in " & to_string(x.a) & to_string(x.b) & to_string(x.c) &
      " " & to_string(y.a) & to_string(y.b) & to_string(y.c);
  end process;
end;

library ieee;
use ieee.std_logic_1164.all;
use work.p.all;

entity composite_tb is
end;

architecture sim of composite_tb is
  signal x, y : r := (1, 'Z', "11");
  signal i, j : integer := 7;
  signal b : std_logic;
  signal c : bit_vector(3 downto 0) := "1111";
begin
  u : entity work.e generic map ("u") port map (x, y);
  v : entity work.e
    generic map ("v")
    port map (x.a => i, x.b => b, x.c => c(2 downto
      1), y.a => j, y.b => b, y.c(0) => c(0), y.c(1) => c(3));
  process (x, y, i, j, b, c) begin
    report "out " & to_string(x.a) & to_string(x.b) &
      to_string(x.c) & " " & to_string(y.a) & to_string(y.b) &
      to_string(y.c) & " " &
      to_string(i) & " " & to_string(j) & " " & to_string(b) & " " &
      to_string(c);
  end process;
end;
