-- An inertial actual is an expression also when it is the name of a
-- signal: the port starts with its default and follows a delta cycle
-- later (LRM 6.5.7.1).
--
-- std: 2008
-- ghdl-differs: GHDL 6.1 does not parse inertial actuals

entity e is
  generic (n : string);
  port (d : in integer := -7; v : in bit_vector(0 to 1) := "00");
end;

architecture x of e is
begin
  process (d, v) begin
    report n & " " & to_string(d) & " " & to_string(v);
  end process;
end;

entity inertial_tb is
end;

architecture sim of inertial_tb is
  signal a : integer := 5;
  signal b : bit := '1';
begin
  plain : entity work.e generic map ("plain")
    port map (d => a, v(0) => b, v(1) => b);
  whole : entity work.e generic map ("whole") port map (d => inertial a);
  part : entity work.e generic map ("part")
    port map (v(0) => inertial b, v(1) => b);
end;
