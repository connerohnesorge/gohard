-- Directives of many forms on one small design, for the formal
-- section of tools/oracle: GHDL and SymbiYosys decide them as well.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity directives is
  port (
    clk  : in  std_logic;
    rst  : in  std_logic;
    a    : in  std_logic;
    b    : in  std_logic;
    full : out std_logic
  );
end entity directives;

architecture rtl of directives is
  signal n    : unsigned(2 downto 0) := "000";
  signal past : std_logic_vector(3 downto 0) := "0000";

  default clock is rising_edge(clk);
begin
  full <= '1' when n = 5 else '0';

  process (clk)
  begin
    if rising_edge(clk) then
      if rst = '1' then
        n    <= "000";
        past <= "0000";
      else
        past <= past(2 downto 0) & a;
        if a = '1' and n < 5 then
          n <= n + 1;
        elsif b = '1' and n > 0 then
          n <= n - 1;
        end if;
      end if;
    end if;
  end process;

  bounded    : assert always n <= 5;
  below      : assert always n <= 4;
  never_six  : assert never {n = 6};
  never_two  : assert never {n = 2; n = 2; n = 1};
  delay      : assert always (a = '1' -> next past(0) = '1')
    abort rst = '1';
  delay_raw  : assert always (a = '1' -> next past(0) = '1');
  delay3     : assert always (a = '1' -> next[3] (past(2) = '1'))
    abort rst = '1';
  all_past   : assert always (a = '1' ->
    next_a[1 to 3] (past /= "0000")) abort rst = '1';
  all_zero   : assert always (a = '1' ->
    next_a[1 to 2] (past(0) = '1')) abort rst = '1';
  some_past  : assert always (a = '1' ->
    next_e[1 to 3] (past(1) = '1')) abort rst = '1';
  some_later : assert always (a = '1' ->
    next_e[2 to 3] (past(0) = '1')) abort rst = '1';
  hold_until : assert always (n = 5 -> (n = 5 until b = '1'))
    abort rst = '1';
  hold_short : assert always (n = 5 -> (n = 5 until a = '1'))
    abort rst = '1';
  before_w   : assert always (n = 1 -> (n /= 3 until n = 2));
  suffix     : assert always ({a = '1'; a = '1'} |-> past(0) = '1')
    abort rst = '1';
  suffix_n   : assert always ({a = '1'; a = '1'} |=>
    {past(1 downto 0) = "11"}) abort rst = '1';
  suffix_bad : assert always ({a = '1'[*3]} |=> {n = 5})
    abort rst = '1';
  event      : assert always (n = 4 -> next_event(n = 5)(a = '0'));

  fills      : cover {n = 0; n = 1; n = 2; n = 3; n = 4; n = 5};
  jumps      : cover {n = 0; n = 2};
  repeats    : cover {(n = 5)[*3]; n = 4};
  gap        : cover {past = "1001"};
end architecture rtl;
