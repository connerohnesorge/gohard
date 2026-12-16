package pk is
  procedure q;
end package;

package body pk is
  procedure q is begin report "q called"; end procedure;
end package body;

entity e is end;

architecture a of e is
  procedure p is begin report "p called"; end procedure;
begin
  check: p;
  other: work.pk.q;
end architecture;
