-- One value for several fields belongs to the subtype of each of them.
--
-- std: 2008

entity others_tb is
end entity others_tb;

architecture sim of others_tb is
  subtype small is natural range 0 to 5;
  type rec is record
    n : small;
    m : natural range 0 to 9;
    f : bit;
  end record;
  signal r : rec := (f => '0', others => 0);
begin
  stim : process is
  begin
    for i in 1 to 7 loop
      r.n <= r.n + 1;
      r.m <= r.m + 1;
      wait for 1 ns;
      report "n = " & integer'image(r.n) & ", m = " & integer'image(r.m);
    end loop;
    wait;
  end process stim;
end architecture sim;
