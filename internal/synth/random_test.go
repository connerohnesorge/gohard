package synth_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/gen/vhdlgen"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// A maker writes random synthesizable processes.
type maker struct {
	*rtltest.Rand
	b     strings.Builder
	depth int
	// vars are the unsigned(7 downto 0) names that can be read.
	vars []string
	loop int
}

func (m *maker) pick(xs ...string) string { return xs[m.Intn(len(xs))] }

// bit returns a condition.
func (m *maker) cond(d int) string {
	if d <= 0 || m.Bool(3) {
		return fmt.Sprintf("%s(%d) = '%d'", m.pick(m.vars...),
			m.Intn(8), m.Intn(2))
	}
	switch m.Intn(5) {
	case 0:
		return "(" + m.cond(d-1) + ") " + m.pick("and", "or", "xor") +
			" (" + m.cond(d-1) + ")"
	case 1:
		return "not (" + m.cond(d-1) + ")"
	case 2:
		return fmt.Sprintf("%s %s %d", m.expr(d-1),
			m.pick("<", "=", ">="), m.Intn(256))
	case 3:
		return "st " + m.pick("=", "/=") + " " + m.state()
	}
	return m.expr(d-1) + " " + m.pick("<", "<=", "=", "/=", ">") + " " +
		m.expr(d-1)
}

func (m *maker) state() string { return m.pick("idle", "one", "two") }

// expr returns an unsigned value of 8 bits.
func (m *maker) expr(d int) string {
	if d <= 0 || m.Bool(4) {
		if m.Bool(4) {
			return fmt.Sprintf("to_unsigned(%d, 8)", m.Intn(256))
		}
		return m.pick(m.vars...)
	}
	x := m.expr(d - 1)
	switch m.Intn(12) {
	case 0, 1:
		return "(" + x + m.pick(" + ", " - ") + m.expr(d-1) + ")"
	case 2, 3:
		return "(" + x + " " + m.pick("and", "or", "xor", "nand") + " " +
			m.expr(d-1) + ")"
	case 4:
		return "resize(" + x + " * " + m.expr(d-1) + ", 8)"
	case 5:
		return m.pick("shift_left", "shift_right", "rotate_left") + "(" +
			x + ", to_integer(" + m.pick(m.vars...) + "(2 downto 0)))"
	case 6:
		return "(not " + x + ")"
	case 7:
		return fmt.Sprintf("unsigned'(%s(3 downto 0) & %s(7 downto 4))",
			m.pick(m.vars...), m.pick(m.vars...))
	case 8:
		return "unsigned(abs signed(" + x + "))"
	case 9:
		return fmt.Sprintf("pick(%s, %s)", x, m.expr(d-1))
	case 10:
		return fmt.Sprintf("(%s mod %d)", x, 1+m.Intn(9))
	}
	return fmt.Sprintf("mem(to_integer(%s(1 downto 0)))",
		m.pick(m.vars...))
}

func (m *maker) line(f string, a ...any) {
	fmt.Fprintf(&m.b, "%s%s\n", strings.Repeat("  ", m.depth+2),
		fmt.Sprintf(f, a...))
}

// stmts writes statements that assign the targets: "v" variables with
// :=, the others with <=.
func (m *maker) stmts(targets []string, d int) {
	m.depth++
	defer func() { m.depth-- }()
	for range 1 + m.Intn(3) {
		t := m.pick(targets...)
		op := "<="
		if strings.HasPrefix(t, "v") {
			op = ":="
		}
		k := m.Intn(9)
		if d <= 0 {
			k = k % 4
		}
		switch k {
		case 0, 1:
			m.line("%s %s %s;", t, op, m.expr(2))
		case 2:
			m.line("%s(%d) %s %s(%d);", t, m.Intn(8), op,
				m.pick(m.vars...), m.Intn(8))
		case 3:
			m.line("%s(to_integer(%s(6 downto 4))) %s '%d';", t,
				m.pick(m.vars...), op, m.Intn(2))
		case 4, 5:
			m.line("if %s then", m.cond(2))
			m.stmts(targets, d-1)
			if m.Bool(2) {
				m.line("elsif %s then", m.cond(1))
				m.stmts(targets, d-1)
			}
			if m.Bool(2) {
				m.line("else")
				m.stmts(targets, d-1)
			}
			m.line("end if;")
		case 6:
			m.line("case %s(1 downto 0) is", m.pick(m.vars...))
			m.line(`when "00" =>`)
			m.stmts(targets, d-1)
			m.line(`when "01" | "10" =>`)
			m.stmts(targets, d-1)
			m.line("when others =>")
			m.stmts(targets, d-1)
			m.line("end case;")
		case 7:
			m.line("case st is")
			for _, s := range []string{"idle", "one", "two"} {
				m.line("when %s =>", s)
				m.stmts(targets, d-1)
			}
			m.line("end case;")
		case 8:
			m.loop++
			i := fmt.Sprintf("i%d", m.loop)
			m.line("for %s in 0 to %d loop", i, 1+m.Intn(7))
			if m.Bool(2) {
				m.line("  %s when %s(%s) = '1';", m.pick("next", "exit"),
					m.pick(m.vars...), i)
			}
			m.line("  %s(%s) %s %s(7 - %s);", t, i, op,
				m.pick(m.vars...), i)
			m.stmts(targets, d-2)
			m.line("end loop;")
		}
	}
}

// randomDesign returns a design with a combinational process, whose
// logic has no loop, and clocked ones.
func randomDesign(seed uint64) string {
	m := &maker{Rand: rtltest.NewRand(seed)}
	in := []string{"a", "b"}
	regs := []string{"r", "s"}
	m.b.WriteString(`library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;

entity top is
  port (clk, rst : in std_logic; a, b : in unsigned(7 downto 0);
    x, y, z : out unsigned(7 downto 0));
end entity;

architecture rtl of top is
  type state is (idle, one, two);
  type mem_t is array (0 to 3) of unsigned(7 downto 0);
  signal st   : state := idle;
  signal mem  : mem_t := (others => x"00");
  signal r, s : unsigned(7 downto 0) := x"00";
  signal c    : unsigned(7 downto 0);

  function pick (p, q : unsigned(7 downto 0)) return unsigned is
  begin
    if p < q then
      return q - p;
    end if;
    for i in 0 to 3 loop
      if p(i) = '1' then
        return shift_right(p, i);
      end if;
    end loop;
    return q;
  end function;
begin
  process (all)
    variable v, w : unsigned(7 downto 0);
  begin
    v := a;
    w := r;
    c <= b;
    x <= s;
`)
	m.vars = append(append([]string{"v"}, in...), regs...)
	m.stmts([]string{"c", "x", "v"}, 3)
	m.b.WriteString("  end process;\n")
	m.vars = append(append([]string{"c"}, in...), regs...)
	for i, reg := range regs {
		m.vars = append(m.vars[:5:5], "v")
		init := m.pick(`x"00"`, `x"a5"`)
		fmt.Fprintf(&m.b, `  process (clk%s)
    variable v : unsigned(7 downto 0) := x"00";
  begin
`, []string{"", ", rst"}[i])
		if i == 0 {
			m.b.WriteString("    if rising_edge(clk) then\n")
			if m.Bool(2) {
				m.b.WriteString("      v := a;\n")
			}
			m.stmts([]string{reg, "v"}, 3)
			fmt.Fprintf(&m.b, `      if rst = '1' then
        r <= %s;
        st <= idle;
      elsif %s then
        st <= %s;
      end if;
      if %s then
        mem(to_integer(b(1 downto 0))) <= %s;
      end if;
`, init, m.cond(2), m.state(), m.cond(1), m.expr(2))
		} else {
			fmt.Fprintf(&m.b, `    if rst = '1' then
      s <= %s;
      v := %s;
    elsif %s(clk) then
`, init, init, m.pick("rising_edge", "falling_edge"))
			m.stmts([]string{reg, "v"}, 3)
		}
		m.b.WriteString("    end if;\n  end process;\n")
	}
	m.vars = m.vars[:5]
	fmt.Fprintf(&m.b, "  y <= %s when %s else %s;\n  z <= %s;\n"+
		"end architecture;\n", m.expr(3), m.cond(2), m.expr(2),
		m.expr(3))
	return m.b.String()
}

// checkRandom lowers the random design of a seed and compares it with
// the simulator.
func checkRandom(t *testing.T, seed uint64) {
	t.Helper()
	text := randomDesign(seed)
	p := file(text)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatalf("seed %d: no design\n%s\n%s", seed, show(ds), text)
	}
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v\n%s", seed, err, text)
	}
	a, err := agree(t, p, d, seed, 60, warmUp)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if a.Err() != nil || a.Counts[rtl.Equal] == 0 {
		t.Errorf("seed %d: %v\n%s", seed, a.Err(), text)
	}
}

// Random processes agree with the simulator.
func TestRandom(t *testing.T) {
	n := 25 * *seeds
	if testing.Short() {
		n = min(n, 20)
	}
	for seed := range n {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			checkRandom(t, seed)
		})
	}
}

// FuzzRandom looks for a disagreement further out.
func FuzzRandom(f *testing.F) {
	f.Add(uint64(1000))
	f.Fuzz(func(t *testing.T, seed uint64) { checkRandom(t, seed) })
}

// FuzzElaborate lowers every entity of generated designs, most of which
// are no hardware: it reports or returns a valid design, never panics.
func FuzzElaborate(f *testing.F) {
	for i := range uint64(12) {
		f.Add(i, []byte{byte(i), 3, byte(7 * i)})
	}
	f.Fuzz(func(t *testing.T, seed uint64, data []byte) {
		g := vhdlgen.Generate(seed, data, vhdlgen.Options{
			Standard: "2008", Racy: seed%2 == 1})
		var p project
		for _, x := range g.Files {
			p.files = append(p.files, sema.Source{Path: x.Path,
				Text: []byte(x.Text)})
		}
		p.survey = true
		r := analyze(t, p)
		for _, u := range r.Units {
			if u.Kind != sema.UnitEntity || u.Library != "work" {
				continue
			}
			o := p.options("work." + string(u.Name))
			o.StepBudget = 200_000
			d, ds := synth.Elaborate(r, o)
			errs := 0
			for _, x := range ds {
				if x.Severity == diag.Error {
					errs++
				}
			}
			if (d == nil) != (errs > 0) {
				t.Errorf("%s: design %v with %d errors", u.Name, d != nil,
					errs)
			}
			if d != nil {
				if err := rtl.Validate(d); err != nil {
					t.Errorf("%s: %v", u.Name, err)
				}
			}
		}
	})
}
