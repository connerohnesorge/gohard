-- Two outputs that a binding indication associates with one port of the
-- component are two sources of it (LRM 6.4.2.3).
--
-- std: 2008

entity leaf is
  port (x, y : out bit);
end entity leaf;

architecture a of leaf is
begin
  x <= '1';
  y <= '0';
end architecture a;

entity sources_tb is
end entity sources_tb;

architecture sim of sources_tb is
  component c is
    port (o : out bit);
  end component c;

  signal s : bit;

  for all : c use entity work.leaf(a) port map (x => o, y => o);
begin
  u : c port map (s);
end architecture sim;
