entity leaf is
  port (p : in integer range 0 to 7; q : out integer range 0 to 7);
end entity leaf;

architecture rtl of leaf is
begin
  q <= p;
end architecture rtl;

entity top is
  port (n : in integer range 0 to 15; o : out integer range 0 to 7);
end entity top;

architecture rtl of top is
begin
  u : entity work.leaf port map (p => n, q => o);
end architecture rtl;
