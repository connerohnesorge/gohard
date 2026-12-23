-- With lenient analysis a port of mode out may have a wider type than
-- its actual. That a port without a default starts with the leftmost
-- value of its type is then no error; the values it gets later are
-- checked, and so is a default that is written.
--
-- std: 2008
-- lenient: true
-- nvc-differs: NVC never checks the value
-- ghdl-differs: GHDL does not elaborate the association

entity leaf is
  port (i : in integer; o : out integer; p : buffer integer;
    q : out integer; -- nothing drives it
    r : out integer := 7);
end entity leaf;

architecture a of leaf is
begin
  o <= i;
  p <= i + 1;
  r <= i + 2;
end architecture a;

entity lenient_out_tb is
end entity lenient_out_tb;

architecture sim of lenient_out_tb is
  signal i : integer := 4;
  signal o, q, r : natural;
  signal p : integer range 0 to 9;
begin
  dut : entity work.leaf port map (i, o, p, q, r);

  stim : process is
  begin
    report integer'image(r);
    wait for 1 ns;
    report integer'image(o) & " " & integer'image(p) & " " &
      integer'image(r);
    i <= 9;
    wait for 1 ns;
    report "end";
    wait;
  end process stim;
end architecture sim;
