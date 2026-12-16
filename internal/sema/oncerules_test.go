package sema

import "testing"

// TestRecordAggregateElements: a record aggregate gives every element
// one value (LRM 9.3.3.2, #127).
func TestRecordAggregateElements(t *testing.T) {
	checkMarked(t, []markedCase{{name: "records", std: "2008", src: `
package p is
  type rec is record a, b : integer; end record;
  type none is array (natural range <>) of rec;
  constant c1 : rec := (a => 1);                 --E
  constant c2 : rec := (a => 1, a => 2, b => 3); --E
  constant c3 : rec := (1, 2, 3);                --E
  constant c4 : rec := (1, a => 2);              --E
  constant c5 : rec := (a | a => 1, b => 2);     --E
  constant c6 : none(0 to 1) := ((1, 2), (b => 1)); --E
  constant o1 : rec := (1, 2);
  constant o2 : rec := (1, b => 2);
  constant o3 : rec := (b => 1, a => 2);
  constant o4 : rec := (a | b => 1);
  constant o5 : rec := (b => 1, others => 2);
  constant o6 : rec := (others => 2);
  constant o7 : none(0 to 1) := (others => (others => 0));
end package;
`}})
}

// TestFormalOnce: every formal, and every element of one associated
// individually, has at most one actual (LRM 6.5.7.1, #128).
func TestFormalOnce(t *testing.T) {
	checkMarked(t, []markedCase{{name: "once", std: "2008", src: `
entity sub is
  port (x : in bit_vector(0 to 3); y : in bit := '0');
end;
architecture a of sub is begin end;
entity top is end;
architecture a of top is
  type rec is record f, g : bit; end record;
  signal s : bit_vector(0 to 3);
  signal b : bit;
  signal i : integer;
  constant k : natural := 1;
  function g(x : integer; y : integer := 0) return integer is
  begin return x; end;
  function h(x : integer; y : integer := 0) return integer is
  begin return x; end;
  function h(z, x : integer; w : integer := 0) return integer is
  begin return x; end;
  procedure q(v : bit_vector(0 to 1)) is begin end;
  procedure r(v : rec) is begin end;
begin
  i <= g(1, x => 2);       --E
  i <= g(x => 1, x => 2);  --E
  i <= g(1, y => 2);
  i <= h(1, x => 2);
  q(v(0) => b, v(1) => b);
  q(v(0) => b, v(0) => b); --E
  q(v => "00", v(0) => b); --E
  r(v.f => b, v.g => b);
  r(v.f => b, v.f => b);   --E
  u1: entity work.sub port map (x => s, x(0) => s(0), y => b); --E
  u2: entity work.sub port map (x(0) => s(0), x(0) => s(1), y => b); --E
  u3: entity work.sub port map (x(0) => s(0), x => s, y => b); --E
  u4: entity work.sub port map (x(0 to 2) => s(0 to 2), x(2) => b, --E
    x(3) => b);
  u5: entity work.sub port map (x(k) => s(0), x(k) => b); --E
  u6: entity work.sub port map (x(0) => b, x(1 to 2) => s(1 to 2),
    x(3) => b);
  u7: entity work.sub port map (s, x => s);                --E
end;
`}})
}

// TestActualObject: a signal parameter takes a signal name and a
// variable parameter a variable name (LRM 4.2.2.2, 4.2.2.3, #133).
func TestActualObject(t *testing.T) {
	checkMarked(t, []markedCase{{name: "actuals", std: "2008", src: `
entity e is end;
architecture a of e is
  type ptr is access integer;
  type rec is record f : integer; end record;
  type rptr is access rec;
  type arr is array (0 to 1) of integer;
  signal x : integer;
  signal ax : arr;
  signal clk : bit;
  alias xa : integer is x;
  function mk return rec is begin return (f => 1); end;
  procedure p(signal s : in integer) is begin end;
  procedure po(signal s : out integer) is begin end;
  procedure pb(signal s : in boolean) is begin end;
  procedure pk(signal s : in bit) is begin end;
  procedure pv(variable v : inout integer) is begin end;
begin
  process
    variable v : ptr;
    variable r : rptr;
    variable i : integer;
    variable n : natural;
  begin
    p(integer'(x));     --E
    p(integer(x));      --E
    po(integer(x));     --E
    pb(clk'event);      --E
    p(v.all);           --E
    p(r.f);             --E
    p(1);               --E
    p(mk.f);            --E
    p(i);               --E
    pv(integer'(i));    --E
    pv(x);              --E
    pv(mk.f);           --E
    pv(arr'(1, 2)(0));  --E
    p(x);
    p(xa);
    p(ax(1));
    po(x);
    pk(clk'delayed);
    pb(clk'stable);
    pk(clk'transaction);
    p(<<signal .e.x : integer>>);
    pv(i);
    pv(integer(n));
    pv(v.all);
    pv(r.f);
    pv(r.all.f);
    wait;
  end process;
end;
`}})
}
