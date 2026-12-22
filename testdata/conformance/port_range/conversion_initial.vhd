-- The initial value of a signal goes through the conversion too, before
-- any process runs: that of n is integer'low.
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

entity conversion_initial_tb is
end entity conversion_initial_tb;

architecture sim of conversion_initial_tb is
  subtype narrow is integer range 0 to 7;
  signal n : integer;
begin
  dut : entity work.leaf port map (p => narrow(n));
  n <= 5;
end architecture sim;
