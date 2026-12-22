-- An expression is assigned to an implicit signal of the subtype of the
-- port (LRM 6.5.6.3), so its values are checked, and not its subtype.
--
-- std: 2008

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

entity expression_tb is
end entity expression_tb;

architecture sim of expression_tb is
  signal n : integer range 0 to 15 := 0;
begin
  dut : entity work.leaf port map (p => n / 2 + 1);

  stim : process is
  begin
    n <= 5;
    wait for 1 ns;
    n <= 14;
    wait for 1 ns;
    report "end";
    wait;
  end process stim;
end architecture sim;
