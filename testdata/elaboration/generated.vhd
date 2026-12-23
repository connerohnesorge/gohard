-- Each pass of a generate loop drives the same signal.
entity top is
  port (a : in bit_vector(1 downto 0); q : out bit);
end entity;

architecture rtl of top is
  signal s : bit;
begin
  g : for i in a'range generate
    s <= a(i);
  end generate;
  q <= s;
end architecture;
