-- The port map of a configuration specification associates the ports of
-- the entity with those of the component (LRM 7.3.2.1): by name, in
-- order, "open", with a generic and with a signal of the architecture. A
-- port or generic that an explicit map leaves out has its default, not the
-- value of the component's port or generic of the same name.
--
-- std: 2008

entity leaf is
  generic (g : integer := 1; h : integer := 2);
  port (x : in integer := -1; y : out integer; z : in integer := 3);
end entity leaf;

architecture a of leaf is
begin
  y <= x * 100 + z * 10 + g + h;
end architecture a;

entity specification_tb is
end entity specification_tb;

architecture sim of specification_tb is
  component c is
    generic (g : integer := 5);
    port (a : in integer := 0; z : in integer := 0; b : out integer);
  end component c;

  signal s, t : integer := 4;
  signal o1, o2, o3, o4, o5 : integer;

  for by_name : c use entity work.leaf(a) port map (z => a, x => z, y => b);
  for in_order : c use entity work.leaf(a) port map (a, b, z);
  for left_out : c use entity work.leaf(a) generic map (h => 7)
    port map (y => b, x => open);
  for local : c use entity work.leaf(a) generic map (g => g + 1, h => 0)
    port map (y => b, x => t, z => g);
  for others : c use entity work.leaf(a) port map (x => a, y => b, z => 6);
begin
  by_name : c port map (s, 1, o1);
  in_order : c port map (s, 1, o2);
  left_out : c port map (s, 1, o3);
  local : c generic map (8) port map (s, 1, o4);
  rest : c port map (s, 1, o5);

  stim : process is
  begin
    for i in 1 to 2 loop
      wait for 1 ns;
      report integer'image(o1) & " " & integer'image(o2) & " " &
        integer'image(o3) & " " & integer'image(o4) & " " &
        integer'image(o5);
      s <= 5;
      t <= 6;
    end loop;
    wait;
  end process stim;
end architecture sim;
