-- Two processes drive a signal of an unresolved type.
entity top is
  port (a, b : in bit; q : out bit);
end entity;

architecture rtl of top is
  signal s : bit;
begin
  process (a)
  begin
    s <= a;
  end process;

  process (b)
  begin
    s <= b;
  end process;

  q <= s;
end architecture;
