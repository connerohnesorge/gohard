-- The default of an out port that nothing drives, for unresolved signals,
-- and ports that have no actual.
--
-- std: 2008
-- ghdl-differs: a buffer port that nothing drives is no source

entity e is
  port (a : out integer; b : out integer := 6; c : buffer integer :=
    7; d : inout integer := 8; e : out integer := 9; i : in integer :=
      3);
end;

architecture x of e is
begin
  e <= i + 1;
  process (a, b, c, d, e, i) begin
    report "in " & to_string(a) & " " & to_string(b) & " " &
      to_string(c) & " " & to_string(d) & " " & to_string(e) & " " &
      to_string(i);
  end process;
end;

entity unresolved_tb is
end;

architecture sim of unresolved_tb is
  signal a, b, c, d, e : integer := 100;
  signal i, j : integer := 200;
begin
  u : entity work.e port map (a, b, c, d, e, i);
  v : entity work.e port map (open, i, open, j, open);
  process (a, b, c, d, e, i, j) begin
    report "out " & to_string(a) & " " & to_string(b) & " " &
      to_string(c) & " " & to_string(d) & " " & to_string(e) & " " &
      to_string(i) & " " & to_string(j);
  end process;
end;
