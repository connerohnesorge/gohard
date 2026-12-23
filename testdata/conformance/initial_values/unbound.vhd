-- The ports of a component without an entity are sources as well: they
-- have the defaults of the component.
--
-- std: 2008

entity unbound_tb is
end;

architecture sim of unbound_tb is
  component ram is
    generic (w : positive := 4; init : bit_vector := x"0000");
    port (
      a : in bit;
      q : out bit_vector(w - 1 downto 0) := (0 => '1', others => '0');
      n : out integer
    );
  end component;
  for u : ram use open;
  signal a : bit;
  signal q : bit_vector(6 downto 0) := (others => '1');
  signal n : integer := 4;
begin
  u : ram generic map (w => 3 + 4) port map (a => a or '1', q => q, n => n);
  process begin
    report to_string(q) & " " & to_string(n);
    wait for 1 ns;
    assert q = "0000001" and n = integer'low;
    wait;
  end process;
end;
