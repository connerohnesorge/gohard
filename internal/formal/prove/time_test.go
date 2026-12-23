package prove_test

import (
	"flag"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
)

var timed = flag.Int("prove.timed", 60, "random designs of TestEncodings")

const timedHead = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, r1, r2, d : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  signal %s : std_logic;
  default clock is rising_edge(clk);
begin
`

// between are designs where it matters when, between two clock edges, an
// asynchronous reset is active or an input changes. The Cycle encoding
// has only one moment for it, so it would prove each of these.
var between = []struct{ name, signals, body string }{
	{"gated clock", "en, g, q, z", `
  process (clk, r1) begin
    if r1 = '1' then en <= '1';
    elsif rising_edge(clk) then en <= '0'; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) and en = '1' then z <= d; end if;
  end process;
  g <= clk and en;
  process (g) begin if rising_edge(g) then q <= d; end if; end process;
  p : assert always next[2] (q = z);`},
	{"latch", "q, l, w", `
  process (clk, r1) begin
    if r1 = '1' then q <= '0';
    elsif rising_edge(clk) then q <= '1'; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then w <= r1; end if;
  end process;
  process (clk, q) begin if clk = '1' then l <= q; end if; end process;
  p : assert always next[2] ((w = '0' and q = '0') -> l = '1');`},
	{"order of resets", "q1, q2, q3, w", `
  process (clk, r1) begin
    if r1 = '1' then q1 <= '0';
    elsif rising_edge(clk) then q1 <= '1'; end if;
  end process;
  process (clk, r2) begin
    if r2 = '1' then q3 <= '0';
    elsif rising_edge(clk) then q3 <= '1'; end if;
  end process;
  process (q1) begin if falling_edge(q1) then q2 <= q3; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then w <= r1 or r2; end if;
  end process;
  p : assert always next[3] ((w = '0' and r1 = '0' and r2 = '0' and
    q1 = '0' and q3 = '0') -> q2 = '1');`},
	{"input at a derived clock", "q1, q2, z", `
  process (clk) begin
    if rising_edge(clk) then
      q1 <= not q1;
      if q1 = '0' then z <= d; end if;
    end if;
  end process;
  process (q1) begin if rising_edge(q1) then q2 <= d; end if;
  end process;
  p : assert always next[3] (q2 = z);`},
	{"input at the reset", "q1, q2, z, w, o", `
  process (clk, r1) begin
    if r1 = '1' then q1 <= '0';
    elsif rising_edge(clk) then q1 <= '1'; end if;
  end process;
  process (q1) begin if falling_edge(q1) then q2 <= d; end if;
  end process;
  process (clk) begin
    if rising_edge(clk) then
      z <= d; w <= r1; o <= not q1 and not r1 and not w;
    end if;
  end process;
  p : assert always next[3] ((o = '1' and r1 = '0' and q1 = '1') ->
    q2 = z);`},
}

func TestBetweenEdges(t *testing.T) {
	for _, c := range between {
		x := read(t, "top", text(fmt.Sprintf(timedHead, c.signals)+
			c.body+"\n  y <= "+c.signals[:strings.IndexByte(c.signals,
			',')]+";\nend;\n"))
		r := x.run(t, prove.Options{})
		if got := r.Props[0].Status; got != prove.Refuted {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// timedDesign returns registers and latches with gated clocks and
// asynchronous resets.
func timedDesign(seed uint64) string {
	r := &random{env.SplitMix64{State: seed}}
	regs := []string{"q0", "q1", "q2", "q3"}
	expr := func() string {
		a, b := r.pick(regs...), r.pick("d", r.pick(regs...))
		return r.pick(a, "not "+a, b, a+" and "+b, a+" xor "+b,
			a+" or not "+b)
	}
	var b strings.Builder
	fmt.Fprintf(&b, timedHead, "q0, q1, q2, q3, g")
	fmt.Fprintf(&b, "g <= clk and %s;\n", r.pick(regs[:2]...))
	for i, q := range regs {
		rst := r.pick("", "r1", "r1", "r2", "")
		clk := "clk"
		if i >= 2 {
			clk = r.pick("clk", "clk", "g", "q0", "q1")
		}
		// A latch rules out the encoding with cycles.
		if i > 0 && seed%2 == 0 && r.pick("a", "b", "c") == "a" {
			en := r.pick("clk", "not clk", "g")
			fmt.Fprintf(&b, "process (all) begin\n  if (%s) = '1' then "+
				"%s <= %s; end if;\nend process;\n", en, q,
				r.pick(regs[:i]...))
			continue
		}
		edge := "rising_edge(" + clk + ")"
		if clk != "clk" && r.pick("a", "b") == "a" {
			edge = "falling_edge(" + clk + ")"
		}
		s, e := "", "if "
		if rst != "" {
			s, e = "if "+rst+" = '1' then "+q+" <= '"+r.pick("0", "1")+
				"';\n  ", "elsif "
		}
		fmt.Fprintf(&b, "process (all) begin\n  %s%s%s then "+
			"%s <= %s; end if;\nend process;\n", s, e, edge, q, expr())
	}
	b.WriteString("y <= q0;\n")
	lit := func() string {
		return r.pick(regs...) + " = '" + r.pick("0", "1") + "'"
	}
	for i := range 8 {
		fmt.Fprintf(&b, "p%d : assert always next[3] ((r1 = '0' and "+
			"r2 = '0' and %s and %s) -> %s);\n", i, lit(), lit(), lit())
	}
	return b.String() + "end;\n"
}

// TestEncodings: what the Cycle encoding proves the Instant one, which
// leaves nothing out, does not refute.
func TestEncodings(t *testing.T) {
	cycles, proved := 0, 0
	for seed := range uint64(*timed) {
		src := timedDesign(seed)
		if seed%3 == 2 {
			src = strings.ReplaceAll(src, "rising_edge(clk)",
				"falling_edge(clk)")
		}
		x := read(t, "top", text(src))
		m, err := model.Build(x.d, x.d.Top, model.Options{})
		if err != nil || m.Encoding != model.Cycle {
			continue
		}
		cycles++
		o := prove.Options{Budget: 2_000_000}
		cycle, err := prove.Run(x.d, o)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, src)
		}
		by := map[string]prove.Status{}
		for _, p := range cycle.Props {
			by[p.Name] = p.Status
		}
		o.Model.Clocking = model.Instant
		o.Only = func(p *prove.Property) bool {
			return by[p.Name] == prove.Proved
		}
		instant, err := prove.Run(x.d, o)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, src)
		}
		for _, p := range instant.Props {
			if by[p.Name] == prove.Proved {
				proved++
			}
			if p.Status == prove.Refuted {
				t.Fatalf("seed %d: %s is proved, and refuted by "+
					"instants\n%s", seed, p.Name, src)
			}
		}
	}
	t.Logf("%d designs with cycles, %d proofs", cycles, proved)
	if *timed >= 60 && (cycles < *timed/8 || proved == 0) {
		t.Error("too little was compared")
	}
}

// Two clocks, no reset: the encoding with instants.
const twoClocks = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, clk2, a : in std_logic; y : out std_logic);
end;
architecture rtl of top is
  signal q, z : std_logic;
begin
  process (clk) begin if rising_edge(clk) then q <= a; end if;
  end process;
  process (clk2) begin if rising_edge(clk2) then z <= a; end if;
  end process;
  y <= q xor z;
`

// TestTwoClocks: assumptions that let no clock edge come prove nothing,
// and all samples of the first edge are of the same moment.
func TestTwoClocks(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"m : assume always a = '1' @(rising_edge(clk));\n" +
			"o : assume always a = '0' @(rising_edge(clk));\n" +
			"p : assert always next q = '0' @(rising_edge(clk));",
			"p unknown"},
		{"p : assert always (fell(q) -> prev(q) = '1') " +
			"@(rising_edge(clk));", "p proved"},
	} {
		x := read(t, "top", text(twoClocks+c.body+"\nend;\n"))
		if got := statuses(x.run(t, prove.Options{})); got != c.want {
			t.Errorf("%s: %s, want %s", c.body, got, c.want)
		}
	}
}

// A latch in a loop with the clock that it gates never comes to rest in
// the model: it is given up at once.
func TestClockLoop(t *testing.T) {
	x := read(t, "top", text(fmt.Sprintf(timedHead, "q, l, g")+`
  g <= clk and l;
  process (g, q) begin if g = '1' then l <= q; end if; end process;
  process (g) begin if rising_edge(g) then q <= d; end if; end process;
  y <= q;
  p : assert always q = '1';
end;
`))
	r := x.run(t, prove.Options{Model: model.Options{Limit: 1 << 16}})
	if p := r.Props[0]; p.Status != prove.Unknown ||
		!strings.Contains(p.Reason, "come to rest") {
		t.Errorf("%v: %s", p.Status, p.Reason)
	}
}

// TestInstanceAssumption: the design has to meet what an instance
// assumes, and a simulation, which ignores assumptions, is no
// contradiction.
func TestInstanceAssumption(t *testing.T) {
	const src = `library ieee;
use ieee.std_logic_1164.all;
entity sub is
  port (clk, i : in std_logic; o : out std_logic);
end;
architecture rtl of sub is
  default clock is rising_edge(clk);
begin
  process (clk) begin if rising_edge(clk) then o <= i; end if;
  end process;
  m : assume always i = '0';
  c : restrict {i = '0'};
end;
library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (clk, a : in std_logic; y, z : out std_logic);
end;
architecture rtl of top is
begin
  u1 : entity work.sub port map (clk, a, y);
  u2 : entity work.sub port map (clk, '0', z);
end;
`
	x := read(t, "top", text(src))
	got := statuses(x.run(t, prove.Options{}))
	if want := "u1.m refuted 0\nu2.m proved"; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}
