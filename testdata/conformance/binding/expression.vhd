-- An expression in the port map of a binding indication: it is assigned
-- to the port after a delta cycle (LRM 6.5.6.3).
--
-- std: 2008
-- ghdl-differs: GHDL crashes on it

entity leaf is
  port (x : in integer := -1; y : out integer);
end entity leaf;

architecture a of leaf is
begin
  y <= x * 10;

  show : process (x) is
  begin
    report "x = " & integer'image(x);
  end process show;
end architecture a;

entity expression_tb is
end entity expression_tb;

architecture sim of expression_tb is
  component c is
    port (a : in integer; b : out integer);
  end component c;

  signal s : integer := 4;
  signal o : integer;

  for all : c use entity work.leaf(a) port map (x => a + 1, y => b);
begin
  u : c port map (s, o);

  stim : process is
  begin
    wait for 1 ns;
    s <= 7;
    wait for 1 ns;
    report "o = " & integer'image(o);
    wait;
  end process stim;
end architecture sim;
