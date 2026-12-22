entity tb is
end entity tb;

architecture sim of tb is
  signal n : integer range 0 to 15 := 0;
  signal o : integer range 0 to 7;
begin
  dut : entity work.top port map (n => n, o => o);

  stim : process is
  begin
    n <= 5;
    wait for 1 ns;
    n <= 12;
    wait for 1 ns;
    report "not reached";
    wait;
  end process stim;
end architecture sim;
