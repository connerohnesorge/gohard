-- Every operator of numeric_std and of the integers on signals.
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    a, b   : in  std_ulogic_vector(6 downto 0);
    c      : in  std_ulogic_vector(3 downto 0);
    n      : in  natural range 0 to 9;
    i      : in  integer range -20 to 20;
    s      : in  std_ulogic;
    uadd   : out unsigned(6 downto 0);
    usub   : out unsigned(6 downto 0);
    umul   : out unsigned(10 downto 0);
    udiv   : out unsigned(6 downto 0);
    urem   : out unsigned(3 downto 0);
    umod   : out unsigned(3 downto 0);
    sadd   : out signed(6 downto 0);
    ssub   : out signed(6 downto 0);
    smul   : out signed(10 downto 0);
    sdiv   : out signed(6 downto 0);
    srem   : out signed(3 downto 0);
    smod   : out signed(3 downto 0);
    sneg   : out signed(6 downto 0);
    sabs   : out signed(6 downto 0);
    ucmp   : out std_ulogic_vector(5 downto 0);
    scmp   : out std_ulogic_vector(5 downto 0);
    mixed  : out std_ulogic_vector(5 downto 0);
    minmax : out unsigned(6 downto 0);
    sminm  : out signed(6 downto 0);
    shl    : out unsigned(6 downto 0);
    shr    : out unsigned(6 downto 0);
    sar    : out signed(6 downto 0);
    rotl   : out unsigned(6 downto 0);
    rotr   : out unsigned(6 downto 0);
    oshl   : out unsigned(6 downto 0);
    osra   : out signed(6 downto 0);
    oslv   : out std_ulogic_vector(6 downto 0);
    ureszu : out unsigned(8 downto 0);
    uresz  : out unsigned(3 downto 0);
    sresz  : out signed(8 downto 0);
    sreszd : out signed(3 downto 0);
    logic  : out std_ulogic_vector(6 downto 0);
    logic2 : out std_ulogic_vector(6 downto 0);
    red    : out std_ulogic_vector(5 downto 0);
    iadd   : out integer range -40 to 40;
    isub   : out integer range -40 to 40;
    imul   : out integer range -400 to 400;
    idiv   : out integer range -20 to 20;
    irem   : out integer range -20 to 20;
    imod   : out integer range -20 to 20;
    iabs   : out natural range 0 to 20;
    ipow   : out natural range 1 to 512;
    isq    : out natural range 0 to 400;
    icmp   : out std_ulogic_vector(5 downto 0);
    conv   : out std_ulogic_vector(6 downto 0);
    convs  : out signed(5 downto 0);
    convi  : out integer range -64 to 63;
    convn  : out natural range 0 to 127;
    ucmpi  : out std_ulogic_vector(3 downto 0);
    uaddi  : out unsigned(6 downto 0);
    saddi  : out signed(6 downto 0);
    matcheq : out std_ulogic;
    stdm   : out std_ulogic
  );
end entity;

architecture rtl of top is
  function b2s (x : boolean) return std_ulogic is
  begin
    if x then
      return '1';
    end if;
    return '0';
  end function;
  signal ua, ub : unsigned(6 downto 0);
  signal sa, sb : signed(6 downto 0);
  signal uc     : unsigned(3 downto 0);
  signal sc     : signed(3 downto 0);
begin
  ua <= unsigned(a);
  ub <= unsigned(b);
  sa <= signed(a);
  sb <= signed(b);
  uc <= unsigned(c);
  sc <= signed(c);
  uadd <= ua + ub;
  usub <= ua - uc;
  umul <= ua * uc;
  udiv <= ua / uc when uc /= 0 else (others => '0');
  urem <= ua rem uc when uc /= 0 else (others => '0');
  umod <= ua mod uc when uc /= 0 else (others => '0');
  sadd <= sa + sc;
  ssub <= sa - sb;
  smul <= sa * sc;
  sdiv <= sa / sc when sc /= 0 else (others => '0');
  srem <= sa rem sc when sc /= 0 else (others => '0');
  smod <= sa mod sc when sc /= 0 else (others => '0');
  sneg <= -sa;
  sabs <= abs sa;
  ucmp <= b2s(ua = ub) & b2s(ua /= uc) & b2s(ua < uc) & b2s(ua <= ub)
    & b2s(ua > ub) & b2s(ua >= uc);
  scmp <= b2s(sa = sb) & b2s(sa /= sc) & b2s(sa < sc) & b2s(sa <= sb)
    & b2s(sa > sb) & b2s(sa >= sc);
  mixed <= b2s(ua = n) & b2s(sa /= i) & b2s(ua < n) & b2s(i <= sb)
    & b2s(sa > i) & b2s(n >= ub);
  minmax <= maximum(ua, ub) when s = '1' else minimum(ua, ub);
  sminm <= maximum(sa, sb) when s = '1' else minimum(sa, sb);
  shl <= shift_left(ua, to_integer(uc));
  shr <= shift_right(ua, to_integer(uc));
  sar <= shift_right(sa, to_integer(uc));
  rotl <= rotate_left(ua, to_integer(uc));
  rotr <= rotate_right(ua, to_integer(uc));
  oshl <= ua sll i;
  osra <= sa sra n;
  oslv <= a ror n;
  ureszu <= resize(ua, 9);
  uresz <= resize(ua, 4);
  sresz <= resize(sa, 9);
  sreszd <= resize(sa, 4);
  logic <= (a and b) or (a xor not b);
  logic2 <= (a nand b) xnor ((s and a) nor b);
  red <= (and a) & (or a) & (xor a) & (nand b) & (nor b) & (xnor b);
  iadd <= i + n;
  isub <= n - i;
  imul <= i * (n + 1);
  idiv <= i / (n + 1);
  irem <= i rem (n + 1);
  imod <= i mod (n + 1);
  iabs <= abs i;
  ipow <= 2 ** n;
  isq <= i ** 2;
  icmp <= b2s(i = n) & b2s(i /= n) & b2s(i < n) & b2s(i <= n)
    & b2s(i > n) & b2s(i >= n);
  conv <= std_ulogic_vector(to_unsigned(n, 7));
  convs <= to_signed(i, 6);
  convi <= to_integer(sa);
  convn <= to_integer(ua);
  ucmpi <= b2s(ua > 100) & b2s(uc < 20) & b2s(sa < -3) & b2s(sc > -100);
  uaddi <= ua + n + 1;
  saddi <= sa - i;
  matcheq <= a ?= b;
  stdm <= '1' when std_match(a, "1--0--1") else '0';
end architecture;
