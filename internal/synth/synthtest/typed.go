package synthtest

import (
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// Design returns the random design of a seed: Processes for one in
// three, else Typed.
func Design(seed uint64) string {
	if seed%3 == 0 {
		return Processes(seed)
	}
	return Typed(seed)
}

// A value is a signal of a Typed design.
type value struct {
	name   string
	signed bool
	width  int
}

func (v value) typ() string { return vecType(v.signed, v.width) }

func vecType(signed bool, w int) string {
	n := "unsigned"
	if signed {
		n = "signed"
	}
	return fmt.Sprintf("%s(%d downto 0)", n, w-1)
}

// typed writes arithmetic of many widths, where Processes writes control
// flow of one.
type typed struct {
	*rtltest.Rand
	decl, body strings.Builder
	vals       []value // what an expression may read
}

func (g *typed) width() int {
	return []int{1, 2, 3, 4, 5, 7, 8, 8, 11, 12, 16, 17}[g.Intn(12)]
}

func (g *typed) pick(xs ...string) string { return xs[g.Intn(len(xs))] }

func (g *typed) lit(signed bool, w int) string {
	n := min(w, 30)
	if signed {
		return fmt.Sprintf("to_signed(%d, %d)",
			g.Intn(1<<n)-1<<(n-1), w)
	}
	return fmt.Sprintf("to_unsigned(%d, %d)", g.Intn(1<<n), w)
}

// fit gives an expression of width from the width w. A signed value is
// cut as unsigned: resize would keep its sign, which GHDL's synthesis
// does not.
func fit(x string, signed bool, from, w int) string {
	switch {
	case from == w:
		return x
	case signed && from > w:
		return fmt.Sprintf("signed(resize(unsigned(%s), %d))", x, w)
	}
	return fmt.Sprintf("resize(%s, %d)", x, w)
}

// leaf returns a signal as a value of the wanted type.
func (g *typed) leaf(signed bool, w int) string {
	if len(g.vals) == 0 || g.Bool(5) {
		return g.lit(signed, w)
	}
	v := g.vals[g.Intn(len(g.vals))]
	x := fit(v.name, v.signed, v.width, w)
	if v.signed == signed {
		return x
	}
	if signed {
		return "signed(" + x + ")"
	}
	return "unsigned(" + x + ")"
}

func (g *typed) expr(signed bool, w, d int) string {
	if d <= 0 || g.Bool(5) {
		return g.leaf(signed, w)
	}
	x := g.expr(signed, w, d-1)
	small := g.Intn(w)
	switch g.Intn(14) {
	case 0, 1:
		return "(" + x + g.pick(" + ", " - ") + g.expr(signed, w, d-1) +
			")"
	case 2:
		return "(" + x + " " + g.pick("and", "or", "xor", "xnor") + " " +
			g.expr(signed, w, d-1) + ")"
	case 3:
		a, b := 1+g.Intn(9), 1+g.Intn(9)
		return fit("("+g.expr(signed, a, d-1)+" * "+
			g.expr(signed, b, d-1)+")", signed, a+b, w)
	case 4:
		return "sel(" + g.cond(d-1) + ", " + x + ", " +
			g.expr(signed, w, d-1) + ")"
	case 5:
		return fmt.Sprintf("%s(%s, %d)",
			g.pick("shift_left", "shift_right"), x, small)
	case 6:
		return fmt.Sprintf("%s(%s, to_integer(%s))",
			g.pick("shift_left", "shift_right"), x,
			g.expr(false, 1+g.Intn(4), 0))
	case 7:
		return "(not " + x + ")"
	case 8:
		if signed {
			return g.pick("(- ", "(abs ") + x + ")"
		}
		return "unsigned(- signed(" + x + "))"
	case 9: // the divisor keeps its own width
		k := 1 + g.Intn(1<<min(w-1, 6)+1)
		if signed && k >= 1<<(w-1) || !signed && k >= 1<<w {
			return x
		}
		return fmt.Sprintf("(%s %s %d)", x, g.pick("/", "mod", "rem"), k)
	case 10:
		if w < 2 {
			return x
		}
		lo := 1 + g.Intn(w-1)
		name := "unsigned"
		if signed {
			name = "signed"
		}
		return fmt.Sprintf("%s(std_logic_vector'(std_logic_vector(%s) & "+
			"std_logic_vector(%s)))", name, g.leaf(signed, w-lo),
			g.leaf(false, lo))
	case 11:
		if w > 12 {
			return x
		}
		s := fmt.Sprintf("to_unsigned((to_integer(%s) * %d + %d) mod %d, "+
			"%d)", g.expr(false, 1+g.Intn(12), d-1), g.Intn(100),
			g.Intn(1000), 1<<w, w)
		if signed {
			return "signed(" + s + ")"
		}
		return s
	case 12:
		if signed {
			return "signed(" + g.expr(false, w, d-1) + ")"
		}
		return "unsigned(" + g.expr(true, w, d-1) + ")"
	}
	return fmt.Sprintf("%s(%s, %s)", g.pick("maximum", "minimum"), x,
		g.expr(signed, w, d-1))
}

func (g *typed) cond(d int) string {
	w, signed := g.width(), g.Bool(2)
	if d > 0 && g.Bool(3) {
		return "(" + g.cond(d-1) + " " + g.pick("and", "or", "xor") +
			" " + g.cond(d-1) + ")"
	}
	switch g.Intn(4) {
	case 0:
		if len(g.vals) > 0 {
			v := g.vals[g.Intn(len(g.vals))]
			return fmt.Sprintf("(%s(%d) = '1')", v.name, g.Intn(v.width))
		}
	case 1:
		return fmt.Sprintf("(xor std_logic_vector(%s) = '1')",
			g.expr(false, w, d-1))
	case 2:
		k := g.Intn(1 << min(w-1, 8))
		return fmt.Sprintf("(%s %s %d)", g.expr(signed, w, d-1),
			g.pick("=", "<", ">=", "/="), k)
	}
	return "(" + g.expr(signed, w, d-1) + " " +
		g.pick("=", "/=", "<", "<=", ">", ">=") + " " +
		g.expr(signed, w, d-1) + ")"
}

func (g *typed) signal(name string, init bool) value {
	v := value{name, g.Bool(3), g.width()}
	i := ""
	if init {
		i = " := " + g.lit(v.signed, v.width)
	}
	fmt.Fprintf(&g.decl, "  signal %s : %s%s;\n", name, v.typ(), i)
	return v
}

func (g *typed) line(f string, a ...any) {
	fmt.Fprintf(&g.body, f+"\n", a...)
}

// Typed returns a design of one top and a leaf with generics: a chain of
// concurrent assignments of many types and widths, clocked processes of
// every reset style, a record, a memory and instances in a generate.
func Typed(seed uint64) string {
	g := &typed{Rand: rtltest.NewRand(seed)}
	var ports strings.Builder
	var in []value
	for i := range 2 + g.Intn(3) {
		v := value{fmt.Sprintf("i%d", i), g.Bool(3), g.width()}
		in = append(in, v)
		fmt.Fprintf(&ports, "    %s : in %s;\n", v.name, v.typ())
	}
	g.vals = append(g.vals, in...)
	var regs, outs []value
	for i := range 2 + g.Intn(4) {
		regs = append(regs, g.signal(fmt.Sprintf("r%d", i), true))
	}
	g.vals = append(g.vals, regs...)

	// A record register: two fields of different types.
	f0, f1 := value{"rec.a", false, g.width()}, value{"rec.b", true,
		g.width()}
	fmt.Fprintf(&g.decl, "  type rec_t is record\n    a : %s;\n"+
		"    b : %s;\n  end record;\n  signal rec : rec_t := (%s, %s);\n",
		f0.typ(), f1.typ(), g.lit(false, f0.width), g.lit(true, f1.width))
	g.vals = append(g.vals, f0, f1)

	// A memory with a read at the clock edge.
	bits, mw := 1+g.Intn(5), g.width()
	fmt.Fprintf(&g.decl, "  type mem_t is array (%s) of %s;\n"+
		"  signal mem : mem_t := (others => %s);\n  signal rd : %s := %s;\n",
		g.pick(fmt.Sprintf("0 to %d", 1<<bits-1),
			fmt.Sprintf("%d downto 0", 1<<bits-1)), vecType(false, mw),
		g.lit(false, mw), vecType(false, mw), g.lit(false, mw))
	g.vals = append(g.vals, value{"rd", false, mw})

	// Instances whose results the logic after them reads.
	n, lw := 1+g.Intn(3), 1+g.Intn(8)
	fmt.Fprintf(&g.decl, "  signal bus_a, bus_y : %s;\n",
		vecType(false, n*lw))
	g.line("  bus_a <= %s;", g.expr(false, n*lw, 2))
	g.line(`  g : for i in 0 to %d generate
    u : entity work.leaf
      generic map (w => %d, mode => (i + %d) mod 4)
      port map (clk => clk, en => en,
        a => bus_a((i + 1) * %d - 1 downto i * %d),
        y => bus_y((i + 1) * %d - 1 downto i * %d));
  end generate;`, n-1, lw, g.Intn(4), lw, lw, lw, lw)
	g.vals = append(g.vals, value{"bus_y", false, n * lw})

	for i := range 2 + g.Intn(4) {
		v := g.signal(fmt.Sprintf("c%d", i), false)
		g.line("  c%d <= %s;", i, g.expr(v.signed, v.width, 3))
		g.vals = append(g.vals, v)
	}
	// The clock edge is one of the design's: a memory in block RAM and
	// SymbiYosys take no two.
	edge := "rising_edge(clk)"
	if g.Bool(5) {
		edge = "falling_edge(clk)"
	}
	for _, r := range regs {
		g.register(r, edge)
	}
	g.line("  process (clk)\n  begin\n    if %s then", edge)
	g.line("      if %s then", g.cond(1))
	g.line("        rec.a <= %s;", g.expr(false, f0.width, 2))
	g.line("      end if;")
	if g.Bool(2) {
		g.line("      rec.b <= %s;", g.expr(true, f1.width, 2))
	} else {
		g.line("      if %s then", g.cond(1))
		g.line("        rec <= (a => %s, b => %s);",
			g.expr(false, f0.width, 1), g.expr(true, f1.width, 1))
		g.line("      end if;")
	}
	g.line("      if %s then", g.cond(1))
	g.line("        mem(to_integer(%s)) <= %s;", g.leaf(false, bits),
		g.expr(false, mw, 2))
	g.line("      end if;")
	g.line("      rd <= mem(to_integer(%s));", g.leaf(false, bits))
	g.line("    end if;\n  end process;")
	for i := range 1 + g.Intn(3) {
		v := value{fmt.Sprintf("o%d", i), g.Bool(3), g.width()}
		outs = append(outs, v)
		g.line("  o%d <= %s;", i, g.expr(v.signed, v.width, 3))
	}
	// Most designs show every signal at a port: a fault that no output
	// depends on is not found. The others leave more to optimize.
	seen := regs
	if !g.Bool(4) {
		seen = g.vals[len(in):]
	}
	for i, v := range append(outs, seen...) {
		if i >= len(outs) {
			n := "q" + strings.ReplaceAll(v.name, ".", "_")
			g.line("  %s <= %s;", n, v.name)
			v.name = n
		}
		fmt.Fprintf(&ports, "    %s : out %s;\n", v.name, v.typ())
	}
	p := strings.TrimSuffix(ports.String(), ";\n")
	return leafText + `
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (
    clk, rst, en : in std_logic;
` + p + `
  );
end entity;

architecture rtl of top is
` + g.decl.String() + selText + "begin\n" + g.body.String() +
		"end architecture;\n"
}

// register writes the process of a register: with one of four resets, an
// enable, and assignments of all or some of its bits.
func (g *typed) register(r value, edge string) {
	reset := func(indent string) {
		g.line("%s%s <= %s;", indent, r.name, g.lit(r.signed, r.width))
	}
	assign := func(indent string) {
		if r.width > 1 && g.Bool(4) {
			g.line("%s%s(%d) <= %s(%d);", indent, r.name,
				g.Intn(r.width), r.name, g.Intn(r.width))
			return
		}
		g.line("%s%s <= %s;", indent, r.name,
			g.expr(r.signed, r.width, 3))
	}
	level := g.pick("0", "1")
	switch g.Intn(4) {
	case 0: // none
		g.line("  process (clk)\n  begin\n    if %s then", edge)
	case 1: // asynchronous
		g.line("  process (clk, rst)\n  begin\n    if rst = '%s' then",
			level)
		reset("      ")
		g.line("    elsif %s then", edge)
	case 2: // synchronous, before the enable
		g.line("  process (clk)\n  begin\n    if %s then", edge)
		g.line("      if rst = '%s' then", level)
		reset("        ")
		g.line("      elsif en = '1' then")
		assign("        ")
		g.line("      end if;\n    end if;\n  end process;")
		return
	case 3: // synchronous, after everything
		g.line("  process (clk)\n  begin\n    if %s then", edge)
		assign("      ")
		g.line("      if rst = '%s' then", level)
		reset("        ")
		g.line("      end if;\n    end if;\n  end process;")
		return
	}
	switch g.Intn(3) {
	case 0:
		assign("      ")
	case 1:
		g.line("      if %s then", g.cond(2))
		assign("        ")
		g.line("      else")
		assign("        ")
		g.line("      end if;")
	case 2:
		g.line("      case to_integer(%s) is", g.expr(false, 2, 1))
		for i := range 1 + g.Intn(3) {
			g.line("        when %d =>", i)
			assign("          ")
		}
		g.line("        when others =>")
		assign("          ")
		g.line("      end case;")
	}
	g.line("    end if;\n  end process;")
}

const leafText = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity leaf is
  generic (w : positive := 4; mode : natural := 0);
  port (clk, en : in std_logic; a : in unsigned(w - 1 downto 0);
    y : out unsigned(w - 1 downto 0));
end entity;

architecture rtl of leaf is
  signal r : unsigned(w - 1 downto 0) := (others => '0');
begin
  m0 : if mode = 0 generate
    y <= a + 1;
  elsif mode = 1 generate
    process (clk)
    begin
      if rising_edge(clk) and en = '1' then
        r <= r + a;
      end if;
    end process;
    y <= r;
  else generate
    process (all)
      variable t : std_logic;
    begin
      t := en;
      for i in a'range loop
        t := t xor a(i);
        y(i) <= t;
      end loop;
    end process;
  end generate;
end architecture;
`

const selText = `
  function sel (c : boolean; p, q : unsigned) return unsigned is
  begin
    if c then
      return p;
    end if;
    return q;
  end function;

  function sel (c : boolean; p, q : signed) return signed is
  begin
    if c then
      return p;
    end if;
    return q;
  end function;
`
