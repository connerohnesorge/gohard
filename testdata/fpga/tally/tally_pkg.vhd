-- Types of the tally design.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

package tally_pkg is
  type mode_t is (idle, counting, done);
  type lane_t is record
    count : unsigned(3 downto 0);
    full  : std_logic;
  end record;
  type lanes_t is array (natural range <>) of lane_t;
  function parity(v : std_logic_vector) return std_logic;
end package;

package body tally_pkg is
  function parity(v : std_logic_vector) return std_logic is
    variable p : std_logic := '0';
  begin
    for i in v'range loop
      p := p xor v(i);
    end loop;
    return p;
  end function;
end package body;
