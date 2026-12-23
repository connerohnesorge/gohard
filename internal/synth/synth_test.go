package synth_test

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

const units = `library ieee;
use ieee.std_logic_1164.all;
entity reg is
  generic (w : positive := 2);
  port (clk : in std_logic; d : in std_logic_vector(w - 1 downto 0);
        q : out std_logic_vector(w - 1 downto 0));
end entity;
architecture rtl of reg is
begin
  q <= d when rising_edge(clk);
end architecture;

library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk : in std_logic; d : in std_logic_vector(3 downto 0);
        q, r : out std_logic_vector(3 downto 0));
end entity;
architecture rtl of top is
  component ip is
    generic (mode : string := "fast"; size : integer := 3);
    port (clk : in std_logic; d : in std_logic_vector(size downto 0);
          q : out std_logic_vector(size downto 0));
  end component;
begin
  a : entity work.reg port map (clk, d(1 downto 0), q(1 downto 0));
  b : entity work.reg generic map (w => 2)
    port map (clk, d(3 downto 2), q(3 downto 2));
  i : ip port map (clk, d, r);
end architecture;

library ieee;
entity tb is end entity;
architecture sim of tb is
  signal clk : ieee.std_logic_1164.std_logic;
  signal d, q, r : ieee.std_logic_1164.std_logic_vector(3 downto 0);
begin
  dut : entity work.top port map (clk, d, q, r);
end architecture;
`

// Instances of an entity with the same generics share a module; a
// component without an entity is a black box with its generics.
func TestModules(t *testing.T) {
	d := file(units).lower(t, "top")
	var kinds []string
	for _, m := range d.Modules {
		k := m.Name
		if m.Kind == rtl.BlackBox {
			k += " box"
		}
		kinds = append(kinds, k)
	}
	want := "work.reg(rtl)#a7d3ecc9, ip box, work.top(rtl)"
	if got := strings.Join(kinds, ", "); got != want {
		t.Errorf("modules %s, want %s", got, want)
	}
	var params []string
	for _, c := range d.Module(d.Top).Cells {
		if c.Inst != nil && c.Name == "i" {
			for _, p := range c.Inst.Params {
				params = append(params, p.Name)
			}
		}
	}
	if !slices.Equal(params, []string{"mode", "size"}) {
		t.Errorf("parameters %v", params)
	}
}

// Instances share a module only if their generic types are the same.
func TestTypeGeneric(t *testing.T) {
	const text = `entity reg is
  generic (type t);
  port (clk : in bit; d : in t; q : out t);
end entity;
architecture rtl of reg is
begin
  q <= d when rising_edge(clk);
end architecture;
entity top is
  port (clk, a : in bit; b, i : in integer range 0 to 7;
        x, y : out bit; z : out integer range 0 to 7);
end entity;
architecture rtl of top is
begin
  u0 : entity work.reg generic map (t => bit) port map (clk, a, x);
  u1 : entity work.reg generic map (t => bit) port map (clk, a, y);
  u2 : entity work.reg generic map (t => natural) port map (clk, b, z);
end architecture;
`
	p := file(text)
	d := p.lower(t, "top")
	if a, err := agree(t, p, d, 1, 50, warmUp); err != nil ||
		a.Err() != nil {
		t.Error(err, a.Err())
	}
	if len(d.Modules) != 3 {
		t.Errorf("%d modules", len(d.Modules))
	}
	// Analyzed again, the types are other pointers.
	if e := file(text).lower(t, "top"); !bytes.Equal(
		rtl.Encode(d),
		rtl.Encode(e),
	) {
		t.Error("two runs differ")
	}
}

func TestBlackBox(t *testing.T) {
	p := file(units)
	for _, name := range []string{"reg", "work.reg", "WORK.Reg"} {
		o := p.options("top")
		o.BlackBoxes = []string{name}
		d, ds := synth.Elaborate(analyze(t, p), o)
		if d == nil {
			t.Fatal(show(ds))
		}
		n := 0
		for _, m := range d.Modules {
			if m.Kind == rtl.BlackBox && m.Entity == "reg" {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: %d black boxes\n%s", name, n, rtl.Encode(d))
		}
	}
}

func TestTops(t *testing.T) {
	r := analyze(t, file(units))
	if got := synth.Tops(r, nil); !slices.Equal(got,
		[]string{"work.top"}) {
		t.Errorf("tops %v", got)
	}
	// A listed testbench is no design: what it instantiates is.
	if got := synth.Tops(r, []string{"Work.TOP"}); !slices.Equal(got,
		[]string{"work.reg"}) {
		t.Errorf("tops below a testbench %v", got)
	}
}

func TestUnknownTop(t *testing.T) {
	d, ds := synth.Elaborate(analyze(t, file(units)),
		synth.Options{Top: "nope"})
	if d != nil || len(ds) != 1 || ds[0].Code != diag.CLIUsage {
		t.Errorf("%v %s", d != nil, show(ds))
	}
}

// A variable memory is read after its writes of the same process run,
// a signal memory as it was before (#77).
func TestReadDuringWrite(t *testing.T) {
	const text = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk : in std_logic; a, b, d : in unsigned(3 downto 0);
        old, newq : out unsigned(3 downto 0));
end entity;
architecture rtl of top is
  type mem_t is array (0 to 15) of unsigned(3 downto 0);
  signal s : mem_t := (others => x"5");
begin
  process (clk)
    variable v : mem_t := (others => x"5");
  begin
    if rising_edge(clk) then
      s(to_integer(a)) <= d;
      v(to_integer(a)) := d;
      old  <= s(to_integer(b));
      newq <= v(to_integer(b));
    end if;
  end process;
end architecture;
`
	d := file(text).lower(t, "top")
	mems := 0
	for _, c := range d.Module(d.Top).Cells {
		if c.Mem != nil {
			mems++
		}
	}
	if mems != 2 {
		t.Errorf("%d memories", mems)
	}
	prog, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		t.Fatal(err)
	}
	s := prog.New()
	set := func(n string, v rtl.Const) {
		if !s.Set(prog.Net(n), v) {
			t.Fatalf("cannot set %s", n)
		}
	}
	get := func(n string) rtl.Const { return s.Get(prog.Net(n)) }
	set("clk", "0")
	set("a", "0011")
	set("b", "0011")
	for i, want := range [][2]rtl.Const{{"0101", "1001"},
		{"1001", "0110"}} {
		set("d", want[1])
		if err := s.Tick(prog.Net("clk")); err != nil {
			t.Fatal(err)
		}
		if get("old") != want[0] || get("newq") != want[1] {
			t.Errorf("cycle %d: old %s, new %s, want %v", i,
				get("old"), get("newq"), want)
		}
	}
}

// A component binds to the entity that is visible but for it, else to
// the one in the library that declares the component (LRM 7.3.3).
func TestDefaultBinding(t *testing.T) {
	const lib = `entity inv is port (a : in bit; y : out bit); end entity;
architecture r of inv is begin y <= not a; end architecture;
entity buf is port (a : in bit; y : out bit); end entity;
architecture r of buf is begin y <= a; end architecture;
package comps is
  component inv is port (a : in bit; y : out bit); end component;
end package;
`
	const top = `entity inv is port (a : in bit; y : out bit); end entity;
architecture wrong of inv is begin y <= a; end architecture;
library l;
use l.comps.all;
entity top is port (a : in bit; x, y : out bit); end entity;
architecture r of top is
  use l.buf;
  component buf is port (a : in bit; y : out bit); end component;
begin
  u : inv port map (a, x);
  v : buf port map (a, y);
end architecture;
`
	p := project{
		files: []sema.Source{{Path: "l/l.vhd", Text: []byte(lib)},
			{Path: "top.vhd", Text: []byte(top)}},
		libs: []config.Library{{Name: "l",
			Folders: []config.Folder{{Path: "l"}}}},
	}
	d := p.lower(t, "top")
	var ms []string
	for _, m := range d.Modules {
		ms = append(ms, m.Name)
	}
	if got := strings.Join(ms, " "); got !=
		"l.inv(r) l.buf(r) work.top(r)" {
		t.Errorf("modules %s", got)
	}
	if a, err := agree(t, p, d, 1, 50, warmUp); err != nil ||
		a.Err() != nil {
		t.Error(err, a.Err())
	}
}

// Components of one name without an entity are black boxes of their own
// if their ports differ, also only in the mode.
func TestUnboundComponents(t *testing.T) {
	const text = `entity one is port (a : in bit; y : out bit); end entity;
architecture r of one is
  component ip is port (p : in bit; q : out bit); end component;
begin
  u : ip port map (a, y);
end architecture;
entity two is port (a : in bit; y : out bit); end entity;
architecture r of two is
  component ip is port (p : out bit; q : in bit); end component;
begin
  u : ip port map (y, a);
end architecture;
entity top is port (a : in bit; x, y : out bit); end entity;
architecture r of top is
begin
  u : entity work.one port map (a, x);
  v : entity work.two port map (a, y);
end architecture;
`
	boxes := 0
	for _, m := range file(text).lower(t, "top").Modules {
		if m.Kind == rtl.BlackBox {
			boxes++
		}
	}
	if boxes != 2 {
		t.Errorf("%d black boxes", boxes)
	}
}
