-- The actuals of the parts of a port, also inside the elements of a
-- record or an array: a part with a static actual has its value from the
-- start, not from the first delta cycle (LRM 6.5.6.3).
--
-- std: 2008

library ieee;
use ieee.std_logic_1164.all;

package parts_pkg is
  type pair is record
    q : std_logic_vector(1 downto 0);
    n : integer range 0 to 9;
  end record;
  type rec is record
    d : std_logic_vector(3 downto 0);
    v : std_logic;
    k : integer;
    t : pair;
  end record;
  type recs is array (0 to 1) of rec;
end;

library ieee;
use ieee.std_logic_1164.all;
use work.parts_pkg.all;

entity e is
  port (i : in recs; w : in std_logic_vector(7 downto 0));
end;

architecture x of e is
begin
  process (i, w) begin
    for j in i'range loop
      report to_string(now / 1 ns) & " ns " & to_string(j) & " " &
        to_string(i(j).d) & " " &
        to_string(i(j).v) & " " & to_string(i(j).k) & " " &
        to_string(i(j).t.q) & " " & to_string(i(j).t.n) & " " &
        to_string(w);
    end loop;
  end process;
end;

library ieee;
use ieee.std_logic_1164.all;
use work.parts_pkg.all;

entity parts_tb is
end;

architecture sim of parts_tb is
  constant c : integer := 3;
  signal x : rec := ("0000", '0', 1, ("00", 0));
begin
  u : entity work.e port map (i(0).d => "0011", i(0).v => 'H',
    i(0).k => c * 2, i(0).t.q => (others => '1'), i(0).t.n => 5,
    i(1).d(3 downto 1) => "010", i(1).d(0) => x.v, i(1).v => x.v,
    i(1).k => x.k, i(1).t => ("10", 8), w(7 downto 4) => x"a",
    w(3) => '0', w(2 downto 0) => (others => '1'));
  x.v <= '1' after 1 ns;
end;
