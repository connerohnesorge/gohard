-- Lenient analysis allows the association, and the value 12, which is none
-- of the port, is an error when the signal gets it (LRM 14.7.3.4).
--
-- std: 2008
-- lenient: true
-- nvc-differs: NVC never checks the value
-- ghdl-differs: GHDL does not elaborate the association

entity leaf is
  port (p : in integer range 0 to 7);
end entity leaf;

architecture a of leaf is
begin
  show : process (p) is
  begin
    report "p = " & integer'image(p);
  end process show;
end architecture a;

entity middle is
  port (q : in integer range 0 to 15);
end entity middle;

architecture a of middle is
begin
  u : entity work.leaf port map (p => q);
end architecture a;

entity lenient_tb is
end entity lenient_tb;

architecture sim of lenient_tb is
  signal n : integer range 0 to 15 := 0;
begin
  dut : entity work.middle port map (q => n);

  stim : process is
  begin
    n <= 5;
    wait for 1 ns;
    n <= 12;
    wait for 1 ns;
    report "end";
    wait;
  end process stim;
end architecture sim;
