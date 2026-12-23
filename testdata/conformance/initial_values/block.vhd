-- The ports and generics of a block start like those of an entity.
--
-- std: 2008

entity block_tb is
end;

architecture sim of block_tb is
  signal a, b, d : integer := 100;
  signal v : bit_vector(3 downto 0) := "0110";
begin
  k : block
    generic (g : integer := 2; h : integer);
    generic map (h => 7);
    port (x : in integer; y : out integer := 5; z : out integer := 55; w
      : in bit_vector(1 downto 0); q : in integer := 9);
    port map (x => a, y => b, z => d, w => v(2 downto 1));
  begin
    y <= x + g + h after 1 ns;
    process (x, y, z, w, q) begin
      report "in " & to_string(x) & " " & to_string(y) & " " &
        to_string(z) & " " & to_string(w) & " " & to_string(q);
    end process;
  end block;
  a <= 3 after 2 ns;
  process (a, b, d) begin
    report "out " & to_string(a) & " " & to_string(b) & " " &
      to_string(d);
  end process;
end;
