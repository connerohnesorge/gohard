-- Block configurations inside each other, with an index: the actuals of
-- a generic map are expressions of the generics of the component, also
-- without the name of the formal.
--
-- std: 2008
-- top: nested_cfg
-- nvc-differs: NVC uses the first block configuration for every index

entity leaf is
  generic (w : natural := 3; tag : string := "none");
  port (a : in integer := -1; b : out integer := w * 10);
end;

architecture one of leaf is
begin
  process (a) begin
    report tag & " one w=" & integer'image(w) & " a=" &
      integer'image(a) & " b=" & integer'image(b);
  end process;
end;

architecture two of leaf is
begin
  process (a) begin
    report tag & " two w=" & integer'image(w) & " a=" &
      integer'image(a) & " b=" & integer'image(b);
  end process;
end;

entity mid is
  generic (g : natural := 2);
  port (x : in integer);
end;

architecture rtl of mid is
  component c is
    generic (n : natural := 7);
    port (p : in integer; q : out integer);
  end component;
  type ints is array (natural range <>) of integer;
  signal q : ints(0 to 3) := (others => 9);
begin
  gen : for i in 0 to 3 generate
    u : c generic map (n => i + g) port map (p => x, q => q(i));
  end generate;
  b : block is
    signal t : integer := 77;
  begin
    v : c port map (x, t);
    process begin
      report "outside " & integer'image(t);
      wait;
    end process;
  end block;
  process begin
    report "outside " & integer'image(q(0)) & " " & integer'image(q(1)) &
      " " & integer'image(q(2)) & " " & integer'image(q(3));
    wait;
  end process;
end;

entity nested_tb is
end;

architecture sim of nested_tb is
  component mid is
    generic (g : natural := 2);
    port (x : in integer);
  end component;
  signal x : integer := 1;
begin
  m : mid generic map (3) port map (x);
  x <= 5 after 20 ns;
end;

configuration nested_cfg of nested_tb is
  for sim
    for m : mid use entity work.mid(rtl) generic map (g + 1);
      for rtl
        for gen (0)
          for u : c use entity work.leaf(one)
            generic map (w => n, tag => "g0") port map (a => p, b => q);
          end for;
        end for;
        for gen (1 to 2)
          for u : c use entity work.leaf(two)
            generic map (n + 1, "g12") port map (p, q);
          end for;
        end for;
        for gen (3)
          for all : c use entity work.leaf(one)
            generic map (w => 2 * n) port map (b => q);
          end for;
        end for;
        for b
          for v : c use entity work.leaf(one)
            generic map (tag => "blk") port map (b => q, a => p);
          end for;
        end for;
      end for;
    end for;
  end for;
end;
