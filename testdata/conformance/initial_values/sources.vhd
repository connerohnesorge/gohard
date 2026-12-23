-- Resolution functions that count or add up their sources, over two
-- levels of ports: each port is one source, resolved from its own.
--
-- std: 2008
-- ghdl-differs: a port shares the net of its actual

package p is
  type iv is
    array (natural range <>) of integer;
  function count (v : iv) return integer;
  function sum (v : iv) return integer;
  subtype ci is
    count integer;
  subtype ss is
    sum integer range -1000 to 1000;
end;

package body p is
  function count (v : iv) return integer is
  begin
    return v'length;
  end;
  function sum (v : iv) return integer is
    variable s : integer := 0;
  begin
    for i in v'range loop
      s := s + v(i);
    end loop;
    return s;
  end;
end;

use work.p.all;

entity e is
  port (a : out ci; b : inout ci; c, d : out ss := 5; f, g : inout ss
    := 3);
end;

architecture x of e is
begin
  a <= 7;
  a <= 8;
  a <= 9;
  b <= 1;
  b <= 2;
  c <= 5;
  c <= 7;
  f <= 10;
  f <= 20;
  process (a, b, c, d, f, g) begin
    report "in " & to_string(a) & " " & to_string(b) & " " &
      to_string(c) & " " & to_string(d) & " " & to_string(f) & " " &
      to_string(g);
  end process;
end;

use work.p.all;

entity mid is
  port (a : out ci; b : inout ci; c, d : out ss := 50; f, g : inout ss
    := 30);
end;

architecture x of mid is
begin
  u : entity work.e port map (a, b, c, d, f, g);
  c <= 100;
  process (a, b, c, d, f, g) begin
    report "mid " & to_string(a) & " " & to_string(b) & " " &
      to_string(c) & " " & to_string(d) & " " & to_string(f) & " " &
      to_string(g);
  end process;
end;

use work.p.all;

entity sources_tb is
end;

architecture sim of sources_tb is
  signal a, b : ci;
  signal c, d, f, g : ss := 1;
begin
  u : entity work.mid port map (a, b, c, d, f, g);
  a <= 1;
  b <= 1;
  c <= 200;
  d <= 200;
  f <= 200;
  g <= 200;
  process (a, b, c, d, f, g) begin
    report "out " & to_string(a) & " " & to_string(b) & " " &
      to_string(c) & " " & to_string(d) & " " & to_string(f) & " " &
      to_string(g);
  end process;
end;
