package prove_test

import (
	"flag"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
)

var (
	sound       = flag.Int("prove.sound", 80, "random designs of TestSound")
	from        = flag.Int("prove.from", 0,
		"the first design of TestSound and TestBenches")
	soundStates = flag.Int("prove.states", 1500,
		"states of a design that TestSound visits")
)

// sources are the parts of a design of TestSound.
type sources struct {
	*random
	b     strings.Builder
	decl  string
	bits  []string // signals of one bit
	regs  []string // those of them that are registers
	conds []string
	clks  []string
	rsts  []string // what else resets registers
	// edge is the only clock edge of a design that mostly gets the
	// encoding with cycles.
	edge string
	// short: no directive names a clock, which NVC cannot parse.
	short bool
}

func (g *sources) one(n int) bool { return env.Intn(&g.s, n) == 0 }

func (g *sources) bit() string { return g.pick(g.bits...) }

func (g *sources) expr() string {
	a, b := g.bit(), g.bit()
	return g.pick(a, a, "not "+a, a+" and "+b, a+" or "+b, a+" xor "+b,
		"not ("+a+" and "+b+")", "'0'", "'1'")
}

func (g *sources) boolean() string {
	if len(g.conds) > 0 && g.one(3) {
		return g.pick(g.conds...)
	}
	return g.bit() + " = '" + g.pick("0", "1") + "'"
}

func (g *sources) add(format string, args ...any) {
	fmt.Fprintf(&g.b, format+"\n", args...)
}

func (g *sources) declare(name, typ, init string) {
	if g.one(2) {
		init = ""
	} else {
		init = " := " + init
	}
	g.decl += "  signal " + name + " : " + typ + init + ";\n"
}

// clock returns an edge, mostly of the first clock.
func (g *sources) clock() string {
	if g.edge != "" && !g.one(40) {
		return g.edge
	}
	c := "clk"
	if g.one(3) {
		c = g.pick(g.clks...)
	}
	return g.pick("rising_edge(", "rising_edge(", "rising_edge(",
		"falling_edge(") + c + ")"
}

// register writes a process for a target with a reset value and one or
// two next values.
func (g *sources) register(sens, q, zero, next string) {
	set := q + " <= " + next + ";"
	if g.one(3) {
		set = "if " + g.boolean() + " then " + set + " end if;"
	}
	e := g.clock()
	rst := g.pick("r", "r", "r", g.pick(g.regs...), "a")
	if len(g.rsts) > 0 && g.one(2) {
		rst = g.pick(g.rsts...)
	}
	switch g.pick("none", "sync", "async", "async", "gated", "two",
		"chain", "during") {
	case "chain":
		// The release of r alone lets another reset act.
		g.add("process (all) begin if r = '1' then %s <= %s; "+
			"elsif %s = '%s' then %s <= %s; elsif %s then %s end if; "+
			"end process;", q, zero, g.pick(g.bits...),
			g.pick("0", "1"), q, next, e, set)
	case "during":
		// How long the reset takes shows afterwards.
		g.add("process (all) begin if %s then if r = '%s' then %s <= %s; "+
			"end if; end if; end process;", e, g.pick("1", "1", "0"), q,
			next)
	case "none":
		g.add("process (all) begin if %s then %s end if; end process;",
			e, set)
	case "sync":
		g.add("process (all) begin if %s then if %s = '1' then "+
			"%s <= %s; else %s end if; end if; end process;", e, rst, q,
			zero, set)
	case "gated":
		g.add("process (all) begin if %s then if %s then if r = '1' then "+
			"%s <= %s; else %s end if; end if; end if; end process;", e,
			g.boolean(), q, zero, set)
	case "async":
		g.add("process (all) begin if %s = '%s' then %s <= %s; "+
			"elsif %s then %s end if; end process;", rst,
			g.pick("1", "1", "0"), q, zero, e, set)
	case "two":
		g.add("process (all) begin if r = '1' then %s <= %s; "+
			"elsif %s = '1' then %s <= %s; elsif %s then %s end if; "+
			"end process;", q, zero, g.pick(g.bits...), q, next, e, set)
	}
}

// sere returns a sequence of a few cycles.
func (g *sources) sere() string {
	x := func() string {
		return g.boolean() + g.pick("", "", "", "[*2]", "[*0 to 1]")
	}
	return "{" + g.pick(x(), x()+"; "+x(), x()+"; true; "+x(),
		"true[*]; "+x(), "{"+x()+"} | {"+x()+"; "+x()+"}") + "}"
}

func (g *sources) temporal() string {
	x, y, z := g.boolean(), g.boolean(), g.boolean()
	at := g.pick(g.bits[:len(g.regs)]...)
	if g.one(3) {
		x = g.pick("rose(", "fell(", "stable(", "'1' = prev(") + at + ")"
	}
	p := g.pick(
		fmt.Sprintf("always (%s or %s)", x, y),
		fmt.Sprintf("always ((%s) -> (%s))", x, y),
		fmt.Sprintf("never (%s and %s)", x, y),
		fmt.Sprintf("always ((%s) -> next (%s))", x, y),
		fmt.Sprintf("always ((%s) -> next[2] (%s))", x, y),
		fmt.Sprintf("always ((%s) -> next! (%s))", x, y),
		fmt.Sprintf("always ((%s) -> ((%s) until (%s)))", x, y, z),
		fmt.Sprintf("always ((%s) -> ((%s) until! (%s)))", x, y, z),
		fmt.Sprintf("always ((%s) -> eventually! (%s))", x, y),
		fmt.Sprintf("always (%s |-> %s)", g.sere(), g.sere()),
		fmt.Sprintf("always (%s |=> (%s))", g.sere(), y),
		fmt.Sprintf("never %s", g.sere()),
		fmt.Sprintf("next[1] ((%s) or (%s))", x, y),
		fmt.Sprintf("{(%s) or (%s)}", x, y),
		fmt.Sprintf("always ((%s) -> ((%s) before (%s)))", x, y, z),
	)
	if g.one(4) {
		p = "(" + p + ") abort " + g.pick("r", g.bit()) + " = '1'"
	}
	return p
}

// clauses adds many small assertions about the same signals. Together
// they say which states a proof takes for unreachable: a rule that
// forgets one is more likely to be found than with a few long ones.
func (g *sources) clauses() {
	x := func() string {
		if !g.one(3) {
			return g.boolean()
		}
		return g.pick("rose(", "fell(", "'1' = prev(", "'0' = prev(") +
			g.pick("r", "a", "q0", "q1", "q2") + ")"
	}
	for i := range 24 {
		c := "(" + x() + ") or (" + x() + ")"
		if g.one(2) {
			c += " or (" + x() + ")"
		}
		g.add("k%d : assert %s;", i, g.pick("{"+c+"}", "always ("+c+")",
			"always ("+c+")", "next[2] ("+c+")"))
	}
}

// resets adds a reset that r releases later, or that others make too,
// and a register that goes on during the reset.
func (g *sources) resets() {
	if g.one(2) {
		g.declare("rr", "std_logic", "'"+g.pick("0", "1")+"'")
		g.add("process (all) begin if r = '1' then rr <= '1'; "+
			"elsif %s then rr <= %s; end if; end process;", g.clock(),
			g.pick("'0'", "'0'", "rr and q1"))
		g.bits, g.rsts = append(g.bits, "rr"), append(g.rsts, "rr")
	}
	if g.one(2) {
		g.decl += "  signal rn : std_logic;\n"
		g.add("rn <= r %s %s;", g.pick("or", "or", "and"),
			g.pick("a", "q1", "not q1", "q2"))
		g.bits, g.rsts = append(g.bits, "rn"), append(g.rsts, "rn")
	}
	if g.one(2) {
		g.declare("d0", "std_logic", "'0'")
		g.add("process (all) begin if %s then d0 <= %s; end if; "+
			"end process;", g.clock(), g.pick("not d0", "not d0",
			"d0 xor r"))
		g.bits = append(g.bits, "d0")
	}
}

func (g *sources) at() string {
	if g.short || g.one(2) {
		return ""
	}
	return " @(" + g.clock() + ")"
}

// loops adds signals that depend on each other, mostly not both at once:
// an assertion about them is proved without the loop (gates.Cut).
func (g *sources) loops() {
	g.decl += "  signal lp, lq : std_logic;\n"
	x := g.bit() + " = '" + g.pick("0", "1") + "'"
	y := g.pick("not ("+x+")", "not ("+x+")", g.boolean())
	g.add("lp <= %s when %s else %s;", g.expr(), x,
		g.pick("lq", "not lq", "lq and "+g.bit()))
	g.add("lq <= %s when %s else %s;", g.expr(), y,
		g.pick("lp", "lp", "lp xor "+g.bit()))
	g.bits = append(g.bits, "lp", "lq")
}

// looped says that a design of oddDesign has them.
func looped(seed int) bool { return seed%8 == 3 }

var resetName = regexp.MustCompile(`\br\b`)

// oddDesign returns a small design with what has made proofs wrong. A
// plain one has a meaning in every simulator: no signal is unknown once
// its registers have a value, and no register clocks another, where
// delta cycles matter.
func oddDesign(seed uint64, plain bool) string {
	g := &sources{random: &random{env.SplitMix64{State: seed}},
		bits: []string{"q0", "q1", "q2", "a", "r"},
		regs: []string{"q0", "q1", "q2"}, clks: []string{"clk"}}
	g.short = plain && seed%4 < 3
	ports := "clk, r, a"
	if seed%2 == 1 {
		g.edge = g.pick("rising_edge(clk)", "falling_edge(clk)")
	}
	if g.edge == "" && g.one(4) {
		ports += ", clk2"
		g.clks = append(g.clks, "clk2")
	}
	if !plain && g.one(3) {
		g.clks = append(g.clks, "q0")
	}
	if !plain && g.one(4) {
		g.decl += "  signal g : std_logic;\n"
		g.add("g <= %s %s %s;", g.pick(g.clks...), g.pick("and", "or"),
			g.pick("q0", "q1", "not q1", "a", "r"))
		g.clks = append(g.clks, "g")
	}
	// Sources that are not 0 or 1.
	if !plain && g.one(4) {
		g.decl += "  signal u : std_logic;\n"
		g.bits = append(g.bits, "u")
		switch g.pick("open", "dash", "bus", "x") {
		case "dash":
			g.add("u <= %s when %s else '-';", g.bit(), "a = '1'")
		case "x":
			g.add("u <= %s when %s else 'X';", "q0", "q1 = '1'")
		case "bus":
			g.add("u <= q0 when a = '1' else 'Z';")
			g.add("u <= q1 when %s = '%s' else 'Z';", g.pick("a", "q2"),
				g.pick("0", "1"))
		}
	}
	for _, q := range g.regs {
		g.declare(q, "std_logic", "'"+g.pick("0", "1")+"'")
	}
	if g.one(3) {
		g.resets()
	}
	if !plain && looped(int(seed%8)) {
		g.loops()
	}
	extra := g.pick("", "latch", "enum", "int", "mem", "mem", "enum")
	switch extra {
	case "latch":
		g.declare("l", "std_logic", "'0'")
		g.bits = append(g.bits, "l")
		g.add("process (all) begin if %s = '1' then l <= %s; end if; "+
			"end process;", g.pick("clk", "q0", "a",
			g.pick(g.clks...)), g.pick("q0", "q1", "a", "r"))
	case "enum":
		g.decl += "  type state is (idle, one, two);\n"
		g.declare("s", "state", g.pick("idle", "two"))
		g.register("", "s", g.pick("idle", "two"), "s")
		g.b.Reset()
		g.register("", "s", g.pick("idle", "one"), g.pick("one", "idle"))
		if g.one(2) {
			g.b.Reset()
			g.add("process (all) begin if %s then case s is "+
				"when idle => if %s then s <= one; end if; "+
				"when one => s <= %s; when others => %s end case; "+
				"end if; end process;", g.clock(), g.boolean(),
				g.pick("idle", "two"), g.pick("s <= idle;", "null;"))
		}
		g.conds = append(g.conds, "s = idle", "s = two", "s /= one",
			"state'pos(s) <= 2")
	case "int":
		g.decl += "  subtype few is integer range " +
			g.pick("0 to 2", "-1 to 1", "0 to 3") + ";\n"
		g.declare("n", "few", "1")
		g.register("", "n", "1", g.pick("n + 1", "(n + 1) mod 2", "n - 1",
			"0", "(n * 2) rem 3", "abs n"))
		g.conds = append(g.conds, "n = 1", "n <= 2", "n >= 0", "n < 1")
	case "mem":
		g.decl += "  type ram_t is array (0 to 1) of " +
			"std_logic_vector(0 downto 0);\n" +
			"  signal wa, ra : integer range 0 to 1;\n"
		g.declare("ram", "ram_t", `("0", "1")`)
		g.declare("o", "std_logic", "'0'")
		g.add("wa <= 1 when %s else 0;", g.boolean())
		g.add("ra <= 1 when %s else 0;", g.boolean())
		e := g.clock()
		if g.one(2) {
			g.add("process (all) begin if %s then if %s then "+
				"ram(wa)(0) <= %s; end if; o <= ram(ra)(0); end if; "+
				"end process;", e, g.boolean(), g.bit())
		} else {
			g.add("process (all) begin if %s then if %s then "+
				"ram(wa)(0) <= %s; end if; end if; end process;", e,
				g.boolean(), g.bit())
			g.add("o <= ram(ra)(0);")
		}
		g.bits = append(g.bits, "o")
	}
	for _, q := range g.regs {
		g.register("", q, "'"+g.pick("0", "1")+"'", g.expr())
	}
	inside := ""
	if g.one(4) {
		inside = fmt.Sprintf("  p : %s;\n", g.pick(
			"assert always (i = '1' -> next o = '1')",
			"assert always (i = '0' -> next (o = '0' or i = '1'))",
			"assume always (i = '0' or o = '0')",
			"cover {i = '1'; o = '0'}", "restrict {i = '0'[*]}"))
		g.add("gen : for k in 0 to 1 generate\n"+
			"  c : entity work.sub port map (%s, %s, open);\n"+
			"end generate;", g.pick(g.clks...), g.pick("a", "q0", "r"))
	}
	g.decl += "  default clock is " + g.clock() + ";\n"
	for i := range g.pick("", "", "x") {
		g.add("m%d : assume %s%s;", i, g.pick(
			"always ("+g.boolean()+" or "+g.boolean()+")",
			"always not ("+g.boolean()+" and "+g.boolean()+")",
			"always (a = '1' -> next a = '0')",
			"always (r = '0')", "always next[2] ("+g.boolean()+")",
			"never "+g.sere()), g.at())
	}
	n := 3
	if !plain && seed%8 >= 5 {
		n = 0
		g.clauses()
	}
	for i := range n {
		if g.one(5) {
			g.add("c%d : cover %s%s;", i, g.sere(), g.at())
		} else if plain && g.one(6) {
			// Between two edges a delta cycle may violate it.
			g.add("v%d : process (all) begin if %s then assert %s or %s "+
				"report \"v\"; end if; end process;", i, g.clock(),
				g.boolean(), g.boolean())
		} else if !plain && g.one(6) {
			g.add("v%d : assert %s or %s report \"v\";", i, g.boolean(),
				g.boolean())
		} else {
			g.add("p%d : assert %s%s;", i, g.temporal(), g.at())
		}
	}
	src := "library ieee; use ieee.std_logic_1164.all;\n" +
		"entity sub is port (clk, i : in std_logic; " +
		"o : out std_logic); end;\n" +
		"architecture rtl of sub is\n" +
		"  default clock is rising_edge(clk);\nbegin\n" +
		"  process (clk) begin if rising_edge(clk) then o <= i; end if; " +
		"end process;\n" + inside + "end;\n" +
		"library ieee; use ieee.std_logic_1164.all;\n" +
		"entity top is port (" + ports + " : in std_logic; " +
		"y : out std_logic); end;\narchitecture rtl of top is\n" +
		g.decl + "begin\ny <= q0;\n" + g.b.String() + "end;\n"
	// Only what is called a reset is one.
	return resetName.ReplaceAllString(src, "rst")
}

// modes are the rules for first values and resets.
var modes = []model.Options{
	{},
	{KeepInit: true},
	{KeepInit: true, FreeLatches: true, FreeImplied: true},
	{Reset: model.ResetFree},
	{Reset: model.ResetOnce, KeepInit: true},
	{Reset: model.ResetFree, KeepInit: true},
	{Reset: model.ResetOnce},
	{Reset: model.ResetOnce, KeepInit: true, FreeLatches: true,
		FreeImplied: true},
}

// tally counts what TestSound compared.
type tally struct {
	designs, cycles, full, proofs, exact, runs, skipped int
	unknown, x, live, loops, open                       int
}

// judge compares the outcomes for one design with the states that it
// reaches, and returns the names that are wrong.
func judge(t testing.TB, x *design, o model.Options, limit int,
	checks bool, n *tally,
) (wrong []string) {
	t.Helper()
	r, err := prove.Run(x.d, prove.Options{Budget: 3_000_000, Model: o,
		Checks: checks})
	if err != nil {
		t.Fatal(err)
	}
	if r.Model == nil {
		n.skipped++
		return nil
	}
	s := explore(t, x.d, r.Model, o, limit)
	if s == nil {
		n.skipped++
		return nil
	}
	n.designs++
	if r.Model.Encoding == model.Cycle {
		n.cycles++
	}
	if s.full {
		n.full++
	}
	if s.x {
		n.x++
	}
	// A loop that is not proved to be none has any value in the model.
	open := slices.ContainsFunc(r.Props, func(p prove.Property) bool {
		return p.Check != nil && p.Check.Code == diag.SynthCombLoop &&
			p.Status != prove.Proved
	})
	if open {
		n.open++
	}
	cell := map[string]string{}
	for _, id := range s.props {
		name := s.m.Cell(id).Name
		cell[prove.Name(name)] = name
	}
	for i := range r.Props {
		p := &r.Props[i]
		name, ok := cell[p.Name]
		if !ok {
			continue
		}
		bad := s.bad[name]
		switch p.Status {
		case prove.Unknown:
			n.unknown++
		case prove.Proved, prove.Unreachable:
			n.proofs++
			if s.full {
				n.exact++
			}
			if p.Live != nil {
				n.live++
			}
			if bad != "" {
				wrong = append(wrong, fmt.Sprintf("%s is %v, but\n%s",
					p.Name, p.Status, bad))
			}
		default:
			n.runs++
			if s.full && !s.x && !open && bad == "" {
				wrong = append(wrong, fmt.Sprintf(
					"%s is %v (%v encoding, %d steps), but no state has it",
					p.Name, p.Status, r.Model.Encoding, p.Trace.Steps()))
			}
		}
	}
	return wrong
}

// TestSound: package cycle never reaches what is proved not to happen,
// in any state of small designs with many clocks, resets, first values
// and directives, and it reaches all that is refuted or covered.
func TestSound(t *testing.T) {
	var n tally
	for seed := *from; seed < *from+*sound; seed++ {
		src := oddDesign(uint64(seed), false)
		x, why := elaborate("top", looped(seed), text(src))
		if why != "" {
			t.Log(seed, why)
			n.skipped++
			continue
		}
		if looped(seed) {
			n.loops++
		}
		o := modes[env.Intn(&env.SplitMix64{State: uint64(seed) ^ 77},
			len(modes))]
		for _, w := range judge(t, x, o, *soundStates, looped(seed), &n) {
			t.Errorf("seed %d, %+v: %s\n%s", seed, o, w, src)
		}
	}
	t.Logf("%+v", n)
}

// TestForeignCertificates: with the certificates of any other source,
// property, option or first value, also with their model, index and name
// forged, only what is true is proved.
func TestForeignCertificates(t *testing.T) {
	type task struct {
		x *design
		o model.Options
	}
	var tasks []task
	for _, src := range []string{"'1'", "'0'", "b"} {
		x := read(t, "top", text(shapeHead+`
  process (clk) begin
    if rising_edge(clk) then
      if a = '1' then q <= `+src+`; end if;
      z <= q;
    end if;
  end process;
  process (clk, rst) begin
    if rst = '1' then w <= '1'; elsif rising_edge(clk) then w <= `+src+`;
    end if;
  end process;
  p0 : assert always (q = '1');
  p1 : assert always (w = '1');
  p2 : assert always ((q = '1') -> next (z = '1'));
  p3 : assert always ((w = '0') -> eventually! (w = '1'));
  p4 : assert always ((rst = '1') -> eventually! (w = '1'));
  c0 : cover {q = '0'};
end;
`))
		for _, o := range modes[:4] {
			tasks = append(tasks, task{x, o})
		}
	}
	holds := func(s prove.Status) bool {
		return s == prove.Proved || s == prove.Unreachable
	}
	certs := map[string]bool{}
	truth := make([]map[string]bool, len(tasks))
	for i, k := range tasks {
		truth[i] = map[string]bool{}
		for _, p := range k.x.run(t, prove.Options{Model: k.o}).Props {
			truth[i][p.Name] = holds(p.Status)
			certs[string(p.Proof)] = true
			certs[string(p.Live)] = true
		}
	}
	delete(certs, "")
	// forge gives a certificate the head of one about property i of g.
	forge := func(c string, g *aig.Graph, i int) string {
		x := proof.Certificate{Index: i, Property: g.Props[i].Name}
		head, _, _ := strings.Cut(string(x.Encode(g)), "depth ")
		return head + c[strings.Index(c, "depth "):]
	}
	kept, tried, right := 0, 0, 0
	for i, k := range tasks {
		m := k.x.run(t, prove.Options{Model: k.o})
		g := m.Bits.Graph
		for _, c := range slices.Sorted(maps.Keys(certs)) {
			for _, forged := range []bool{false, true} {
				r := k.x.run(t, prove.Options{Model: k.o, Budget: 1,
					Known: func(name string) []byte {
						if !forged {
							return []byte(c)
						}
						n := strings.TrimSuffix(name, prove.LiveSuffix)
						j := slices.IndexFunc(m.Props,
							func(p prove.Property) bool { return p.Name == n })
						if n == name {
							return []byte(forge(c, g, j))
						}
						return []byte(forge(c, g.LiveToSafe(
							m.Model.PropInfo[j].Live), 0))
					}})
				for _, p := range r.Props {
					tried++
					if !holds(p.Status) {
						continue
					}
					kept++
					if forged {
						right++
					}
					if !truth[i][p.Name] {
						t.Errorf("%+v: %s is %v with\n%s", k.o, p.Name,
							p.Status, c)
					}
				}
			}
		}
	}
	if right == 0 {
		t.Error("no forged head is accepted: the test shows nothing")
	}
	t.Logf("%d certificates, tried %d times, right %d times, %d of them "+
		"with a forged head", len(certs), tried, kept, right)
}
