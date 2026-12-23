package sema

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
)

// TestMethodAliasTarget: under VHDL-2019 an alias in a protected type
// declaration must denote a method of a private variable (LRM 5.6.2,
// as NVC: nvc/test/sem/lcs2016_33.vhd); an alias of the type's own
// method or of an object is a sema/error at the alias, an alias of a
// private variable's method is legal. Under VHDL-2008 the alias is
// syntax/standard only, never this error.
func TestMethodAliasTarget(t *testing.T) {
	src := `package p is
  type counter is protected
    procedure inc;
  end protected counter;
  constant c : integer := 1;
  type t is protected
    private variable v : counter;
    procedure own;
    alias good is v.inc [];
    alias self is own [];
    alias obj is c;
  end protected t;
end;
`
	files := map[string]string{"p.vhd": src}
	r := analyze(t, files, func(c *config.Config) { c.Standard = "2019" })
	want := "p.vhd:10:11: sema/error: alias self in a protected type " +
		"declaration must denote a method of a private variable " +
		"(LRM 5.6.2)\n" +
		"p.vhd:11:11: sema/error: alias obj in a protected type " +
		"declaration must denote a method of a private variable " +
		"(LRM 5.6.2)\n"
	if got := diagText(r); got != want {
		t.Errorf("2019: got\n%s\nwant\n%s", got, want)
	}
	r = analyze(t, files, nil)
	got := diagText(r)
	if strings.Contains(got, "must denote a method") ||
		!strings.Contains(got, "syntax/standard") {
		t.Errorf("2008: got\n%s", got)
	}
}

// An alias of an alias has the index ranges it gives itself, and is a
// signal if the object behind the chain is one.
func TestAliasOfAlias(t *testing.T) {
	src := `entity e is end entity;
architecture a of e is
  signal s : bit_vector(7 downto 0);
  constant k : bit_vector(7 downto 0) := x"00";
  alias s1 : bit_vector(3 downto 0) is s(5 downto 2);
  alias s2 is s1;
  alias s3 : bit_vector(10 to 13) is s2;
  alias s4 is s3(11 to 12);
  alias k1 is k(3 downto 0);
  alias k2 is k1;
  alias k3 is k2(1 downto 0);
begin
  process (s2, s4) begin s3(13) <= '1'; end process;
  process (k3) begin end process;
  process (s4) begin s3(3) <= '1'; end process;
end architecture;
`
	r := analyze(t, map[string]string{"e.vhd": src}, nil)
	want := "e.vhd:14:12: sema/error: k3 is a constant, not a signal, " +
		"so it cannot be in a sensitivity list\n" +
		"e.vhd:15:22: sema/static-error: assignment to s3(3): index 3 " +
		"is out of range 10 to 13 in work.e(a)\n"
	if got := diagText(r); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
