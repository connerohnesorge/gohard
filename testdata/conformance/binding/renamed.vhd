-- A configuration declaration may be the only place that binds the ports
-- of a component to those of an entity with other names. That there is no
-- default binding is no error of the design then.
--
-- std: 2008
-- top: renamed_cfg
-- ghdl-differs: GHDL reports the default binding also with a configuration

entity adder is
  port (x : in integer; z : out integer);
end entity adder;

architecture a of adder is
begin
  z <= x + 1;
end architecture a;

entity renamed_tb is
end entity renamed_tb;

architecture sim of renamed_tb is
  component adder is
    port (i : in integer; o : out integer);
  end component adder;
  signal i, o : integer := 0;
begin
  u : adder port map (i, o);

  stim : process is
  begin
    i <= 4;
    wait for 1 ns;
    report integer'image(o);
    wait;
  end process stim;
end architecture sim;

configuration renamed_cfg of renamed_tb is
  for sim
    for all : adder
      use entity work.adder port map (x => i, z => o);
    end for;
  end for;
end configuration renamed_cfg;
