-- One aggregate for several arrays has the bounds of each of them.
--
-- std: 2008

entity lengths_tb is
end entity lengths_tb;

architecture sim of lengths_tb is
  type words is array (natural range <>) of bit_vector;
  type rec is record
    a : bit;
    b : bit_vector(63 downto 0);
    c : bit_vector(31 downto 0);
    d : words(0 to 1)(3 downto 0);
    e : words(0 to 4)(7 downto 0);
  end record;
  constant k : rec := (a => '0', b | c => (others => '1'),
    others => (others => (0 => '1', others => '0')));
  signal s : rec := k;
begin
  stim : process is
    variable v : rec;
  begin
    v := (a => '1', d | e => (others => (others => '1')),
      others => (2 downto 1 => '1', others => '0'));
    s <= v;
    wait for 1 ns;
    report "k " & to_hstring(k.b) & " " & to_hstring(k.c) & " " &
      to_string(k.d(1)) & " " & to_string(k.e(4));
    report "s " & to_hstring(s.b) & " " & to_hstring(s.c) & " " &
      to_string(s.d(1)) & " " & to_string(s.e(4));
    report "lengths " & integer'image(s.c'length) & " " &
      integer'image(s.d'length) & " " & integer'image(s.e'length);
    wait;
  end process stim;
end architecture sim;
