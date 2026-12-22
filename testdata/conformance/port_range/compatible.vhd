-- Associations that LRM 14.3.5 allows: each value of the source is one of
-- the reader, and the direction of a range is of no matter. A port of
-- mode out may have the narrower subtype: "both" gets 12 from its other
-- source, which is no value of the port "o" and is no error.
--
-- std: 2008

package pkg is
  type int_vector is array (natural range <>) of integer;
  function largest (v : int_vector) return integer;
  subtype shared_int is largest integer range 0 to 15;
end package pkg;

package body pkg is
  function largest (v : int_vector) return integer is
    variable r : integer := integer'low;
  begin
    for i in v'range loop
      if v(i) > r then
        r := v(i);
      end if;
    end loop;
    return r;
  end function largest;
end package body pkg;

entity leaf is
  port (
    i : in integer range 0 to 15;
    d : in natural range 0 to 9 := 9;
    x : in integer range 0 to 15;
    o : out integer range 0 to 7;
    b : buffer integer range 0 to 7
  );
end entity leaf;

architecture a of leaf is
begin
  o <= 5 after 1 ns;
  b <= i mod 8;
  show : process (i, d, x) is
  begin
    report "i = " & integer'image(i) & ", d = " & integer'image(d) &
      ", x = " & integer'image(x);
  end process show;
end architecture a;

use work.pkg.all;

entity compatible_tb is
end entity compatible_tb;

architecture sim of compatible_tb is
  signal n      : integer range 7 downto 0 := 0;
  signal o      : integer := 0;
  signal both : shared_int := 0;
  signal b1, b2 : natural;
begin
  one : entity work.leaf port map (i => n, d => open, x => n + 8,
    o => o, b => b1);
  two : entity work.leaf port map (i => n, x => 15, o => both, b => b2);
  both <= 12 after 2 ns;

  stim : process is
  begin
    n <= 6;
    wait for 3 ns;
    report "o = " & integer'image(o) & ", both = " &
      integer'image(both) & ", b = " & integer'image(b1);
    wait;
  end process stim;
end architecture sim;
