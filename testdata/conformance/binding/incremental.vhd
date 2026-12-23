-- Incremental binding (LRM 7.3.2.1): the maps of a component
-- configuration without an entity aspect add to those of the
-- configuration specification, or to its default port map (by name).
--
-- std: 2008
-- top: whole
-- nvc-differs: NVC does not support incremental binding

entity leaf is
  generic (g : integer := 1; h : integer := 2);
  port (x : in integer := -1; y : out integer; z : in integer := 3);
end entity leaf;

architecture a of leaf is
begin
  y <= x * 100 + z * 10 + g + h;
end architecture a;

entity incremental_tb is
end entity incremental_tb;

architecture sim of incremental_tb is
  component c is
    generic (g : integer := 5);
    port (a : in integer := 0; b : out integer);
  end component c;

  component leaf is
    port (x : in integer; y : out integer);
  end component leaf;

  signal s : integer := 4;
  signal o1, o2, o3 : integer;

  for one : c use entity work.leaf(a)
    generic map (g => g, h => 20) port map (x => a, z => open);
  for two, three : leaf use entity work.leaf(a);
begin
  one : c port map (s, o1);
  two : leaf port map (s, o2);
  three : leaf port map (s, o3);

  stim : process is
  begin
    wait for 1 ns;
    report integer'image(o1) & " " & integer'image(o2) & " " &
      integer'image(o3);
    s <= 5;
    wait for 1 ns;
    report integer'image(o1) & " " & integer'image(o2) & " " &
      integer'image(o3);
    wait;
  end process stim;
end architecture sim;

configuration whole of incremental_tb is
  for sim
    for one : c generic map (g => 6) port map (y => b, z => 2);
    end for;
    for two : leaf port map (z => x);
    end for;
    for three : leaf generic map (h => 0) port map (x => 9);
    end for;
  end for;
end configuration whole;
