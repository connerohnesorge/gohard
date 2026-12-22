-- One port of each kind a top level can have. Synthesis flattens them
-- to vectors of bits; tools/oracle records the names and widths Yosys
-- gives them (#88).
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.ports_pkg.all;

entity Ports is
  generic (N : positive := 4);
  port (
    Clk     : in    std_logic;
    Down    : in    std_logic_vector(N - 1 downto 0);
    Up      : in    std_logic_vector(3 to 7);
    Single  : in    std_logic_vector(0 downto 0);
    Uns     : in    unsigned(4 downto 1);
    Bool    : in    boolean;
    Bitv    : in    bit_vector(1 downto 0);
    Nat     : in    natural range 0 to 5;
    Neg     : in    integer range -3 to 3;
    Int     : in    integer;
    State   : in    state_t;
    Flag    : in    flag_t;
    Rec     : in    outer_t;
    Words   : in    words_t;
    Recs    : in    inners_t;
    Pad     : inout std_logic;
    Q       : out   std_logic_vector(7 downto 0);
    R_out   : out   outer_t;
    W_out   : out   words_t
  );
end entity;

architecture rtl of Ports is
begin
  process (Clk)
  begin
    if rising_edge(Clk) then
      Q(0) <= (xor Down) xor (xor Up) xor Single(0) xor (xor Uns);
      Q(1) <= '1' when Bool else to_stdulogic(xor Bitv);
      Q(2) <= '1' when Nat = 3 else '0';
      Q(3) <= '1' when Neg < 0 else '0';
      Q(4) <= '1' when Int = 77 else '0';
      Q(5) <= '1' when State = amber or Flag = on_t else '0';
      Q(6) <= Pad;
      Q(7) <= Rec.Deep.hi xor Recs(0).hi xor Recs(1).lo(0);
      R_out <= Rec;
      W_out <= Words;
    end if;
  end process;
  Pad <= Down(0) when Single(0) = '1' else 'Z';
end architecture;
