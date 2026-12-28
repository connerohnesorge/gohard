-- One value with two choices belongs to the subtype of both fields.
--
-- std: 2008

entity choices_tb is
end entity choices_tb;

architecture sim of choices_tb is
  subtype small is natural range 0 to 5;
  type rec is record
    n : small;
    m : natural range 0 to 9;
    f : bit;
  end record;
  signal r : rec := (n | m => 0, f => '0');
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
