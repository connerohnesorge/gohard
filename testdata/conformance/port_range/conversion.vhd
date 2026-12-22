-- A type conversion to a subtype checks its operand (LRM 9.3.6): the
-- subtypes of the association are compatible, the value 12 is an error
-- when the signal gets it.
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

entity conversion_tb is
end entity conversion_tb;

architecture sim of conversion_tb is
  subtype narrow is integer range 0 to 7;
  signal n : integer := 0;
begin
  dut : entity work.leaf port map (p => narrow(n));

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
