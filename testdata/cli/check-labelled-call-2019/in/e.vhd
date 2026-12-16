entity e is end;
architecture a of e is
  procedure display generic (type t) (x : t) is begin report "shown"; end procedure;
  signal y : integer := 3;
begin
  l: display generic map (integer)(y);
end architecture;
