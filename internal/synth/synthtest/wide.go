package synthtest

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
)

// The types of a Wide design. Vectors have the width in their name:
// "u5" is unsigned(4 downto 0).
const (
	wInt  = "num"
	wHue  = "hue"
	wWarm = "warm"
	wTwo  = "two"
	wBool = "boolean"
	wBit  = "std_logic"
	wRec  = "pair"
	wByH  = "by_hue"
	wList = "list"
	wGrid = "grid"
	wBV   = "bv"
	wFlag = "flags"
)

const wideTypes = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

package wide_p is
  type hue is (red, green, blue, cyan, pink);
  subtype warm is hue range green to cyan;
  type two is (left, right);
  subtype num is integer range -5 to 11;
  subtype bv is bit_vector(1 to 6);
  type pair is record
    h : hue;
    n : num;
    v : unsigned(4 downto 0);
    b : boolean;
  end record;
  type by_hue is array (hue) of num;
  type list is array (integer range -2 to 3) of pair;
  type grid is array (2 downto 0, warm) of two;
  type bools is array (integer range <>) of boolean;
  subtype flags is bools(3 to 8);

  function wrap (i : integer) return num;
  function mix (x : unsigned; k : integer) return unsigned;
  function first (x : bools) return integer;
  function turn (h : hue; n : integer) return hue;
  procedure swap (a, b : inout pair; c : boolean);
  procedure count (x : std_logic_vector; ones, last : out num);
end package;

package body wide_p is
  function wrap (i : integer) return num is
  begin
    return i mod 17 - 5;
  end function;

  function mix (x : unsigned; k : integer) return unsigned is
    alias y : unsigned(1 to x'length) is x;
    variable r : unsigned(x'length downto 1) := (others => '0');
  begin
    outer : for i in y'range loop
      for j in y'reverse_range loop
        next outer when i + j = k;
        next when y(j) = '0';
        exit outer when i > 6;
        exit when j = i;
        r(i) := r(i) xor y(j);
      end loop;
      r(r'high) := not r(i);
    end loop;
    return r;
  end function;

  function first (x : bools) return integer is
  begin
    for i in x'range loop
      if x(i) then
        return i;
      end if;
    end loop;
    return x'low - 1;
  end function;

  function turn (h : hue; n : integer) return hue is
    variable r : hue := h;
  begin
    for i in 1 to 3 loop
      exit when i > n;
      if r = hue'right then
        r := hue'left;
      else
        r := hue'succ(r);
      end if;
    end loop;
    return r;
  end function;

  procedure swap (a, b : inout pair; c : boolean) is
    variable t : pair;
  begin
    if not c then
      a.b := b.b xor a.b;
      return;
    end if;
    t := a;
    a := b;
    b := t;
  end procedure;

  procedure count (x : std_logic_vector; ones, last : out num) is
    variable n : natural := 0;
  begin
    last := -1;
    for i in x'range loop
      if x(i) = '1' then
        n := n + 1;
        last := i mod 12;
      end if;
    end loop;
    ones := n mod 12;
  end procedure;
end package body;
`

// wide writes types, statements and functions that Processes and Typed
// have not: enumerations and integers whose range is no power of two,
// arrays with odd bounds, records in arrays, choices with ranges, loops
// that are left, procedures, and variables that keep their value.
type wide struct {
	*rtltest.Rand
	decl, body strings.Builder
	vals       map[string][]string // names that can be read, by type
	loop       int
	depth      int
}

func (g *wide) pick(xs ...string) string { return xs[g.Intn(len(xs))] }

// name returns a readable name of a type, "" if there is none.
func (g *wide) name(t string) string {
	if v := g.vals[t]; len(v) > 0 {
		return g.pick(v...)
	}
	return ""
}

func vectorOf(t string) (kind byte, w int) {
	if len(t) > 1 && strings.IndexByte("usl", t[0]) >= 0 {
		if n, err := fmt.Sscanf(t[1:], "%d", &w); n == 1 && err == nil {
			return t[0], w
		}
	}
	return 0, 0
}

func wideType(t string) string {
	switch k, w := vectorOf(t); k {
	case 'u':
		return fmt.Sprintf("unsigned(%d downto 0)", w-1)
	case 's':
		return fmt.Sprintf("signed(%d downto 0)", w-1)
	case 'l':
		return fmt.Sprintf("std_logic_vector(%d downto 0)", w-1)
	}
	return t
}

func (g *wide) bits(w int) string {
	b := make([]byte, w)
	for i := range b {
		b[i] = "01"[g.Intn(2)]
	}
	return string(b)
}

func (g *wide) hue() string {
	return g.pick("red", "green", "blue", "cyan", "pink")
}

func (g *wide) warm() string { return g.pick("green", "blue", "cyan") }

// lit returns a constant.
func (g *wide) lit(t string) string {
	if k, w := vectorOf(t); k != 0 {
		return `"` + g.bits(w) + `"`
	}
	switch t {
	case wInt:
		return strconv.Itoa(g.Intn(17) - 5)
	case wHue:
		return g.hue()
	case wWarm:
		return g.warm()
	case wTwo:
		return g.pick("left", "right")
	case wBool:
		return g.pick("true", "false")
	case wBit:
		return "std_logic'('" + g.bits(1) + "')"
	case wBV:
		return `"` + g.bits(6) + `"`
	case wRec:
		return fmt.Sprintf("pair'(%s, %s, %s, %s)", g.lit(wHue),
			g.lit(wInt), g.lit("u5"), g.lit(wBool))
	case wByH:
		return fmt.Sprintf("by_hue'(%s => %s, others => %s)", g.hue(),
			g.lit(wInt), g.lit(wInt))
	case wList:
		return fmt.Sprintf("list'(-1 to 1 => %s, others => %s)",
			g.lit(wRec), g.lit(wRec))
	case wGrid:
		return fmt.Sprintf("grid'(1 => (%s => %s, others => %s), "+
			"others => (others => %s))", g.warm(), g.lit(wTwo),
			g.lit(wTwo), g.lit(wTwo))
	case wFlag:
		return fmt.Sprintf("flags'(5 | 7 => %s, others => %s)",
			g.lit(wBool), g.lit(wBool))
	}
	panic(t)
}

// index is a number from lo to hi.
func (g *wide) index(lo, hi, d int) string {
	n := hi - lo + 1
	switch {
	case g.Bool(4):
		return strconv.Itoa(lo + g.Intn(n))
	case g.Bool(3):
		if x := g.name("u3"); x != "" && n >= 8 {
			return fmt.Sprintf("to_integer(%s) + (%d)", x, lo)
		}
	}
	return fmt.Sprintf("(%s) mod %d + (%d)", g.integer(d-1), n, lo)
}

// integer is a number of any size below some thousands.
func (g *wide) integer(d int) string {
	if d <= 0 || g.Bool(5) {
		if x := g.name(wInt); x != "" && !g.Bool(5) {
			return x
		}
		return fmt.Sprintf("(%s)", g.lit(wInt))
	}
	x := g.integer(d - 1)
	switch g.Intn(15) {
	case 0:
		return "(" + x + " + " + g.integer(d-1) + ")"
	case 1:
		return "(" + x + " - " + g.integer(d-1) + ")"
	case 2:
		return "(" + g.integer(0) + " * " + g.integer(0) + ")"
	case 3, 4:
		return fmt.Sprintf("(%s %s (%s))", x, g.pick("mod", "rem", "/"),
			g.pick("2", "3", "7", "8", "-1", "-3", "-4", "16"))
	case 5:
		return fmt.Sprintf("(%s %s (1 + abs %s))", x,
			g.pick("mod", "rem", "/"), g.integer(0))
	case 6:
		return fmt.Sprintf("(%s %s (-1 - abs %s))", x,
			g.pick("mod", "rem", "/"), g.integer(0))
	case 7:
		return "(" + g.pick("abs ", "- ") + x + ")"
	case 8:
		return "hue'pos(" + g.expr(wHue, d-1) + ")"
	case 9:
		return fmt.Sprintf("to_integer(%s)", g.expr(g.pick("u3", "s5",
			"u5", "s4"), d-1))
	case 10:
		return fmt.Sprintf("%s(%s, %s)", g.pick("maximum", "minimum"), x,
			g.integer(d-1))
	case 11:
		return "first(" + g.expr(wFlag, d-1) + ")"
	case 12:
		return fmt.Sprintf("(2 ** (%s))", g.index(0, 6, d-1))
	case 13:
		return "(" + g.integer(0) + " ** " + g.pick("0", "1", "2", "3") +
			")"
	}
	return g.pick("boolean'pos(", "boolean'pos(") + g.expr(wBool, d-1) +
		")"
}

func (g *wide) relation() string {
	return g.pick("=", "/=", "<", "<=", ">", ">=")
}

func (g *wide) condition(d int) string {
	if d <= 0 || g.Bool(5) {
		if x := g.name(wBool); x != "" && !g.Bool(3) {
			return x
		}
		return "(" + g.integer(0) + " " + g.relation() + " " +
			g.integer(0) + ")"
	}
	pair := func(t, op string) string {
		return "(" + g.expr(t, d-1) + " " + op + " " + g.expr(t, d-1) + ")"
	}
	switch g.Intn(14) {
	case 0, 1:
		return "(" + g.condition(d-1) + " " + g.pick("and", "or", "xor",
			"nand", "nor", "xnor") + " " + g.condition(d-1) + ")"
	case 2:
		return "(not " + g.condition(d-1) + ")"
	case 3:
		return "(" + g.integer(d-1) + " " + g.relation() + " " +
			g.integer(d-1) + ")"
	case 4:
		return pair(g.pick(wHue, wWarm, wTwo), g.relation())
	case 5:
		return pair(g.pick(wRec, wByH, wList, wGrid, wFlag, wBV),
			g.pick("=", "/="))
	case 6:
		return pair(g.pick("u5", "s5", "l5", "s4", wBV, wFlag),
			g.relation())
	case 7: // the right side is an error where the left one is false
		x := g.integer(0)
		return fmt.Sprintf("(%s /= 0 and %s / %s %s %s)", x,
			g.integer(d-1), x, g.relation(), g.integer(0))
	case 8:
		x := g.name(wInt) // sema rejects a constant outside
		if x == "" {
			return "true"
		}
		return fmt.Sprintf("(%s < -2 or %s > 3 or %s(%s).b)", x, x,
			g.array(wList), x)
	case 9:
		return fmt.Sprintf("std_match(%s, \"%s-%s\")", g.expr("l5", d-1),
			g.bits(2), g.bits(2))
	case 10:
		w := g.pick("3", "5")
		return fmt.Sprintf("(%s %s %s)", g.expr(g.pick("u", "s")+w, d-1),
			g.relation(), g.integer(0)+" mod 4")
	case 11:
		return fmt.Sprintf("(%s ?= \"%s-%s\") = '1'", g.expr("l5", d-1),
			g.bits(1), g.bits(3))
	case 12:
		return "(" + g.expr(wBit, d-1) + " = " + g.expr(wBit, 0) + ")"
	}
	return "(" + g.expr("l3", d-1) + " " + g.pick("=", "<", ">=") + " " +
		g.expr("l2", 0) + ")"
}

// array returns a name of an array that is indexed.
func (g *wide) array(t string) string {
	if x := g.name(t); x != "" {
		return x
	}
	return "c_" + t
}

func (g *wide) expr(t string, d int) string {
	if d <= 0 || g.Bool(5) {
		if x := g.name(t); x != "" && !g.Bool(6) {
			return x
		}
		if k, _ := vectorOf(t); k != 0 {
			return wideMark(t) + "'(" + g.lit(t) + ")"
		}
		if t == wBV {
			return "bit_vector'(" + g.lit(t) + ")"
		}
		return g.lit(t)
	}
	if g.Bool(8) {
		return fmt.Sprintf("sel(%s, %s, %s)", g.condition(d-1),
			g.expr(t, d-1), g.expr(t, d-1))
	}
	if k, w := vectorOf(t); k != 0 {
		return g.vector(k, w, d)
	}
	switch t {
	case wInt:
		if g.Bool(2) {
			switch g.Intn(3) {
			case 0:
				return g.array(wByH) + "(" + g.expr(wHue, d-1) + ")"
			case 1:
				return fmt.Sprintf("%s(%s).n", g.array(wList),
					g.index(-2, 3, d-1))
			}
			return g.array(wRec) + ".n"
		}
		return "wrap(" + g.integer(d) + ")"
	case wHue:
		switch g.Intn(6) {
		case 0:
			return "hue'val(" + g.index(0, 4, d-1) + ")"
		case 1:
			return fmt.Sprintf("turn(%s, %s)", g.expr(wHue, d-1),
				g.integer(d-1))
		case 2:
			return fmt.Sprintf("%s(%s).h", g.array(wList),
				g.index(-2, 3, d-1))
		case 3:
			return "hue'" + g.pick("succ", "pred", "leftof", "rightof") +
				"(" + g.expr(wWarm, d-1) + ")"
		case 4:
			return g.array(wRec) + ".h"
		}
		return g.pick("maximum", "minimum") + "(" + g.expr(wHue, d-1) +
			", " + g.expr(wHue, d-1) + ")"
	case wWarm:
		return "hue'val(" + g.index(1, 3, d-1) + ")"
	case wTwo:
		if g.Bool(2) {
			return "two'val(" + g.index(0, 1, d-1) + ")"
		}
		return fmt.Sprintf("%s(%s, %s)", g.array(wGrid),
			g.index(0, 2, d-1), g.expr(wWarm, d-1))
	case wBool:
		if g.Bool(5) {
			return fmt.Sprintf("%s(%s)", g.array(wFlag),
				g.index(3, 8, d-1))
		}
		return g.condition(d)
	case wBit:
		switch g.Intn(5) {
		case 0:
			v, w := g.pick("u5", "s5", "l5"), 5
			if x := g.name(v); x != "" {
				return fmt.Sprintf("%s(%s)", x, g.index(0, w-1, d-1))
			}
		case 1:
			return "(" + g.pick("and ", "or ", "xor ", "nand ", "nor ",
				"xnor ") + g.expr(g.pick("u5", "l5", "s4"), d-1) + ")"
		case 2:
			return fmt.Sprintf("to_stdulogic(%s(%s))", g.array(wBV),
				g.index(1, 6, d-1))
		case 3:
			return "(" + g.expr("u5", d-1) + " " + g.pick("?=", "?/=",
				"?<", "?<=", "?>", "?>=") + " " + g.expr("u5", d-1) + ")"
		}
		return "(" + g.expr(wBit, d-1) + " " + g.pick("and", "or", "xor",
			"nand", "nor", "xnor") + " " + g.expr(wBit, d-1) + ")"
	case wBV:
		switch g.Intn(4) {
		case 0:
			return "(" + g.expr(wBV, d-1) + " " + g.pick("sll", "srl",
				"sla", "sra", "rol", "ror") + " (" + g.integer(d-1) + "))"
		case 1:
			return "to_bitvector(" + g.expr("l6", d-1) + ")"
		case 2:
			return "(not " + g.expr(wBV, d-1) + ")"
		}
		return "(" + g.expr(wBV, d-1) + " " + g.pick("and", "or", "xor") +
			" " + g.expr(wBV, d-1) + ")"
	case wRec:
		if g.Bool(2) {
			return fmt.Sprintf("%s(%s)", g.array(wList),
				g.index(-2, 3, d-1))
		}
		return fmt.Sprintf("pair'(n => %s, h => %s, v => %s, b => %s)",
			g.expr(wInt, d-1), g.expr(wHue, d-1), g.expr("u5", d-1),
			g.expr(wBool, d-1))
	case wByH:
		return fmt.Sprintf("by_hue'(%s, %s, %s, %s, %s)",
			g.expr(wInt, d-1), g.expr(wInt, 0), g.expr(wInt, 0),
			g.expr(wInt, 0), g.expr(wInt, d-1))
	case wList:
		return fmt.Sprintf("list'(3 => %s, -2 | 0 => %s, others => %s)",
			g.expr(wRec, d-1), g.expr(wRec, 0), g.expr(wRec, 0))
	case wGrid:
		return fmt.Sprintf("grid'(0 => (others => %s), others => "+
			"(cyan => %s, green to blue => %s))", g.expr(wTwo, d-1),
			g.expr(wTwo, 0), g.expr(wTwo, 0))
	case wFlag:
		if g.Bool(2) {
			return "(" + g.expr(wFlag, d-1) + " " + g.pick("and", "or",
				"xor") + " " + g.expr(wFlag, d-1) + ")"
		}
		return fmt.Sprintf("flags'(8 => %s, 3 to 5 => %s, others => %s)",
			g.expr(wBool, d-1), g.expr(wBool, 0), g.expr(wBool, 0))
	}
	panic(t)
}

func wideMark(t string) string {
	switch t[0] {
	case 'u':
		return "unsigned"
	case 's':
		return "signed"
	}
	return "std_logic_vector"
}

// vector is an expression of w elements whose direction is downto or, in
// an operand, to.
func (g *wide) vector(k byte, w, d int) string {
	t := fmt.Sprintf("%c%d", k, w)
	x := g.expr(t, d-1)
	if k == 'l' {
		switch g.Intn(7) {
		case 0:
			return "std_logic_vector(" + g.expr(fmt.Sprintf("%s%d",
				g.pick("u", "s"), w), d-1) + ")"
		case 1:
			return "(" + x + " " + g.pick("sll", "srl", "rol", "ror") +
				" (" + g.integer(d-1) + "))"
		case 2:
			if w == 6 {
				return "to_stdlogicvector(" + g.expr(wBV, d-1) + ")"
			}
		case 3:
			if w > 1 {
				return fmt.Sprintf("std_logic_vector'(%s & %s)",
					g.expr(wBit, d-1), g.expr(fmt.Sprintf("l%d", w-1),
						d-1))
			}
		case 4:
			return "(" + g.expr(wBit, d-1) + " " + g.pick("and", "xor",
				"nor") + " " + x + ")"
		case 5: // a slice whose place is a signal
			y := g.name("l6")
			if y != "" && w == 2 {
				i := g.index(0, 2, d-1)
				return fmt.Sprintf("%s(2 * (%s) + 1 downto 2 * (%s))", y,
					i, i)
			}
		}
		return "(" + x + " " + g.pick("and", "or", "xor", "nand", "nor",
			"xnor") + " " + g.expr(t, d-1) + ")"
	}
	mark := wideMark(t)
	switch g.Intn(16) {
	case 0, 1:
		return "(" + x + " " + g.pick("+", "-") + " " + g.expr(t, d-1) +
			")"
	case 2:
		n := g.integer(0) + " mod 4"
		return "(" + x + " " + g.pick("+", "-") + " (" + n + "))"
	case 3:
		return fmt.Sprintf("%s(%s, abs (%s))", g.pick("shift_left",
			"shift_right", "rotate_left", "rotate_right"), x,
			g.integer(d-1))
	case 4:
		return "(" + x + " " + g.pick("sll", "srl", "rol", "ror", "sla",
			"sra") + " (" + g.integer(d-1) + "))"
	case 5:
		from := g.pick("3", "5", "6")
		return fmt.Sprintf("resize(%s, %d)", g.expr(string(k)+from, d-1),
			w)
	case 6:
		y := g.expr(t, d-1)
		return fmt.Sprintf("sel(%s = 0, %s, %s %s nonzero(%s))", y, x, x,
			g.pick("/", "mod", "rem"), y)
	case 7:
		if k == 'u' {
			return fmt.Sprintf("to_unsigned((%s) mod %d, %d)",
				g.integer(d-1), 1<<w, w)
		}
		return fmt.Sprintf("to_signed((%s) mod %d - %d, %d)",
			g.integer(d-1), 1<<w, 1<<(w-1), w)
	case 8:
		if k == 'u' {
			return fmt.Sprintf("mix(%s, %s)", x, g.integer(d-1))
		}
		return "(" + g.pick("- ", "abs ") + x + ")"
	case 9:
		if k == 'u' && w == 5 {
			return g.pick(g.array(wRec)+".v", fmt.Sprintf("%s(%s).v",
				g.array(wList), g.index(-2, 3, d-1)))
		}
	case 10:
		return mark + "(" + g.expr(fmt.Sprintf("l%d", w), d-1) + ")"
	case 11:
		return fmt.Sprintf("resize(%s * %s, %d)", x, g.expr(string(k)+"3",
			d-1), w)
	case 12:
		return g.pick("maximum", "minimum") + "(" + x + ", " +
			g.expr(t, d-1) + ")"
	case 13: // bounds that do not end at 0
		if y := g.name(string(k) + "6"); y != "" && w <= 5 {
			lo := 1 + g.Intn(6-w)
			return fmt.Sprintf("%s(%d downto %d)", y, lo+w-1, lo)
		}
	case 14:
		return "(not " + x + ")"
	}
	return "(" + x + " " + g.pick("and", "or", "xor", "nand", "xnor") +
		" " + g.expr(t, d-1) + ")"
}

func (g *wide) line(f string, a ...any) {
	s := fmt.Sprintf(f, a...)
	fmt.Fprintf(&g.body, "%s%s\n", strings.Repeat("  ", g.depth+1), s)
}

// A target is a signal or a variable that statements assign.
type target struct {
	name, t string
	op      string
}

func (g *wide) assign(x target, d int) {
	part := g.Bool(3)
	switch {
	case part && x.t == wRec:
		f := g.pick("h", "n", "v", "b")
		t := map[string]string{"h": wHue, "n": wInt, "v": "u5",
			"b": wBool}[f]
		g.line("%s.%s %s %s;", x.name, f, x.op, g.expr(t, d))
		return
	case part && x.t == wByH:
		g.line("%s(%s) %s %s;", x.name, g.expr(wHue, 1), x.op,
			g.expr(wInt, d))
		return
	case part && x.t == wList:
		if g.Bool(2) {
			g.line("%s(%s).h %s %s;", x.name, g.index(-2, 3, 1), x.op,
				g.expr(wHue, d))
			return
		}
		g.line("%s(%s) %s %s;", x.name, g.index(-2, 3, 1), x.op,
			g.expr(wRec, d))
		return
	case part && x.t == wGrid:
		g.line("%s(%s, %s) %s %s;", x.name, g.index(0, 2, 1),
			g.expr(wWarm, 1), x.op, g.expr(wTwo, d))
		return
	case part && x.t == wFlag:
		g.line("%s(%s) %s %s;", x.name, g.index(3, 8, 1), x.op,
			g.expr(wBool, d))
		return
	case part && x.t == "u5":
		g.line("%s(3 downto 1) %s %s;", x.name, x.op, g.expr("u3", d))
		return
	case part && x.t == "l6":
		i := g.index(0, 2, 1)
		g.line("%s(2 * (%s) + 1 downto 2 * (%s)) %s %s;", x.name, i, i,
			x.op, g.expr("l2", d))
		return
	}
	switch g.Intn(8) {
	case 0:
		g.line("%s %s %s when %s else %s;", x.name, x.op, g.expr(x.t, d),
			g.condition(1), g.expr(x.t, 1))
		return
	case 1:
		g.line("with %s select", g.expr(wHue, 1))
		g.line("  %s %s %s when red to blue, %s when others;", x.name,
			x.op, g.expr(x.t, d), g.expr(x.t, 1))
		return
	}
	g.line("%s %s %s;", x.name, x.op, g.expr(x.t, d))
}

func (g *wide) block(ts []target, d int) {
	g.depth++
	g.stmts(ts, d)
	g.depth--
}

func (g *wide) stmts(ts []target, d int) {
	for range 1 + g.Intn(3) {
		x := ts[g.Intn(len(ts))]
		k := g.Intn(16)
		if d <= 0 {
			k = 0
		}
		switch k {
		default:
			g.assign(x, 2)
		case 5, 6:
			g.line("if %s then", g.condition(2))
			g.block(ts, d-1)
			if g.Bool(3) {
				g.line("elsif %s then", g.condition(1))
				g.block(ts, d-1)
			}
			if g.Bool(2) {
				g.line("else")
				g.block(ts, d-1)
			}
			g.line("end if;")
		case 7:
			g.line("case %s is", g.expr(wHue, 1))
			g.cases(ts, d, "red", "green to blue", "cyan | pink")
		case 8:
			g.line("case %s is", g.expr(wWarm, 0))
			g.cases(ts, d, "blue", "cyan", "green to green")
		case 9:
			g.line("case %s + 0 is", g.integer(2))
			g.cases(ts, d, "-3 to 0", "7 | 1 | 2", "4 downto 3", "100")
		case 10:
			g.line("case? %s is", g.expr("l3", 1))
			g.cases(ts, d, `"1--"`, `"01-"`, `"001"`)
		case 11:
			g.line("case std_logic_vector'(%s & %s) is", g.expr(wBit, 1),
				g.expr("l2", 0))
			g.cases(ts, d, `"111" | "010"`, `"001"`, `"000"`)
		case 12:
			g.loop++
			i := fmt.Sprintf("j%d", g.loop)
			g.line("l%d : for %s in %s loop", g.loop, i, g.pick("0 to 2",
				"3 downto -1", "2 to 1", "-2 to 1"))
			g.vals[wInt] = append(g.vals[wInt], i)
			n := g.loop
			g.block(ts, d-2)
			g.line("  %s l%d when %s;", g.pick("next", "exit"), n,
				g.condition(1))
			g.block(ts, d-2)
			g.vals[wInt] = g.vals[wInt][:len(g.vals[wInt])-1]
			g.line("end loop;")
		case 13:
			g.line("for h in %s loop", g.pick("hue", "warm",
				"hue range blue to pink", "cyan downto green"))
			old := g.vals[wHue]
			g.vals[wHue] = append(slices.Clone(old), "hue'(h)")
			g.line("  exit when %s;", g.condition(1))
			g.block(ts, d-2)
			g.vals[wHue] = old
			g.line("end loop;")
		case 14:
			switch {
			case x.t == wInt && x.op == ":=":
				g.line("count(%s, k0, k1);", g.array("l6"))
			case x.t == wRec && x.op == ":=":
				g.line("swap(m0, m1, %s);", g.condition(1))
			default:
				g.assign(x, 3)
			}
		}
	}
}

// cases writes the alternatives, some of which are left to others.
func (g *wide) cases(ts []target, d int, choices ...string) {
	end := "end case;"
	if strings.Contains(choices[0], "-\"") {
		end = "end case?;"
	}
	for _, c := range choices {
		if g.Bool(5) {
			continue
		}
		g.line("when %s =>", c)
		g.block(ts, d-1)
	}
	g.line("when others =>")
	if g.Bool(3) {
		g.line("  null;")
	} else {
		g.block(ts, d-1)
	}
	g.line("%s", end)
}

// wideArrays have types that a testbench cannot name.
var wideArrays = []string{wList, wGrid, wByH, wFlag}

var wideAll = []string{wInt, wInt, wHue, wWarm, wTwo, wBool, wBit, wRec,
	wByH, wList, wGrid, wBV, wFlag, "u3", "u5", "s4", "s5", "u6", "s6",
	"l3", "l5", "l6", "l2"}

// Wide returns a design with the constructs of wide: a chain of
// concurrent assignments and combinational processes, registers with
// and without a reset, and variables of every type.
func Wide(seed uint64) string {
	g := &wide{Rand: rtltest.NewRand(seed ^ 0x51d3),
		vals: map[string][]string{}}
	var ports []string
	for i := range 5 {
		t := wideAll[g.Intn(len(wideAll))]
		if i == 0 {
			t = g.pick("u3", "u6", "l6")
		}
		if slices.Contains(wideArrays, t) { // a testbench cannot name them
			t = wRec
		}
		n := fmt.Sprintf("i%d", i)
		if t == wWarm {
			t = wHue
		}
		ports = append(ports, n+" : in "+wideType(t))
		g.vals[t] = append(g.vals[t], n)
	}
	var regs, comb []target
	for i := range 3 + g.Intn(3) {
		x := target{fmt.Sprintf("r%d", i),
			wideAll[g.Intn(len(wideAll))], "<="}
		regs = append(regs, x)
	}
	for _, x := range regs {
		fmt.Fprintf(&g.decl, "  signal %s : %s := %s;\n", x.name,
			wideType(x.t), g.lit(x.t))
		g.vals[x.t] = append(g.vals[x.t], x.name)
	}
	vars := []target{{"k0", wInt, ":="}, {"k1", wInt, ":="},
		{"m0", wRec, ":="}, {"m1", wRec, ":="},
		{"v0", wideAll[g.Intn(len(wideAll))], ":="},
		{"v1", wideAll[g.Intn(len(wideAll))], ":="}}
	declare := func() (undo func()) {
		old := map[string][]string{}
		for k, v := range g.vals {
			old[k] = slices.Clone(v)
		}
		for _, v := range vars {
			g.line("  variable %s : %s := %s;", v.name, wideType(v.t),
				g.lit(v.t))
			g.vals[v.t] = append(g.vals[v.t], v.name)
		}
		return func() { g.vals = old }
	}
	for i := range 2 + g.Intn(3) {
		x := target{fmt.Sprintf("c%d", i),
			wideAll[g.Intn(len(wideAll))], "<="}
		comb = append(comb, x)
		fmt.Fprintf(&g.decl, "  signal %s : %s;\n", x.name, wideType(x.t))
		if g.Bool(3) {
			g.line("%s <= %s;", x.name, g.expr(x.t, 4))
		} else {
			g.line("process (all)")
			undo := declare()
			g.line("begin")
			for _, v := range vars {
				g.line("  %s := %s;", v.name, g.lit(v.t))
			}
			g.line("  %s <= %s;", x.name, g.expr(x.t, 1))
			g.block(append([]target{x, x}, vars...), 3)
			undo()
			g.line("end process;")
		}
		g.vals[x.t] = append(g.vals[x.t], x.name)
	}
	for i, x := range regs {
		async, edge := g.Bool(3), g.pick("rising_edge", "falling_edge")
		g.line("process (%s)", map[bool]string{true: "clk, rst",
			false: "clk"}[async])
		undo := declare()
		g.line("begin")
		reset := func(p string) {
			g.line("%s%s <= %s;", p, x.name, g.lit(x.t))
			for _, v := range vars {
				g.line("%s%s := %s;", p, v.name, g.lit(v.t))
			}
		}
		if async {
			g.line("  if rst = '1' then")
			reset("    ")
			g.line("  elsif %s(clk) then", edge)
		} else {
			g.line("  if %s(clk) then", edge)
		}
		g.depth += 2
		g.stmts(append([]target{x, x}, vars...), 3)
		g.stmts([]target{x}, 1)
		g.depth -= 2
		if !async && (i%2 == 0 || g.Bool(2)) {
			g.line("    if rst = '1' then")
			reset("      ")
			g.line("    end if;")
		}
		g.line("  end if;")
		undo()
		g.line("end process;")
	}
	for i, x := range append(slices.Clone(regs), comb...) {
		t := x.t
		if t == wWarm {
			t = wHue
		}
		if t == wList {
			ports = append(ports, fmt.Sprintf("o%d, oo%d : out pair", i,
				i))
			g.line("o%d <= %s(-2);", i, x.name)
			g.line("oo%d <= %s(%s);", i, x.name, g.index(-2, 3, 1))
			continue
		}
		if t == wGrid {
			ports = append(ports, fmt.Sprintf("o%d, oo%d : out two", i, i))
			g.line("o%d <= %s(1, blue);", i, x.name)
			g.line("oo%d <= %s(%s, %s);", i, x.name, g.index(0, 2, 1),
				g.expr(wWarm, 1))
			continue
		}
		if t == wByH || t == wFlag {
			el, at := wInt, "hue'val("+g.index(0, 4, 1)+")"
			if t == wFlag {
				el, at = wBool, g.index(3, 8, 1)
			}
			ports = append(ports, fmt.Sprintf("o%d : out %s", i, el))
			g.line("o%d <= %s(%s);", i, x.name, at)
			continue
		}
		ports = append(ports, fmt.Sprintf("o%d : out %s", i, wideType(t)))
		g.line("o%d <= %s;", i, x.name)
	}
	var sels strings.Builder
	for _, t := range append(slices.Clone(wideAll[1:]), "unsigned",
		"signed", "std_logic_vector") {
		if k, _ := vectorOf(t); k != 0 || t == wWarm {
			continue
		}
		if t == wBV {
			t = "bit_vector"
		}
		fmt.Fprintf(&sels, "  function sel (c : boolean; p, q : %s) "+
			"return %s is\n  begin\n    if c then\n      return p;\n"+
			"    end if;\n    return q;\n  end function;\n", t, t)
	}
	for _, t := range []string{"unsigned", "signed"} {
		fmt.Fprintf(&sels, "  function nonzero (p : %s) return %s is\n"+
			"    variable r : %s(p'length - 1 downto 0) := p;\n  begin\n"+
			"    if p = 0 then\n      r(0) := '1';\n    end if;\n"+
			"    return r;\n  end function;\n", t, t, t)
	}
	for _, t := range []string{wRec, wByH, wList, wGrid, wFlag, wBV,
		"l6"} {
		fmt.Fprintf(&sels, "  constant c_%s : %s := %s;\n", t, wideType(t),
			g.lit(t))
	}
	return wideTypes + `
library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
use work.wide_p.all;

entity top is
  port (clk, rst : in std_logic;
    ` + strings.Join(ports, ";\n    ") + `);
end entity;

architecture rtl of top is
` + sels.String() + g.decl.String() + "begin\n" + g.body.String() +
		"end architecture;\n"
}
