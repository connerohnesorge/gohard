-- The values of an aggregate without names belong to the subtypes of the
-- fields (LRM 9.3.3.2), and so does what the signal gets later.
--
-- std: 2008

entity positional_tb is
end entity positional_tb;

architecture sim of positional_tb is
  subtype small is natural range 0 to 5;
  type rec is record
    n : small;
    m : natural range 0 to 9;
    f : bit;
  end record;
  signal r : rec := (0, 0, '0');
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
