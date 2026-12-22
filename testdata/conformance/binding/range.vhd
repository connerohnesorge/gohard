-- The rule of port ranges (LRM 14.3.5) holds between the component and
-- the entity of a binding indication.
--
-- std: 2008
-- nvc-differs: NVC checks the values only

entity leaf is
  port (x : in integer range 0 to 7);
end entity leaf;

architecture a of leaf is
begin
end architecture a;

entity range_tb is
end entity range_tb;

architecture sim of range_tb is
  component c is
    port (a : in integer range 0 to 15);
  end component c;

  signal s : integer range 0 to 15;

  for u : c use entity work.leaf(a) port map (x => a);
begin
  u : c port map (s);
end architecture sim;
