package synthtest

import (
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

// stores writes what keeps a value in ways that Typed and Wide have not.
type stores struct {
	*rtltest.Rand
	decl, body strings.Builder
	ports      []string
	bits       []string // names of one std_logic
	bytes      []string // names of std_logic_vector(3 downto 0)
	n          int
}

func (g *stores) pick(xs ...string) string { return xs[g.Intn(len(xs))] }
func (g *stores) bit() string              { return g.pick(g.bits...) }
func (g *stores) byte() string             { return g.pick(g.bytes...) }

func (g *stores) add(f string, a ...any) {
	fmt.Fprintf(&g.body, f+"\n", a...)
}

func (g *stores) signal(f string, a ...any) {
	fmt.Fprintf(&g.decl, "  signal "+f+";\n", a...)
}

func (g *stores) cond() string {
	switch g.Intn(4) {
	case 0:
		return g.bit() + " = '0'"
	case 1:
		return fmt.Sprintf("%s(%d) = '1'", g.byte(), g.Intn(4))
	}
	return g.bit() + " = '1'"
}

func (g *stores) nibble() string {
	a, b := g.byte(), g.byte()
	return g.pick(a, a, "not "+a, a+" xor "+b, a+" and "+b,
		"std_logic_vector(unsigned("+a+") + unsigned("+b+"))",
		b+"(1 downto 0) & "+a+"(3 downto 2)")
}

func (g *stores) edge() string {
	return g.pick("rising_edge", "rising_edge", "falling_edge") + "(clk)"
}

// result makes the signal n, a nibble, one that the rest may read.
func (g *stores) result(n string) {
	g.bytes = append(g.bytes, n)
	g.ports = append(g.ports, "o_"+n+" : out std_logic_vector(3 downto 0)")
	g.add("  o_%s <= %s;", n, n)
}

// memory writes an array that is a memory: with one or two write ports,
// writes of parts, and reads at an edge, before it or after the write.
func (g *stores) memory() {
	i := g.n
	size := 2 + g.Intn(7)
	low := g.pick("0", "0", "3", "-2")
	at := func() string {
		return fmt.Sprintf("to_integer(unsigned(%s)) mod %d + (%s)",
			g.byte(), size, low)
	}
	if g.Bool(4) {
		size, low = 16, "0"
	}
	rng := fmt.Sprintf("%s to %s + %d", low, low, size-1)
	if g.Bool(3) {
		rng = fmt.Sprintf("%s + %d downto %s", low, size-1, low)
	}
	init := g.pick(`(others => x"0")`, `(others => x"9")`, fmt.Sprintf(
		`(%s => x"5", %s + 1 => x"c", others => x"3")`, low, low))
	elem := "std_logic_vector(3 downto 0)"
	rec := g.Bool(4)
	if rec {
		elem = fmt.Sprintf("cell%d", i)
		fmt.Fprintf(&g.decl, "  type cell%d is record\n    a : std_logic_"+
			"vector(2 downto 0);\n    b : std_logic;\n  end record;\n", i)
		init = `(others => ("101", '1'))`
	}
	fmt.Fprintf(&g.decl, "  type ram%d is array (%s) of %s;\n", i, rng,
		elem)
	variable := g.Bool(3)
	name := fmt.Sprintf("m%d", i)
	d := fmt.Sprintf("m%d : ram%d := %s;", i, i, init)
	if !variable {
		g.signal("%s", strings.TrimSuffix(d, ";"))
	}
	op := "<="
	if variable {
		op = ":="
	}
	r := fmt.Sprintf("rd%d", i)
	g.signal("%s : std_logic_vector(3 downto 0) := x\"0\"", r)
	read := func(at string) string {
		if rec {
			return fmt.Sprintf("%s(%s).a & %s(%s).b", name, at, name, at)
		}
		return fmt.Sprintf("%s(%s)", name, at)
	}
	write := func(ind string) {
		switch {
		case rec && g.Bool(2):
			g.add("%s%s(%s).b %s %s;", ind, name, at(), op, g.bit())
		case rec:
			g.add("%s%s(%s) %s (%s(2 downto 0), %s);", ind, name, at(), op,
				g.byte(), g.bit())
		case g.Bool(3): // enables of parts
			a := at()
			g.add("%sfor b in 0 to 1 loop", ind)
			g.add("%s  if %s(b) = '1' then", ind, g.byte())
			g.add("%s    %s(%s)(2 * b + 1 downto 2 * b) %s "+
				"%s(2 * b + 1 downto 2 * b);", ind, name, a, op, g.byte())
			g.add("%s  end if;\n%send loop;", ind, ind)
		default:
			g.add("%s%s(%s) %s %s;", ind, name, at(), op, g.nibble())
		}
	}
	ports := 1 + g.Intn(2)
	// Two processes would be two drivers: both writes are in one.
	g.add("  process (clk)")
	if variable {
		g.add("    variable %s", d)
	}
	g.add("  begin\n    if %s then", g.edge())
	early := g.Bool(2)
	if early {
		g.add("      if %s then %s <= %s; end if;", g.cond(), r, read(at()))
	}
	for range ports {
		g.add("      if %s then", g.cond())
		write("        ")
		g.add("      end if;")
	}
	if !early {
		if g.Bool(2) {
			g.add("      if %s then", g.cond())
			g.add("        %s <= x\"6\";\n      else", r)
			g.add("        %s <= %s;\n      end if;", r, read(at()))
		} else {
			g.add("      %s <= %s;", r, read(at()))
		}
	}
	g.add("    end if;\n  end process;")
	g.result(r)
	if !variable && g.Bool(2) {
		n := fmt.Sprintf("ra%d", i)
		g.signal("%s : std_logic_vector(3 downto 0)", n)
		g.add("  %s <= %s;", n, read(at()))
		g.result(n)
	}
}

// latch writes latches of whole and of partly loaded signals, some with
// an asynchronous reset.
func (g *stores) latch() {
	n := fmt.Sprintf("la%d", g.n)
	g.signal("%s : std_logic_vector(3 downto 0) := x\"%d\"", n, g.Intn(9))
	c := []string{"en", "d0(1)", "clk", "not clk"}[g.Intn(4)]
	open := c + " = '1'"
	if c == "not clk" {
		open = "clk = '0'"
	}
	g.add("  process (all) begin")
	switch g.Intn(3) {
	case 0:
		g.add("    if rst = '1' then %s <= x\"2\";", n)
		g.add("    elsif %s then %s <= %s; end if;", open, n, "d1")
	case 1:
		g.add("    if %s then", open)
		g.add("      if d1(0) = '1' then %s(1 downto 0) <= "+
			"d1(3 downto 2);", n)
		g.add("      else %s(3) <= d0(0); end if;\n    end if;", n)
	case 2:
		g.add("    case d0(1 downto 0) is\n    when \"00\" => %s <= d1;", n)
		g.add("    when \"01\" => %s(2) <= en;", n)
		g.add("    when others => null;\n    end case;")
	}
	g.add("  end process;")
	g.result(n)
}

// bus writes three-state drivers, one of which is always on.
func (g *stores) bus() {
	n := fmt.Sprintf("b%d", g.n)
	g.signal("%s : std_logic_vector(3 downto 0)", n)
	s := g.pick(g.bits[:3]...)
	g.add("  %s <= %s when %s = '1' else (others => 'Z');", n, g.nibble(),
		s)
	if g.Bool(2) {
		g.add("  process (all) begin\n    %s <= \"ZZZZ\";", n)
		g.add("    if %s = '0' then %s <= %s; end if;", s, n, g.nibble())
		g.add("  end process;")
	} else { // each half by another process
		g.add("  %s(3 downto 1) <= %s(2 downto 0) when %s = '0' else "+
			"\"ZZZ\";", n, g.byte(), s)
		g.add("  %s(0) <= %s when %s /= '1' else 'Z';", n, g.bit(), s)
	}
	g.result(n)
}

// gated writes a register whose clock is made by logic.
func (g *stores) gated() {
	c := fmt.Sprintf("ck%d", g.n)
	n := fmt.Sprintf("rg%d", g.n)
	g.signal("%s : std_logic_vector(3 downto 0) := x\"0\"", n)
	k := g.Intn(4)
	g.signal("%s : std_logic := '%d'", c, k/2*(3-k))
	switch k {
	case 0: // a divider
		g.add("  process (clk) begin if rising_edge(clk) then "+
			"%s <= not %s; end if; end process;", c, c)
	case 1: // a gate with a latch
		g.signal("gl%d : std_logic := '0'", g.n)
		g.add("  process (all) begin if clk = '0' then gl%d <= en; "+
			"end if; end process;", g.n)
		g.add("  %s <= clk and gl%d;", c, g.n)
	case 2: // an enable straight from an input would race (semantics.md Q4)
		// Declared at rest, so that there is no edge at time 0.
		g.add("  %s <= not clk;", c)
	case 3:
		g.add("  process (clk) begin if falling_edge(clk) then "+
			"%s <= d0(0) xor %s; end if; end process;", c, c)
	}
	g.add("  process (%s, rst) begin", c)
	g.add("    if rst = '1' then %s <= x\"8\";", n)
	g.add("    elsif %s(%s) then %s <= std_logic_vector(unsigned(%s) + "+
		"unsigned(d1)); end if;", g.pick("rising_edge", "falling_edge"),
		c, n, n)
	g.add("  end process;")
	// What reads it at clk would race with the edge: only the port does.
	g.ports = append(g.ports, "o_"+n+" : out std_logic_vector(3 downto 0)")
	g.add("  o_%s <= %s;", n, n)
}

// shift writes a register that many statements load, in a generate and
// by an instance's port.
func (g *stores) shift() {
	n := fmt.Sprintf("sh%d", g.n)
	g.signal("%s : std_logic_vector(3 downto 0) := x\"%d\"", n, g.Intn(9))
	g.add("  g%d : for i in %s'range generate", g.n, n)
	g.add("    lo : if i = 0 generate")
	g.add("      process (clk) begin if %s then %s(i) <= %s; end if; "+
		"end process;", g.edge(), n, g.bit())
	g.add("    elsif i = 2 generate")
	g.add("      u : entity work.keep generic map (%s) "+
		"port map (clk, rst, d => %s(i - 1), q => %s(i));",
		g.pick("'0'", "'1'"), n, n)
	g.add("    else generate")
	g.add("      process (clk, rst) begin if rst = '1' then %s(i) <= "+
		"'0'; elsif %s then %s(i) <= %s(i - 1); end if; end process;",
		n, g.edge(), n, n)
	g.add("    end generate;\n  end generate;")
	g.result(n)
}

const keepText = `library ieee;
use ieee.std_logic_1164.all;

entity keep is
  generic (first : std_logic := '0');
  port (clk, rst : in std_logic; en : in std_logic := '1';
    d : in std_logic; q : buffer std_logic := first);
end entity;

architecture rtl of keep is
begin
  process (clk)
  begin
    if rising_edge(clk) and en = '1' then
      q <= d when rst = '0' else first;
    end if;
  end process;
end architecture;
`

// Stores returns a design with memories, latches, three-state buses,
// gated and divided clocks and registers of several processes.
func Stores(seed uint64) string {
	g := &stores{Rand: rtltest.NewRand(seed ^ 0x57ae),
		bits: []string{"en", "d0(1)", "d1(2)", "a"}, bytes: []string{"d0",
			"d1"}}
	// The testbench takes for clocks what a register uses directly.
	g.signal("kp : std_logic")
	g.add("  k : entity work.keep port map (clk, rst, en, a, kp);")
	g.bits = append(g.bits, "kp")
	for range 3 + g.Intn(3) {
		g.n++
		switch g.Intn(8) {
		case 0, 1, 2:
			g.memory()
		case 3:
			g.latch()
		case 4:
			g.bus()
		case 5:
			g.gated()
		default:
			g.shift()
		}
	}
	return keepText + `
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, rst, en, a : in std_logic;
    d0, d1 : in std_logic_vector(3 downto 0);
    ` + strings.Join(g.ports, ";\n    ") + `);
end entity;

architecture rtl of top is
` + g.decl.String() + "begin\n" + g.body.String() + "end architecture;\n"
}
