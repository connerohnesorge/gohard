-- An inout port of a component without an entity is a source of its
-- actual also if the port map converts it: the converted default of the
-- port. Nothing reads what the actual is converted to.
--
-- std: 2008
-- nvc-differs: warns about the missing entity
-- ghdl-differs: warns about the missing entity

library ieee;
use ieee.std_logic_1164.all;

entity unbound_convert_tb is
end;

architecture sim of unbound_convert_tb is
  function to_real (s : std_logic) return real is
  begin
    if s = '1' then
      return 1.0;
    end if;
    return 0.0;
  end;

  function to_logic (r : real) return std_logic is
  begin
    if r > 0.5 then
      return '1';
    end if;
    return '0';
  end;

  component pad is
    port (a : inout real; b : inout real := 1.0; i : inout integer);
  end component;

  signal s : std_logic_vector(1 downto 0);
  signal r : real;
begin
  u : pad port map (to_logic(a) => to_real(s(1)),
    to_logic(b) => to_real(s(0)), real(i) => integer(r));

  s <= "ZZ", "10" after 2 ns, "ZZ" after 4 ns, "01" after 6 ns;

  process (s, r) begin
    report to_string(s) & " " & to_string(now) & " " &
      boolean'image(r = real(integer'low));
  end process;
end;
