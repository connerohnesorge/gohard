-- Two instances drive a signal of an unresolved type through their ports.
entity drv is
  port (d : in bit; q : out bit);
end entity;

architecture rtl of drv is
begin
  q <= d;
end architecture;

entity top is
  port (a, b : in bit; q : out bit);
end entity;

architecture rtl of top is
  signal s : bit;
begin
  u0 : entity work.drv port map (d => a, q => s);
  u1 : entity work.drv port map (d => b, q => s);
  q <= s;
end architecture;
