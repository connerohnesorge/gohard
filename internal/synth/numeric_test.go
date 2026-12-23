package synth_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// numericText has each operator of numeric_std for vectors of 1 to 4
// bits and for integers, of the type name, and those of INTEGER.
func numericText(name string) string {
	var ports, body strings.Builder
	n := 0
	out := func(typ, f string, a ...any) {
		n++
		fmt.Fprintf(&ports, ";\n    p%d : out %s", n, typ)
		fmt.Fprintf(&body, "  p%d <= %s;\n", n, fmt.Sprintf(f, a...))
	}
	vec := func(w int, f string, a ...any) {
		out(fmt.Sprintf("std_logic_vector(%d downto 0)", w-1),
			"std_logic_vector("+f+")", a...)
	}
	if name == "integer" {
		for _, o := range []string{"+", "-", "*"} {
			out("integer range -999 to 999", "i %s j", o)
		}
		for _, o := range []string{"/", "mod", "rem"} {
			out("integer range -999 to 999",
				"i %s j when j /= 0 else 0", o)
			for _, k := range []int{-9, -8, -3, -2, -1, 1, 2, 5, 8, 11} {
				out("integer range -999 to 999", "i %s (%d)", o, k)
			}
		}
		for _, o := range []string{"=", "<", "<=", ">=", ">", "/="} {
			out("boolean", "i %s j", o)
			out("boolean", "i %s 3", o)
			out("boolean", "-3 %s i", o)
		}
		out("integer range 0 to 99", "abs i")
		out("integer range -999 to 999", "i ** 2 - j ** 3 / 9")
		out("integer range 0 to 9999", "2 ** (i mod 11)")
		out("integer range -99 to 99", "minimum(i, j)")
		for _, o := range []string{"sll", "srl", "rol", "ror"} {
			out("std_logic_vector(4 downto 0)", "a %s i", o)
			out("std_logic_vector(2 downto 0)", "a(2 downto 0) %s j", o)
		}
		for _, o := range []string{"sla", "sra", "sll", "ror"} {
			out("bit_vector(4 downto 0)", "to_bitvector(a) %s i", o)
		}
	} else {
		t := name
		x := func(p string, w int) string {
			return fmt.Sprintf("%s(%s(%d downto 0))", t, p, w-1)
		}
		num := "j"
		if t == "unsigned" {
			num = "abs j"
		}
		for l := 1; l <= 4; l++ {
			a := x("a", l)
			for r := 1; r <= 4; r++ {
				b := x("b", r)
				vec(max(l, r), "%s + %s", a, b)
				vec(max(l, r), "%s - %s", a, b)
				vec(l+r, "%s * %s", a, b)
				zero := fmt.Sprintf("unsigned(b(%d downto 0)) /= 0", r-1)
				vec(l, "%s / %s) when %s else std_logic_vector(%s", a, b,
					zero, a)
				vec(r, "%s mod %s) when %s else std_logic_vector(%s", a, b,
					zero, b)
				vec(r, "%s rem %s) when %s else std_logic_vector(%s", a, b,
					zero, b)
				for _, o := range []string{"=", "<", "<=", ">=", ">", "/="} {
					out("boolean", "%s %s %s", a, o, b)
				}
				out("std_logic", "%s ?< %s", a, b)
				vec(max(l, r), "minimum(%s, %s)", a, b)
				vec(max(l, r), "maximum(%s, %s)", a, b)
			}
			for _, o := range []string{"=", "<", "<=", ">=", ">", "/="} {
				out("boolean", "%s %s %s", a, o, num)
				out("boolean", "%s %s %s", num, o, a)
			}
			for _, o := range []string{"shift_left", "shift_right",
				"rotate_left", "rotate_right"} {
				vec(l, "%s(%s, abs i)", o, a)
			}
			for _, o := range []string{"sll", "srl", "rol", "ror", "sla",
				"sra"} {
				vec(l, "%s %s i", a, o)
			}
			for w := 1; w <= 6; w++ {
				vec(w, "resize(%s, %d)", a, w)
			}
			vec(l, "not %s", a)
			out("std_logic", "xor %s", a)
			out("integer range -99 to 99", "to_integer(%s)", a)
			if t == "signed" {
				vec(l, "abs %s", a)
				vec(l, "- %s", a)
			}
		}
		vec(8, "to_%s(%s, 8)", t, num)
		// The numbers that the vector holds; others only warn.
		vec(5, "%s + %s", x("a", 5), num)
		vec(5, "%s - %s", num, x("a", 5))
		vec(10, "%s * %s", x("a", 5), num)
		for _, o := range []string{"/", "mod", "rem"} {
			vec(5, "%s %s %s) when j /= 0 else std_logic_vector(%s",
				x("a", 5), o, num, x("a", 5))
			vec(5, "%s %s %s) when unsigned(a) /= 0 else "+
				"std_logic_vector(%s", num, o, x("a", 5), x("a", 5))
		}
	}
	return `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk : in std_logic; a, b : in std_logic_vector(4 downto 0);
    i, j : in integer range -12 to 13` + ports.String() + `);
end entity;

architecture rtl of top is
begin
` + body.String() + "end architecture;\n"
}

// TestNumeric compares every operator at almost every pair of values.
func TestNumeric(t *testing.T) {
	for _, name := range []string{"integer", "unsigned", "signed"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := file(numericText(name))
			d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
			if d == nil {
				t.Fatalf("no design\n%s", show(ds))
			}
			a, err := agree(t, p, d, 1, 1500, warmUp)
			if err != nil {
				t.Fatal(err)
			}
			if a.Err() != nil || a.Counts[rtl.Equal] == 0 {
				t.Error(a.Err())
			}
		})
	}
}
