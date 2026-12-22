-- One driver for each element, from different processes: this is right.
entity top is
  port (a, b : in bit; q : out bit_vector(1 downto 0));
end entity;

architecture rtl of top is
  signal s : bit_vector(1 downto 0);
begin
  s(0) <= a;
  s(1) <= b;
  q <= s;
end architecture;
