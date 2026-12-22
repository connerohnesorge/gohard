-- As incompatible.vhd, with a range that depends on a generic: only the
-- elaborated instance shows that "small" is an error and "large" is not.
--
-- std: 2008
-- nvc-differs: NVC accepts the association and never checks a value

entity leaf is
  generic (max : natural);
  port (p : in integer range 0 to max);
end entity leaf;

architecture a of leaf is
begin
end architecture a;

entity incompatible_generic_tb is
end entity incompatible_generic_tb;

architecture sim of incompatible_generic_tb is
  signal n : integer range 0 to 15 := 0;
begin
  large : entity work.leaf generic map (max => 15) port map (p => n);
  small : entity work.leaf generic map (max => 14) port map (p => n);
end architecture sim;
