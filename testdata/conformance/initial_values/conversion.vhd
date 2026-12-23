-- A conversion in a port map has no delta cycle at time 0: the converted
-- default is there from the start.
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

package p is
  function tri (x : integer) return integer;
end;

package body p is
  function tri (x : integer) return integer is
  begin
    if x > 1000 or x < 0 then
      return 0;
    end if;
    return 3 * x;
  end;
end;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity e is
  port (a : out unsigned(1 downto 0) := "10"; b : out integer := 6; c
    : out integer := 7; d : in integer; x : out integer := 1);
end;

architecture x of e is
begin
  process (d) begin
    report "in d " & to_string(d);
  end process;
  x <= 2;
end;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.p.all;

entity conversion_tb is
end;

architecture sim of conversion_tb is
  signal a : std_logic_vector(1 downto 0) := "11";
  signal b : integer := 100;
  signal c : real := 100.0;
  signal d : integer := 5;
  signal x : integer := 11;
begin
  u : entity work.e port map (std_logic_vector(a) => a, tri(b) => b,
    real(c) => c, d => tri(d), tri(x) => x);
  process (a, b, c, x) begin
    report "out " & to_string(a) & " " & to_string(b) & " " &
      to_string(integer(c)) & " " & to_string(x);
  end process;
end;
