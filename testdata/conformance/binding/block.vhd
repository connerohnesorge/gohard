-- Component configurations in the block configurations of a generate
-- statement and a block, for each its own binding, with an actual of the
-- block they configure.
--
-- std: 2008
-- top: whole
-- nvc-differs: NVC does not see the names of the block

entity leaf is
  port (x : in integer; y : out integer);
end entity leaf;

architecture inc of leaf is
begin
  y <= x + 1;
end architecture inc;

architecture dbl of leaf is
begin
  y <= x * 2;
end architecture dbl;

entity block_tb is
end entity block_tb;

architecture sim of block_tb is
  component c is
    port (p, q : in integer := 0; r : out integer);
  end component c;

  type int_vector is array (natural range <>) of integer;

  signal o : int_vector(0 to 4);
  signal s : integer := 3;
begin
  g : for i in 0 to 2 generate
    u : c port map (s, i, o(i));
  end generate g;

  k : block is
    signal z : integer := 50;
  begin
    z <= 60 after 1 ns;
    u : c port map (s, 10, o(3));
    v : c port map (s, 20, o(4));
  end block k;

  stim : process is
  begin
    wait for 500 ps;
    for i in o'range loop
      report "o(" & integer'image(i) & ") = " & integer'image(o(i));
    end loop;
    wait for 1 ns;
    report "o(4) = " & integer'image(o(4));
    wait;
  end process stim;
end architecture sim;

configuration whole of block_tb is
  for sim
    for g(0)
      for u : c use entity work.leaf(inc) port map (x => p, y => r);
      end for;
    end for;
    for g(1 to 2)
      for all : c use entity work.leaf(dbl) port map (x => q, y => r);
      end for;
    end for;
    for k
      for v : c use entity work.leaf(inc) port map (x => z, y => r);
      end for;
      for others : c use entity work.leaf(dbl) port map (x => q, y => r);
      end for;
    end for;
  end for;
end configuration whole;
