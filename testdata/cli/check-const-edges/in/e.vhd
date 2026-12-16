package p is
  constant b : boolean := 1.0e200 ** 2 > 0.0;
  constant z : boolean := 0.0 ** (-1) = 0.0;
  constant q2 : integer := time'low / (-1 fs);
  constant hi : integer_vector(integer'high to integer'high) := (integer'high => 1);
  constant r : bit_vector := bit_vector'("110") rol integer'low;
  constant v : bit_vector(3 downto 2) := "10";
  constant cat : bit_vector := bit_vector'(0 to -1 => '0') & v;
  constant ok1 : bit_vector(1 to cat'left) := "";
  type color is (red, green, blue);
  type ac is array (color range <>) of bit;
  type an is array (natural range <>) of bit;
  constant x : ac(green to blue) := "10";
  constant y : an := an(x);
  constant ok2 : bit_vector(1 to y'left) := "";
  constant ok3 : bit := y(1);
  constant ok4 : bit_vector(1 to cat'right) := "1";
end package;
