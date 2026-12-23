-- What is wrong with the maps of a binding indication: a port of mode in
-- as the actual of an output, a port without an actual, a port that is
-- none, a name that is not declared, maps for "open", an entity aspect and
-- a second actual in an incremental binding.
--
-- std: 2008
-- top: whole
-- nvc-differs: NVC does not support incremental binding
-- ghdl-differs: GHDL crashes on maps for "open"

entity leaf is
  port (x : in integer; y : out integer; z : in integer := 3);
end entity leaf;

architecture a of leaf is
begin
  y <= x + z;
end architecture a;

entity errors_tb is
end entity errors_tb;

architecture sim of errors_tb is
  component c is
    port (a : in integer; b : out integer);
  end component c;

  signal s, o1, o2, o3, o4, o5, o6 : integer;

  for modes : c use entity work.leaf(a) port map (x => b, y => a);
  for missing : c use entity work.leaf(a) port map (y => b);
  for twice, aspect : c use entity work.leaf(a) port map (a, b);
begin
  modes : c port map (s, o1);
  missing : c port map (s, o2);
  twice : c port map (s, o3);
  aspect : c port map (s, o4);
  names : c port map (s, o5);
  nothing : c port map (s, o6);
end architecture sim;

configuration whole of errors_tb is
  for sim
    for twice : c port map (x => 1);
    end for;
    for aspect : c use entity work.leaf(a) port map (a, b);
    end for;
    for names : c use entity work.leaf(a) port map (w => a, x => d, y => b);
    end for;
    for nothing : c use open port map (a, b);
    end for;
  end for;
end configuration whole;
