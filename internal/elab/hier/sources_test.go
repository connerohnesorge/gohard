package hier

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// sourceCases are designs with top t. ghdl and nvc are the recorded
// verdicts of GHDL 6.0.0 (ghdl --elab-run --std=08) and NVC 1.23.0 (nvc
// --std=2008 -e t -r): whether the design elaborates. The two differ
// only on a procedure that is declared in a process and never called,
// whose assignments define drivers by LRM 14.7.2.
var sourceCases = []struct {
	name      string
	ghdl, nvc bool
	src       string
}{
	{"inout undriven", false, false, `
entity c is port (p : inout bit);
end;
architecture a of c is
begin
 end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
u2 : entity work.c port map (s);
end;
`},
	{"out undriven", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
 end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
u2 : entity work.c port map (s);
end;
`},
	{"out driven", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
p <= '1';
end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
u2 : entity work.c port map (s);
end;
`},
	{"out and proc", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
p <= '1';
end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
s <= '0';
end;
`},
	{"inout undriven proc", false, false, `
entity c is port (p : inout bit);
end;
architecture a of c is
begin
 end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
s <= '0';
end;
`},
	{"out undriven proc", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
 end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
s <= '0';
end;
`},
	{"buffer undriven proc", false, false, `
entity c is port (p : buffer bit);
end;
architecture a of c is
begin
 end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
s <= '0';
end;
`},
	{"unbound comp", false, false, `
entity t is end;
architecture a of t is signal s : bit;
component c is port (p : out bit);
end component;
begin u1 : c port map (s);
s <= '0';
end;
`},
	{"elements ok", true, true, `
entity t is end;
architecture a of t is signal s : bit_vector(0 to 3);
begin g : for i in 0 to 3 generate s(i) <= '1';
end generate;
end;
`},
	{"gen same", false, false, `
entity t is end;
architecture a of t is signal s : bit;
begin g : for i in 0 to 1 generate s <= '1';
end generate;
end;
`},
	{"loops disjoint", false, false, `
entity t is end;
architecture a of t is signal s : bit_vector(0 to 3);
begin process
begin
for i in 0 to 1 loop s(i) <= '1';
end loop;
wait;
end process;
process
begin
for i in 2 to 3 loop s(i) <= '1';
end loop;
wait;
end process;
end;
`},
	{"proc call", false, false, `
entity t is end;
architecture a of t is signal s : bit;
procedure q(signal x : out bit) is
begin
x <= '1';
end;
begin q(s);
s <= '0';
end;
`},
	{"proc call slices", true, true, `
entity t is end;
architecture a of t is signal s : bit_vector(0 to 3);
procedure q(signal x : out bit_vector) is
begin
x <= (x'range => '1');
end;
begin q(s(0 to 1));
q(s(2 to 3));
end;
`},
	{"inner proc", false, false, `
entity t is end;
architecture a of t is signal s : bit;
begin p1: process procedure q is
begin
s <= '1';
end;
begin q;
wait;
end process;
s <= '0';
end;
`},
	{"inner proc uncalled", false, true, `
entity t is end;
architecture a of t is signal s : bit;
begin p1: process procedure q is
begin
s <= '1';
end;
begin wait;
end process;
s <= '0';
end;
`},
	{"alias split", true, true, `
entity t is end;
architecture a of t is signal s : bit_vector(7 downto 0);
alias h : bit_vector(3 downto 0) is s(7 downto 4);
alias l : bit_vector(3 downto 0) is s(3 downto 0);
begin h <= x"1";
l(3) <= '1';
s(2 downto 0) <= "000";
end;
`},
	{"alias clash", false, false, `
entity t is end;
architecture a of t is signal s : bit_vector(7 downto 0);
alias h : bit_vector(3 downto 0) is s(7 downto 4);
begin h(0) <= '1';
s(4) <= '1';
end;
`},
	{"record fields", true, true, `
entity t is end;
architecture a of t is type r is record a, b : bit;
end record;
signal s : r;
begin s.a <= '1';
s.b <= '1';
end;
`},
	{"record clash", false, false, `
entity t is end;
architecture a of t is type r is record a, b : bit;
end record;
signal s : r;
begin s.a <= '1';
s <= ('1','1');
end;
`},
	{"port inner", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
p <= '1';
p <= '0';
end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.c port map (s);
end;
`},
	{"pkg signal", false, false, `
package p is signal s : bit;
end;
use work.p.all;
entity t is end;
architecture a of t is 
begin
s <= '1';
s <= '0';
end;
`},
	{"same process twice", true, true, `
entity t is end;
architecture a of t is signal s : bit;
begin process
begin
s <= '1';
s <= '0';
wait;
end process;
end;
`},
	{"force", true, true, `
entity t is end;
architecture a of t is signal s : bit;
begin process
begin
s <= force '1';
wait;
end process;
s <= '0';
end;
`},
	{"dyn index proc", false, false, `
entity t is end;
architecture a of t is signal s : bit_vector(0 to 3);
signal i : natural := 1;
begin process
begin
s(i) <= '1';
wait;
end process;
s(2) <= '1';
end;
`},
	{"static index const", true, true, `
entity t is end;
architecture a of t is signal s : bit_vector(0 to 3);
constant k : natural := 1;
begin process
begin
s(k) <= '1';
wait;
end process;
s(2) <= '1';
end;
`},
	{"nested out undriven", false, false, `
entity c is port (p : out bit);
end;
architecture a of c is
begin
 end;
entity m is port (p : out bit);
end;
architecture a of m is
begin
u : entity work.c port map (p);
end;
entity t is end;
architecture a of t is signal s : bit;
begin u1 : entity work.m port map (s);
s <= '0';
end;
`},
	{"formal parts clash", false, false, `
entity c is port (p : out bit_vector(0 to 1));
end;
architecture a of c is
begin
p <= "11";
end;
entity t is end;
architecture a of t is signal s, q, r : bit;
begin u1 : entity work.c port map (p(0) => s, p(1) => q);
u2 : entity work.c port map (p(0) => r, p(1) => q);
end;
`},
	{"half driven port", false, false, `
entity c is port (p : out bit_vector(0 to 1));
end;
architecture a of c is
begin
p(0) <= '1';
end;
entity t is end;
architecture a of t is signal s : bit_vector(0 to 1);
begin u1 : entity work.c port map (s);
s(1) <= '1';
end;
`},
	{"block nested", false, false, `
entity t is end;
architecture a of t is signal s : bit;
begin b : block
begin
s <= '1';
end block;
s <= '0';
end;
`},
	{"if generate off", true, true, `
entity t is end;
architecture a of t is signal s : bit;
begin g : if false generate s <= '1';
end generate;
s <= '0';
end;
`},
	{"dynamic slice", false, false, `
entity t is end;
architecture a of t is
signal s : bit_vector(0 to 3);
signal i : natural := 1;
begin
process begin
s(i to 2) <= "11"; wait;
end process;
s(3) <= '1';
end;
`},
	{"nested element resolution", true, true, `
entity t is end;
architecture a of t is
type u is ('0', '1');
type uv is array (natural range <>) of u;
type uvv is array (natural range <>) of uv(0 to 1);
function r(x : uv) return u is begin return x(x'low); end;
subtype rvv is ((r)) uvv(0 to 1);
signal s : rvv;
begin
s <= ("00", "00"); s(1) <= "11";
end;
`},
	{"resolved record element", true, true, `
entity t is end;
architecture a of t is
type u is ('0', '1');
type uv is array (natural range <>) of u;
function r(x : uv) return u is begin return x(x'low); end;
subtype ru is r u;
type rec is record a : ru; b : u; end record;
signal s : rec;
begin
s.a <= '0'; s.a <= '1'; s.b <= '1';
end;
`},
	{"unresolved record element", false, false, `
entity t is end;
architecture a of t is
type u is ('0', '1');
type uv is array (natural range <>) of u;
function r(x : uv) return u is begin return x(x'low); end;
subtype ru is r u;
type rec is record a : ru; b : u; end record;
signal s : rec;
begin
s.a <= '0'; s.a <= '1'; s.b <= '1'; s.b <= '0';
end;
`},
	{"package instances", true, true, `
package g is generic (n : positive); signal s : bit; end;
entity t is end;
architecture a of t is
package p1 is new work.g generic map (1);
package p2 is new work.g generic map (2);
begin
p1.s <= '1'; p2.s <= '1';
end;
`},
}

// TestMultipleSources: an unresolved signal with more than one source is
// one error on its declaration naming two of them (#108).
func TestMultipleSources(t *testing.T) {
	for _, c := range sourceCases {
		t.Run(c.name, func(t *testing.T) {
			got := Build(
				analyze(t, map[string]string{"a.vhd": c.src}),
				Options{},
			)
			n := 0
			for _, d := range got.Diagnostics {
				if d.Code != diag.SemaMultipleSources {
					t.Errorf("unexpected %s: %s", d.Code, d.Message)
					continue
				}
				n++
				if d.Line == 0 || len(d.Related) != 2 ||
					!strings.HasPrefix(d.Related[0].Message, "driven by") {
					t.Errorf("diagnostic %+v", d)
				}
			}
			want := 1
			if c.ghdl {
				want = 0
			}
			if n != want {
				t.Errorf("%d reports, want %d: %v", n, want,
					got.Diagnostics)
			}
		})
	}
}

// TestMultipleSourcesView: a port of a mode view is a source of the
// record elements its view drives.
func TestMultipleSourcesView(t *testing.T) {
	const src = `
package p is
  type r is record a, b : bit; end record;
  view v of r is a : out; b : in; end view;
  alias w is v'converse;
end;
use work.p.all;
entity x is port (s : view v); end;
architecture a of x is begin s.a <= '1'; end;
use work.p.all;
entity y is port (s : view w); end;
architecture a of y is begin s.b <= '1'; end;
use work.p.all;
entity t is end;
architecture a of t is
  signal s : r;
begin
  u1 : entity work.x port map (s);
  u2 : entity work.y port map (s);
  EXTRA
end;`
	for extra, want := range map[string]int{"": 0,
		"u3 : entity work.x port map (s);": 1, "s.b <= '0';": 1} {
		cfg := config.Defaults()
		cfg.Standard = "2019"
		r := sema.Analyze(sema.Input{Config: cfg,
			Files: []sema.Source{{Path: "a.vhd",
				Text: []byte(strings.Replace(src, "EXTRA", extra, 1))}}})
		if len(r.Diagnostics) != 0 {
			t.Fatalf("%q: %v", extra, r.Diagnostics)
		}
		if ds := Build(r, Options{}).Diagnostics; len(ds) != want {
			t.Errorf("%q: %d reports, want %d: %v", extra, len(ds), want,
				ds)
		}
	}
}
