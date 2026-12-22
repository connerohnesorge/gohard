-- The formal of an association converts what the port drives, with a type
-- conversion or a function (LRM 6.5.7.1). GHDL and NVC convert in the
-- same delta cycle, gohard in the next one, so the case shows the values
-- after it.
--
-- std: 2008

entity source is
  port (
    r : out real := 1.0;
    i : out integer := 1;
    b : out bit_vector(1 downto 0) := "01"
  );
end entity source;

architecture a of source is
begin
  r <= 2.6 after 1 ns, -2.4 after 2 ns;
  i <= 5 after 1 ns, -7 after 2 ns;
  b <= "11" after 1 ns, "10" after 2 ns;
end architecture a;

entity conversion_formal_tb is
end entity conversion_formal_tb;

architecture sim of conversion_formal_tb is
  type pair is array (0 to 1) of integer;

  function twice (x : integer) return integer is
  begin
    return 2 * x;
  end function twice;

  function flip (x : bit_vector(1 downto 0)) return bit_vector is
  begin
    return not x;
  end function flip;

  signal n : integer := 0;
  signal p : pair := (others => 0);
  signal v : bit_vector(1 downto 0);
begin
  dut : entity work.source
    port map (integer(r) => n, twice(i) => p(1), flip(b) => v);

  show : process is
  begin
    for i in 0 to 2 loop
      wait for 500 ps;
      report "n = " & integer'image(n) & ", p(1) = " &
        integer'image(p(1)) & ", v = " & to_string(v);
      wait for 500 ps;
    end loop;
    wait;
  end process show;
end architecture sim;
