-- The elements of a converted array belong to the element subtype of the
-- type it is converted to (LRM 9.3.6), and what a port gets belongs to its
-- subtype (LRM 14.7.3.4).
--
-- std: 2008
-- nvc-differs: NVC does not check the elements of a converted array
-- ghdl-differs: GHDL 6.1 stops with an internal error

package pkg is
  type wide is array (natural range <>) of integer range 0 to 15;
  type narrow is array (natural range <>) of integer range 0 to 7;
  subtype narrow2 is narrow(0 to 1);
end package pkg;

use work.pkg.all;

entity leaf is
  port (p : in narrow2);
end entity leaf;

architecture a of leaf is
begin
  show : process (p) is
  begin
    report "p(1) = " & integer'image(p(1));
  end process show;
end architecture a;

use work.pkg.all;

entity conversion_array_tb is
end entity conversion_array_tb;

architecture sim of conversion_array_tb is
  signal n : wide(3 to 4) := (0, 0);
begin
  dut : entity work.leaf port map (p => narrow2(n));

  stim : process is
  begin
    n <= (5, 5);
    wait for 1 ns;
    n <= (5, 12);
    wait for 1 ns;
    report "end";
    wait;
  end process stim;
end architecture sim;
