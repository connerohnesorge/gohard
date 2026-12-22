-- Loops, jumps, functions, procedures, aliases and aggregates.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

package flow_pkg is
  type op_t is (nop, load, store, jump, halt);
  type req_t is record
    op   : op_t;
    addr : unsigned(3 downto 0);
    tag  : std_ulogic;
  end record;
  type req_arr is array (natural range <>) of req_t;
  function ones (v : std_ulogic_vector) return natural;
  procedure split (v : in std_ulogic_vector; hi, lo : out std_ulogic_vector);
end package;

package body flow_pkg is
  function ones (v : std_ulogic_vector) return natural is
    variable n : natural range 0 to v'length := 0;
  begin
    for i in v'range loop
      if v(i) = '1' then
        n := n + 1;
      end if;
    end loop;
    return n;
  end function;

  procedure split (v : in std_ulogic_vector;
    hi, lo : out std_ulogic_vector) is
    alias w : std_ulogic_vector(v'length - 1 downto 0) is v;
  begin
    hi := w(w'high downto lo'length);
    lo := w(lo'length - 1 downto 0);
  end procedure;
end package body;

library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.flow_pkg.all;

entity flow is
  port (
    clk, rst : in  std_ulogic;
    req      : in  req_t;
    d        : in  std_ulogic_vector(7 downto 0);
    lz       : out natural range 0 to 8;
    pop      : out natural range 0 to 8;
    first    : out std_ulogic_vector(0 to 7);
    skip     : out std_ulogic_vector(7 downto 0);
    q        : out req_arr(0 to 2);
    sel      : out std_ulogic_vector(3 downto 0);
    dyn      : out std_ulogic_vector(3 downto 0);
    hi       : out std_ulogic_vector(2 downto 0);
    lo       : out std_ulogic_vector(4 downto 0);
    code     : out op_t;
    pos      : out natural range 0 to 7;
    acc      : out unsigned(7 downto 0)
  );
end entity;

architecture rtl of flow is
  signal pipe : req_arr(0 to 2);
  alias  last : req_t is pipe(2);

  procedure step (signal s : inout req_arr; r : req_t) is
  begin
    s(1 to 2) <= s(0 to 1);
    s(0) <= r;
  end procedure;

  -- Returns from the middle of a loop.
  function lead (v : std_ulogic_vector(7 downto 0)) return natural is
  begin
    for i in 0 to 7 loop
      if v(7 - i) = '1' then
        return i;
      end if;
    end loop;
    return 8;
  end function;
begin
  lz  <= lead(d);
  pop <= ones(d);

  search : process (all)
    variable f : std_ulogic_vector(0 to 7);
  begin
    f := (others => '0');
    for i in f'range loop
      next when d(i) = '0';
      f(i) := '1';
      exit;
    end loop;
    first <= f;
    skip <= (0 => '1', 7 downto 6 => d(1), others => req.tag);
    outer : for i in 0 to 1 loop
      for j in 0 to 3 loop
        next outer when d(4 * i + j) = '1';
        exit outer when i = 1 and j = 2;
        skip(4 * i + j) <= '0';
      end loop;
    end loop;
  end process;

  process (clk)
    variable a : unsigned(7 downto 0) := x"00";
  begin
    if rising_edge(clk) then
      if rst = '1' then
        pipe <= (others => (nop, "0000", '0'));
        a := (others => '0');
      else
        step(pipe, req);
        case req.op is
          when load | store => a := a + unsigned(d);
          when jump => a := a(6 downto 0) & a(7);
          when others => null;
        end case;
      end if;
      acc <= a;
    end if;
  end process;
  q <= pipe;

  with req.addr select sel <=
    d(3 downto 0) when "0000",
    d(7 downto 4) when "0001" | "0010",
    "1010" when "0011",
    (others => req.tag) when others;

  process (all)
    variable h : std_ulogic_vector(2 downto 0);
    variable l : std_ulogic_vector(4 downto 0);
    variable k : natural range 0 to 4;
  begin
    split(d, h, l);
    hi <= h;
    lo <= l;
    k := to_integer(req.addr(1 downto 0));
    dyn <= d(k + 3 downto k);
    dyn(k) <= req.tag;
    code <= op_t'succ(req.op) when req.op /= halt else op_t'low;
    pos <= op_t'pos(last.op) + 1;
  end process;
end architecture;
