-- A default that is written is a value of the port that lenient analysis
-- checks from time 0 on, unlike the leftmost value of the type.
--
-- std: 2008
-- lenient: true
-- nvc-differs: NVC never checks the value
-- ghdl-differs: GHDL does not elaborate the association

entity leaf is
  port (o : out integer; r : out integer := -7);
end entity leaf;

architecture a of leaf is
begin
end architecture a;

entity lenient_default_tb is
end entity lenient_default_tb;

architecture sim of lenient_default_tb is
  signal o, r : natural;
begin
  dut : entity work.leaf port map (o, r);
end architecture sim;
