-- Port types of the ports design.
library ieee;
use ieee.std_logic_1164.all;

package ports_pkg is
  type state_t is (red, amber, green);
  type flag_t is (off, on_t);
  type inner_t is record
    lo : std_logic_vector(1 downto 0);
    hi : std_logic;
  end record;
  type outer_t is record
    Deep : inner_t;
    cnt  : integer range 0 to 9;
  end record;
  type inners_t is array (0 to 1) of inner_t;
  type words_t is array (0 to 1) of std_logic_vector(2 downto 0);
end package;
