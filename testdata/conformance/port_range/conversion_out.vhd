-- The conversion of a port of mode out checks what the port drives (LRM
-- 9.3.6, 14.7.3.2).
--
-- std: 2008

entity counter is
  port (p : out integer range 0 to 15);
end entity counter;

architecture a of counter is
begin
  drive : process is
  begin
    p <= 5;
    wait for 1 ns;
    p <= 12;
    wait for 1 ns;
    report "end";
    wait;
  end process drive;
end architecture a;

entity conversion_out_tb is
end entity conversion_out_tb;

architecture sim of conversion_out_tb is
  subtype narrow is integer range 0 to 7;
  signal n : narrow;
begin
  dut : entity work.counter port map (narrow(p) => n);

  show : process (n) is
  begin
    report "n = " & integer'image(n);
  end process show;
end architecture sim;
