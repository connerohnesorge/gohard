-- LRM 14.3.5: the subtype of an actual signal is compatible with that of
-- a port of mode in or inout, and the subtype of a port of mode out,
-- inout or buffer with that of the actual, each after a conversion
-- function. It is an error of elaboration, whatever the values are.
--
-- std: 2008
-- nvc-differs: NVC accepts these associations and never checks a value

package pkg is
  type colour is (red, green, blue);
  subtype warm is colour range red to green;
  subtype unit is real range 0.0 to 1.0;
  type pair is record
    a : integer range 0 to 15;
    b : integer range 0 to 7;
  end record pair;
  type vec is array (0 to 1) of integer range 0 to 15;
  function twice (x : integer) return integer;
end package pkg;

package body pkg is
  function twice (x : integer) return integer is
  begin
    return 2 * x;
  end function twice;
end package body pkg;

use work.pkg.all;

entity sink is
  port (
    i : in integer range 0 to 7 := 0;
    e : in warm := red;
    r : in unit := 0.0;
    t : in delay_length := 0 ns;
    p : in pair := (0, 0)
  );
end entity sink;

architecture a of sink is
begin
end architecture a;

entity source is
  port (
    o : out integer range 0 to 15;
    io : inout integer range 0 to 7;
    b : buffer integer range 0 to 15
  );
end entity source;

architecture a of source is
begin
  o  <= 1;
  io <= 1;
  b  <= 1;
end architecture a;

entity middle is
  port (q : in integer range 0 to 15);
end entity middle;

architecture a of middle is
begin
  u : entity work.sink port map (i => q);
end architecture a;

use work.pkg.all;

entity incompatible_tb is
end entity incompatible_tb;

architecture sim of incompatible_tb is
  signal i   : integer range 0 to 15 := 0;
  signal e   : colour := red;
  signal r   : real := 0.0;
  signal t   : time := 0 ns;
  signal p   : pair := (0, 0);
  signal v   : vec := (0, 0);
  signal s   : integer range 0 to 7;
  signal io  : integer range 0 to 15;
  signal b   : integer range 0 to 7;
begin
  scalars : entity work.sink port map (i => i, e => e, r => r, t => t);
  element : entity work.sink port map (i => p.a);
  indexed : entity work.sink port map (i => v(1));
  member  : entity work.sink port map (p.a => i, p.b => i);
  convert : entity work.sink port map (i => twice(i));
  levels  : entity work.middle port map (q => i);
  modes   : entity work.source port map (o => s, io => io, b => b);
end architecture sim;
