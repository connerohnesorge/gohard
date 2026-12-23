package check_test

import (
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// TestResetJudge asks which runs a proof leaves out because it takes an
// input for a reset. Each design is made at random as VHDL and as
// functions in Go at once. The judge decides from the functions, by the
// rules of docs/formal.md, which inputs are resets, and visits every
// state of every run that is left. It shares nothing with synthesis, the
// model or the proofs, and does not ask them which resets they found.

var (
	resetDesigns = flag.Int("check.resets", 200,
		"random designs of TestResetJudge")
	resetFrom = flag.Int("check.resetsfrom", 0,
		"the first design of TestResetJudge")
)

// now is what an expression reads: the inputs, a bit each, and the
// registers.
type now struct {
	in int
	st [regs]int
	// While age is not 0 the inputs have just changed from old, and only
	// age-1 delta cycles are over since. See delayed.
	old, age int
	// boot: no process ran yet, so a signal has its declared value.
	boot bool
}

// regs is the most registers of a design.
const regs = 6

// A sig is a condition as VHDL and in Go.
type sig struct {
	text  string
	is    func(w *now) bool
	reads int // the inputs
}

// given is what the reset without a clock gives f.
func (f *flop) given(w *now) int {
	if f.load != nil {
		return f.load(w)
	}
	return f.clear
}

// A flop is a register. Its value is a bit, two bits or one of three
// literals.
type flop struct {
	name   string
	kind   int // values: 2, 4 or 3
	init   int
	clear  int                // the value of async
	fixed  bool               // nothing loads it: see tidy
	glitch bool               // see wakes
	parts  bool               // see extra
	tied   bool               // by a reset that is always active
	first  int                // while tied: what the declaration writes
	boot   *sig               // what resets it at first: see booted
	async  *sig               // nil if there is none
	load   func(w *now) int   // what async gives, nil if it is clear
	next   func(w *now) int   // at the clock edge
	direct int                // 1 + the input that is the whole of async
	low    bool               // at which level
	wrote  int                // 1 + the input a clocked reset names, or stageName
	at     int                // at which level
	decl   func(v int) string // a literal
}

type rtlMaker struct {
	*env.SplitMix64
	ins    []string
	flops  []*flop
	b      strings.Builder
	decl   string
	kinds  map[string]int // what was made
	assume *sig
	theme  int    // see chained
	depth  int    // of the signals that follow an input: see late
	record string // the port that has the inputs as fields, "" for none
	claim  *sig   // one more property, which only a moment violates
}

func (g *rtlMaker) n(n int) int { return env.Intn(g.SplitMix64, n) }

func (g *rtlMaker) pick(xs ...string) string { return xs[g.n(len(xs))] }

// input is input i at a level.
func (g *rtlMaker) input(i int, low bool) sig {
	want, v := 1, "1"
	if low {
		want, v = 0, "0"
	}
	return sig{g.ins[i] + " = '" + v + "'",
		func(w *now) bool { return w.in>>i&1 == want }, 1 << i}
}

func both(op string, a, b sig) sig {
	return sig{"(" + a.text + " " + op + " " + b.text + ")",
		func(w *now) bool {
			switch op {
			case "and":
				return a.is(w) && b.is(w)
			case "or":
				return a.is(w) || b.is(w)
			}
			return a.is(w) != b.is(w)
		}, a.reads | b.reads}
}

// bit is a condition on register i.
func (g *rtlMaker) bit(i int) sig {
	f := g.flops[i]
	switch v := g.n(f.kind); f.kind {
	case 4:
		if k := g.n(3); k < 2 {
			v &= 1
			return sig{fmt.Sprintf("%s(%d) = '%d'", f.name, k, v),
				func(w *now) bool { return w.st[i]>>k&1 == v }, 0}
		}
		fallthrough
	default:
		return sig{f.name + " = " + f.decl(v),
			func(w *now) bool { return w.st[i] == v }, 0}
	}
}

// any is a condition on inputs and the registers that exist.
func (g *rtlMaker) any(depth int) sig {
	if depth > 0 && g.n(2) == 0 {
		return both(g.pick("and", "or", "xor", "and"), g.any(depth-1),
			g.any(depth-1))
	}
	if len(g.flops) > 0 && g.n(5) < 2 {
		return g.bit(g.n(len(g.flops)))
	}
	return g.input(g.n(len(g.ins)), g.n(2) == 0)
}

// value is an expression with a value of f, which is register i.
func (g *rtlMaker) value(f *flop, i int) (string, func(w *now) int) {
	c := g.any(1)
	x, y := g.n(f.kind), g.n(f.kind)
	switch f.kind {
	case 2:
		switch g.n(4) {
		case 0:
			k := g.n(len(g.ins))
			return g.ins[k], func(w *now) int { return w.in >> k & 1 }
		case 1:
			k := g.n(len(g.ins))
			return f.name + " xor " + g.ins[k], func(w *now) int {
				return w.st[i] ^ w.in>>k&1
			}
		case 2:
			k := g.n(len(g.ins))
			return f.name + " and " + g.ins[k], func(w *now) int {
				return w.st[i] & (w.in >> k & 1)
			}
		}
		return "not " + f.name, func(w *now) int { return 1 - w.st[i] }
	case 4:
		if g.n(2) == 0 {
			return fmt.Sprintf("%s(0) & %s(1)", f.name, f.name),
				func(w *now) int {
					return w.st[i]&1<<1 | w.st[i]>>1
				}
		}
		return fmt.Sprintf("%s(0) & not %s(1)", f.name, f.name),
			func(w *now) int { return w.st[i]&1<<1 | 1 - w.st[i]>>1 }
	}
	// A choice of literals needs a statement: see body.
	_ = c
	return f.decl(x), func(*now) int { return []int{x, y}[0] }
}

// body are statements that load f without its reset.
func (g *rtlMaker) body(f *flop, i int) (string, func(w *now) int) {
	hold := func(w *now) int { return w.st[i] }
	set := func(c sig, v int, more func(w *now) int) (string,
		func(w *now) int,
	) {
		return "if " + c.text + " then " + f.name + " <= " + f.decl(v) +
				"; end if;", func(w *now) int {
				if c.is(w) {
					return v
				}
				return more(w)
			}
	}
	switch g.n(4) {
	case 0:
		return set(g.any(1), g.n(f.kind), hold)
	case 1:
		// A state machine.
		var s strings.Builder
		var arms []func(w *now) int
		if f.kind != 2 {
			fmt.Fprintf(&s, "case %s is ", f.name)
			for v := range f.kind {
				t, a := set(g.any(0), g.n(f.kind), hold)
				if v == f.kind-1 && g.n(2) == 0 {
					t, a = "null;", hold
				}
				which := f.decl(v)
				if v == f.kind-1 {
					which = "others"
				}
				fmt.Fprintf(&s, "when %s => %s ", which, t)
				arms = append(arms, a)
			}
			s.WriteString("end case;")
			return s.String(), func(w *now) int {
				return arms[w.st[i]](w)
			}
		}
	case 2:
		if f.kind != 3 {
			c := g.any(0)
			t, v := g.value(f, i)
			return "if " + c.text + " then " + f.name + " <= " + t +
					"; end if;", func(w *now) int {
					if c.is(w) {
						return v(w)
					}
					return w.st[i]
				}
		}
	}
	if f.kind == 3 {
		x, y := g.n(3), g.n(3)
		c := g.any(1)
		return "if " + c.text + " then " + f.name + " <= " + f.decl(x) +
				"; else " + f.name + " <= " + f.decl(y) + "; end if;",
			func(w *now) int {
				if c.is(w) {
					return x
				}
				return y
			}
	}
	t, v := g.value(f, i)
	return f.name + " <= " + t + ";", v
}

// alias gives the condition of a reset a signal of its own at times.
func (g *rtlMaker) alias(c sig) sig {
	if g.n(5) != 0 {
		return c
	}
	n := fmt.Sprintf("%s%d", g.pick("rst_i", "x"), len(g.kinds)+
		strings.Count(g.decl, "\n"))
	g.decl += "  signal " + n + " : std_logic;\n"
	fmt.Fprintf(&g.b, "  %s <= '1' when %s else '0';\n", n, c.text)
	return sig{n + " = '1'", c.is, c.reads}
}

// What the first registers of a design are, as at random they rarely are.
const (
	chained  = 1 + iota // a register that follows an input resets another
	releases            // one loads what depends on its own reset
)

// flop adds a register.
func (g *rtlMaker) flop() {
	i := len(g.flops)
	f := &flop{name: fmt.Sprintf("q%d", i), kind: 2 + g.n(3)}
	first, second := i == 0 && g.theme != 0, i == 1 && g.theme != 0
	if first {
		f.kind = 2
	}
	typ := map[int]string{2: "std_logic",
		4: "std_logic_vector(1 downto 0)", 3: "state_t"}[f.kind]
	f.decl = func(v int) string {
		switch f.kind {
		case 2:
			return fmt.Sprintf("'%d'", v)
		case 4:
			return fmt.Sprintf("\"%02b\"", v)
		}
		return []string{"idle", "run", "stop"}[v]
	}
	f.init, f.clear = g.n(f.kind), g.n(f.kind)
	g.decl += fmt.Sprintf("  signal %s : %s := %s;\n", f.name, typ,
		f.decl(f.init))
	// The source of the reset: mostly the first two inputs.
	in, low := g.n(len(g.ins)), g.n(2) == 0
	if g.n(3) > 0 {
		in = g.n(2)
	}
	if g.n(3) > 0 {
		low = strings.Contains(g.ins[in], "n")
	}
	c, what := g.input(in, low), "input"
	switch k := g.n(10); {
	case first:
		if g.theme == chained && g.n(3) == 0 {
			in = len(g.ins) - 1 // plain data
		}
		c = g.input(in, low)
	case second && g.theme == chained:
		c, what = g.bit(0), "register"
	case second:
		c = g.input(0, low)
	case k == 0:
		c, what = both("and", c, g.any(0)), "and"
	case k == 1:
		c, what = both("or", c, g.any(0)), "or"
	case k < 5 && i > 0:
		c, what = g.bit(g.n(i)), "register"
	}
	stage := 0
	if what == "register" {
		for j, r := range g.flops {
			for k, n := range []string{r.name, r.name + "(1)"} {
				if strings.HasPrefix(c.text, n+" = '") ||
					strings.HasPrefix(c.text, n+"(0) = '") {
					stage = stageName(j, k)
					low = strings.HasSuffix(c.text, "'0'")
				}
			}
		}
	}
	c = g.alias(c)
	kind := g.pick("none", "sync", "sync", "async", "async", "gated",
		"last", "copy", "copy")
	switch {
	case first:
		kind = "copy"
	case second && g.theme == chained:
		kind = g.pick("sync", "async", "async", "gated")
	case second:
		kind = "async"
	}
	if kind == "copy" && f.kind != 2 {
		kind = "sync"
	}
	g.kinds[kind+" "+what]++
	zero := f.name + " <= " + f.decl(f.clear) + ";"
	g.flops = append(g.flops, f)
	text, next := g.body(f, i)
	if second && g.theme == releases {
		x, more, load := g.input(0, !low), text, next
		text = "if " + x.text + " then " + more + " end if;"
		next = func(w *now) int {
			if x.is(w) {
				return load(w)
			}
			return w.st[i]
		}
	}
	f.next = next
	reset := func(w *now) int {
		if c.is(w) {
			return f.clear
		}
		return next(w)
	}
	if slices.Contains([]string{"sync", "last", "gated"}, kind) {
		f.wrote, f.at = stage, 0
		if stage < 0 && !low {
			f.at = 1
		}
		for i := range 2 * len(g.ins) {
			// Is the condition just this input at this level?
			same := what != "register"
			for in := range 1 << len(g.ins) {
				same = same && c.is(&now{in: in}) == (in>>(i/2)&1 == i%2)
			}
			if same {
				f.wrote, f.at = 1+i/2, i%2
			}
		}
	}
	switch kind {
	case "none":
		fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) "+
			"then %s end if; end process;\n", text)
	case "sync":
		f.next = reset
		fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) "+
			"then if %s then %s else %s end if; end if; end process;\n",
			c.text, zero, text)
	case "last":
		f.next = reset
		fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) "+
			"then %s if %s then %s end if; end if; end process;\n",
			text, c.text, zero)
	case "gated":
		en := g.any(0)
		f.next = func(w *now) int {
			if en.is(w) {
				return reset(w)
			}
			return w.st[i]
		}
		fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) "+
			"then if %s then if %s then %s else %s end if; end if; "+
			"end if; end process;\n", en.text, c.text, zero, text)
	case "copy":
		// Like the registers of a synchronizer.
		en := sig{"true", func(*now) bool { return true }, 0}
		if g.n(4) == 0 {
			en = g.any(0)
		}
		inv := g.n(3) == 0
		on, off := "'1'", "'0'"
		if inv {
			on, off = off, on
		}
		f.next = func(w *now) int {
			switch {
			case !en.is(w):
				return w.st[i]
			case c.is(w) != inv:
				return 1
			}
			return 0
		}
		fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) "+
			"then if %s then if %s then %s <= %s; else %s <= %s; "+
			"end if; end if; end if; end process;\n", en.text, c.text,
			f.name, on, f.name, off)
	case "async":
		f.async = &c
		if what == "input" {
			f.direct, f.low = in+1, low
		}
		fmt.Fprintf(&g.b, "  process (all) begin if %s then %s "+
			"elsif rising_edge(clk) then %s end if; end process;\n",
			c.text, zero, text)
	}
}

// extra adds what flop never makes: a register whose reset without a
// clock has logic in front of it or loads a value, and that reads what
// resets it in its other branch too, with one that samples that; or one
// of which each bit has a reset of its own. It draws from x, so that all
// other designs stay as they were.
func (g *rtlMaker) extra(x *env.SplitMix64) {
	was := g.SplitMix64
	g.SplitMix64 = x
	defer func() { g.SplitMix64 = was }()
	i := len(g.flops)
	if g.n(3) == 0 {
		f := &flop{name: fmt.Sprintf("q%d", i), kind: 4, init: g.n(4),
			parts: true}
		f.decl = func(v int) string { return fmt.Sprintf("\"%02b\"", v) }
		g.decl += fmt.Sprintf("  signal %s : std_logic_vector(1 downto 0)"+
			" := %s;\n", f.name, f.decl(f.init))
		g.flops = append(g.flops, f)
		var bits [2]func(w *now) int
		g.b.WriteString("  process (clk) begin if rising_edge(clk) then")
		for k := range bits {
			en := sig{"true", func(*now) bool { return true }, 0}
			if g.n(3) == 0 {
				en = g.any(0)
			}
			c, v := g.input(g.n(2), g.n(2) == 0), g.n(2)
			d := g.any(1)
			fmt.Fprintf(&g.b, " if %s then if %s then %s(%d) <= '%d'; "+
				"elsif %s then %[3]s(%[4]d) <= '1'; else %[3]s(%[4]d) <= "+
				"'0'; end if; end if;", en.text, c.text, f.name, k, v,
				d.text)
			bits[k] = func(w *now) int {
				switch {
				case !en.is(w):
					return w.st[i] >> k & 1
				case c.is(w):
					return v
				case d.is(w):
					return 1
				}
				return 0
			}
		}
		g.b.WriteString(" end if; end process;\n")
		f.next = func(w *now) int { return bits[0](w) | bits[1](w)<<1 }
		g.kinds["parts"]++
		return
	}
	c := g.input(g.n(2), g.n(2) == 0)
	what := g.pick("and", "or", "load", "load")
	if what != "load" {
		c = both(what, c, g.input(g.n(len(g.ins)), g.n(2) == 0))
	}
	decl := func(v int) string { return fmt.Sprintf("'%d'", v) }
	add := func() *flop {
		f := &flop{name: fmt.Sprintf("q%d", len(g.flops)), kind: 2,
			init: g.n(2), clear: g.n(2), decl: decl}
		g.decl += fmt.Sprintf("  signal %s : std_logic := %s;\n", f.name,
			decl(f.init))
		g.flops = append(g.flops, f)
		return f
	}
	// It samples the reset or an input of it.
	d := c
	if g.n(2) == 0 {
		for in := range g.ins {
			if c.reads>>in&1 != 0 {
				d = g.input(in, g.n(2) == 0)
			}
		}
	}
	add().next = func(w *now) int { return map[bool]int{true: 1}[d.is(w)] }
	fmt.Fprintf(&g.b, "  process (clk) begin if rising_edge(clk) then "+
		"if %s then q%d <= '1'; else q%[2]d <= '0'; end if; end if; "+
		"end process;\n", d.text, i)
	f, k := add(), i+1
	f.async = &c
	zero := decl(f.clear)
	if what == "load" {
		j := g.n(i + 1)
		if g.n(3) == 0 || g.flops[j].kind != 2 {
			j = i
		}
		f.load, zero = func(w *now) int { return w.st[j] }, g.flops[j].name
	}
	// At one level of an input a constant.
	e := g.input(g.n(2), g.n(2) == 0)
	if g.n(2) == 0 {
		e = both(g.pick("and", "or", "xor"), c, g.any(0))
	}
	v, more := g.n(2), g.any(1)
	f.next = func(w *now) int {
		switch {
		case e.is(w):
			return v
		case more.is(w):
			return 1
		}
		return 0
	}
	fmt.Fprintf(&g.b, "  process (all) begin if %s then q%d <= %s; elsif "+
		"rising_edge(clk) then if %s then q%[2]d <= '%[5]d'; elsif %s then "+
		"q%[2]d <= '1'; else q%[2]d <= '0'; end if; end if; "+
		"end process;\n", c.text, k, zero, e.text, v, more.text)
	g.kinds["extra "+what]++
}

// delayed is c by way of a signal: it changes one delta cycle after what
// c reads.
func (g *rtlMaker) delayed(c sig) sig {
	n := fmt.Sprintf("v%d", strings.Count(g.decl, "\n"))
	g.decl += "  signal " + n + " : std_logic;\n"
	fmt.Fprintf(&g.b, "  %s <= '1' when %s else '0';\n", n, c.text)
	return sig{n + " = '1'", func(w *now) bool {
		x := *w
		switch w.age {
		case 0:
		case 1:
			x.in, x.age = w.old, 0
		default:
			x.age--
		}
		return c.is(&x)
	}, c.reads}
}

// late adds a register that reads its own reset more than once, by ways
// that take a different time. It draws from x, as extra does.
func (g *rtlMaker) late(x *env.SplitMix64) {
	was := g.SplitMix64
	g.SplitMix64 = x
	defer func() { g.SplitMix64 = was }()
	in, low, i := g.n(2), g.n(2) == 0, len(g.flops)
	c := g.input(in, low)
	what, reset := "late", c
	if g.n(4) == 0 {
		reset, what = both("and", c, g.input(g.n(len(g.ins)),
			g.n(2) == 0)), "late and"
	}
	if g.n(4) == 0 {
		reset = g.delayed(reset)
	}
	// The ways: at rest each says whether the input is active.
	ways := []sig{c, g.delayed(c)}
	g.depth = 2
	switch g.n(3) {
	case 0:
		ways, g.depth = append(ways, g.delayed(ways[1])), 3
	case 1:
		// It is never so but for a moment.
		pulse := g.delayed(both("xor", c, ways[1]))
		ways, g.depth = append(ways, both("or", pulse, c)), 3
	}
	k := g.n(len(ways))
	e := both("xor", ways[k], ways[(k+1+g.n(len(ways)-1))%len(ways)])
	if g.n(4) == 0 {
		e = both(g.pick("and", "or"), ways[k], g.any(0))
	}
	f := &flop{name: fmt.Sprintf("q%d", i), kind: 2, init: g.n(2),
		clear: g.n(2), async: &reset,
		decl: func(v int) string { return fmt.Sprintf("'%d'", v) }}
	if what == "late" {
		f.direct, f.low = in+1, low
	}
	g.decl += fmt.Sprintf("  signal %s : std_logic := %s;\n", f.name,
		f.decl(f.init))
	g.flops = append(g.flops, f)
	v, hold := 1-f.clear, g.n(2) == 0
	f.next = func(w *now) int {
		switch {
		case e.is(w):
			return v
		case hold:
			return w.st[i]
		}
		return f.clear
	}
	other := f.name
	if !hold {
		other = f.decl(f.clear)
	}
	fmt.Fprintf(&g.b, "  process (all) begin if %s then %s <= %s; elsif "+
		"rising_edge(clk) then if %s then %[2]s <= %[5]s; else %[2]s <= "+
		"%[6]s; end if; end if; end process;\n", reset.text, f.name,
		f.decl(f.clear), e.text, f.decl(v), other)
	g.kinds[what]++
	g.never(f, i, v)
}

// never claims that register i does not have the value v.
func (g *rtlMaker) never(f *flop, i, v int) {
	g.claim = &sig{f.name + " /= " + f.decl(v),
		func(w *now) bool { return w.st[i] != v }, 0}
}

// booted adds a register that logic resets whose signal has a declared
// value: in a simulation it is there before the logic has run.
func (g *rtlMaker) booted(x *env.SplitMix64) {
	was := g.SplitMix64
	g.SplitMix64 = x
	defer func() { g.SplitMix64 = was }()
	i, first := len(g.flops), g.n(2)
	never := sig{"false", func(*now) bool { return false }, 0}
	c := never
	if g.n(3) == 0 {
		c = g.any(1)
	}
	n := fmt.Sprintf("b%d", strings.Count(g.decl, "\n"))
	g.decl += fmt.Sprintf("  signal %s : std_logic := '%d';\n", n, first)
	fmt.Fprintf(&g.b, "  %s <= '1' when %s else '0';\n", n, c.text)
	reset := sig{n + " = '1'", func(w *now) bool {
		if w.boot {
			return first == 1
		}
		return c.is(w)
	}, c.reads}
	if g.n(3) == 0 {
		reset = both("and", reset, g.any(0))
	}
	zero := g.n(2)
	f := &flop{name: fmt.Sprintf("q%d", i), kind: 2, init: 1 - zero,
		clear: zero, async: &reset, boot: &reset,
		decl: func(v int) string { return fmt.Sprintf("'%d'", v) }}
	g.decl += fmt.Sprintf("  signal %s : std_logic := %s;\n", f.name,
		f.decl(f.init))
	g.flops = append(g.flops, f)
	d := g.any(1)
	f.next = func(w *now) int {
		if d.is(w) {
			return f.init
		}
		return w.st[i]
	}
	fmt.Fprintf(&g.b, "  process (all) begin if %s then %s <= %s; elsif "+
		"rising_edge(clk) then if %s then %[2]s <= %[5]s; end if; end if; "+
		"end process;\n", reset.text, f.name, f.decl(f.clear), d.text,
		f.decl(f.init))
	g.kinds["booted"]++
	g.never(f, i, f.clear)
}

// stageName is flop.wrote for bit k of register q.
func stageName(q, k int) int { return -1 - 2*q - k }

// A claim is a property: always c, or always (a -> next c), or that c
// is never the case at an edge, or that c holds whenever all is settled.
type claim struct {
	kind string // "always", "next", "cover" or "rest"
	a, c sig
	text string
}

// A taken reset is an input with the level at which it is active.
type taken struct {
	in    int
	low   bool
	depth int // registers on the way
}

// saysReset is the rule for names in docs/formal.md.
func saysReset(name string) bool {
	name = regexp.MustCompile("first|burst|worst|thirst").
		ReplaceAllString(name, "")
	return strings.Contains(name, "rst") || strings.Contains(name, "reset")
}

// every calls f with all values of the inputs and registers.
func (g *rtlMaker) every(f func(w now) bool) bool {
	var regs func(w now, i int) bool
	regs = func(w now, i int) bool {
		if i == len(g.flops) {
			for w.in = range 1 << len(g.ins) {
				if !f(w) {
					return false
				}
			}
			return true
		}
		for v := range g.flops[i].kind {
			if f := g.flops[i]; f.fixed && v != f.init {
				continue
			}
			w.st[i] = v
			if !regs(w, i+1) {
				return false
			}
		}
		return true
	}
	return regs(now{}, 0)
}

// tidy leaves out what the hardware does not have: a reset that is never
// active, and other values of what nothing ever loads, which is no
// register but the constant that its declaration gives.
func (g *rtlMaker) tidy() {
	for again := true; again; {
		again = false
		for i, f := range g.flops {
			if f.async != nil && g.every(func(w now) bool {
				return !f.async.is(&w)
			}) {
				f.async, f.direct, again = nil, 0, true
			}
			if f.async != nil && f.load == nil && g.every(func(w now) bool {
				return f.async.is(&w)
			}) {
				// The constant that the reset gives.
				f.first = f.init
				f.glitch = f.glitch || f.init != f.clear
				f.fixed, f.tied, f.init, again = true, true, f.clear, true
				f.async, f.direct = nil, 0
				f.next = func(w *now) int { return w.st[i] }
			}
			if !f.fixed && f.async == nil && g.every(func(w now) bool {
				return f.next(&w) == w.st[i]
			}) {
				f.fixed, again = true, true
			}
		}
	}
}

// loose returns the design as it is if synthesis does not see that a
// register never changes.
func (g *rtlMaker) loose() *rtlMaker {
	x := *g
	x.flops = nil
	for _, f := range g.flops {
		f := *f
		f.fixed = f.fixed && f.tied
		x.flops = append(x.flops, &f)
	}
	return &x
}

// wakes says whether a declared value may act at time 0 although a reset
// replaces it there: a simulation has it for a moment, in which it may
// reset another register, and the hardware need not.
func (g *rtlMaker) wakes(declared bool) bool {
	for i, f := range g.flops {
		if f.glitch || f.boot != nil || f.load != nil {
			return true
		}
		if !declared || f.async == nil || f.init == f.clear {
			continue
		}
		for _, other := range g.flops {
			if other.async != nil && !g.every(func(w now) bool {
				x := w
				x.st[i] = f.clear
				return other.async.is(&w) == other.async.is(&x)
			}) {
				return true
			}
		}
	}
	return false
}

// gives says what register q gets at an edge while src has the level: a
// constant always, or a constant or, for want of an enable, nothing.
func (g *rtlMaker) gives(q int, src func(w *now) int, level int) (always,
	enabled bool,
) {
	return g.partGives(q, 3, src, level)
}

// opposed says whether some bit of register q gets a constant while src
// has the level and not at the other one. gated is the same for one that
// an enable gates. While its own reset is active it gets nothing.
func (g *rtlMaker) opposed(q int, src func(w *now) int, level int) (sure,
	gated bool,
) {
	f := g.flops[q]
	from := func(w *now) int {
		if f.async != nil && f.async.is(w) {
			return -1
		}
		return src(w)
	}
	some := !g.every(func(w now) bool { return from(&w) != 1-level })
	for _, part := range []int{1, 2, 3} {
		if f.kind != 4 && part != 3 || !some {
			continue
		}
		this, held := g.partGives(q, part, from, level)
		other, too := g.partGives(q, part, from, 1-level)
		sure, gated = sure || this && !other, gated || held && !too
	}
	return sure, gated
}

// partGives is gives for the bits in part.
func (g *rtlMaker) partGives(q, part int, src func(w *now) int, level int,
) (always, enabled bool) {
	val, held := -1, false
	ok := g.every(func(w now) bool {
		if src(&w) != level {
			return true
		}
		v := g.flops[q].next(&w) & part
		w.st[q] &= part // to compare with
		if v == w.st[q] && val != v {
			held = true // or the constant is another one
			return true
		}
		if val < 0 {
			val = v
		}
		return v == val
	})
	if !ok || val < 0 {
		return false, false
	}
	if held {
		// Once more, now that the constant is known.
		held = !g.every(func(w now) bool {
			return src(&w) != level || g.flops[q].next(&w)&part == val
		})
	}
	return !held, true
}

// follows says whether bit k of register q gets the value of src at each
// edge, or the inverse, like the stage of a synchronizer.
func (g *rtlMaker) follows(q, k int, src func(w *now) int) (inverse, ok bool,
) {
	f := g.flops[q]
	if f.async != nil || f.kind == 2 && k > 0 {
		return false, false
	}
	for _, inv := range []int{0, 1} {
		var seen [2]bool
		if g.every(func(w now) bool {
			v := f.next(&w) >> k & 1
			seen[v] = true
			return v == src(&w)^inv
		}) && seen[0] && seen[1] {
			return inv == 1, true
		}
	}
	return false, false
}

// clears says whether the condition async gives a bit of f a constant.
func (g *rtlMaker) clears(f *flop) bool {
	if f.load == nil {
		return true
	}
	for k := range 2 {
		for v := range 2 {
			if (f.kind > 2 || k == 0) && g.every(func(w now) bool {
				return !f.async.is(&w) || f.load(&w)>>k&1 == v
			}) {
				return true
			}
		}
	}
	return false
}

// resets returns the inputs that docs/formal.md takes for resets.
func (g *rtlMaker) resets() []taken {
	var out []taken
	for in, name := range g.ins {
		// What an assumption reads is none, unless it does not matter.
		if g.assume != nil && !g.every(func(w now) bool {
			x := w
			x.in ^= 1 << in
			return g.assume.is(&w) == g.assume.is(&x)
		}) {
			continue
		}
		called := saysReset(name)
		var on, sure [2]bool // by the level of the input
		// What a part of a register or one with an own reset has.
		var against, gated [2]bool
		var depth [2]int
		type source struct {
			of    func(w *now) int
			inv   int
			depth int
			name  int // as in flop.wrote
			reg   int // the bit of a register it is, if depth is not 0
			bit   int
		}
		all := []source{
			{func(w *now) int { return w.in >> in & 1 }, 0, 0, in + 1,
				0, 0},
		}
		seen := map[int]bool{}
		for k := 0; k < len(all); k++ {
			s := all[k]
			for q, f := range g.flops {
				if f.async != nil {
					if s.depth > 0 && !called {
						continue
					}
					whole := false
					for level := range 2 {
						// The whole condition is the source.
						if g.every(func(w now) bool {
							return f.async.is(&w) == (s.of(&w) == level)
						}) {
							whole = true
							if !called && !g.clears(f) {
								// It loads a signal, so it is none,
								// but speaks against the other level.
								against[level^s.inv] = true
								continue
							}
							on[level^s.inv] = true
							sure[level^s.inv] = true
							depth[level^s.inv] = max(
								depth[level^s.inv],
								s.depth,
							)
						}
						// Its clock may bring a constant all the same.
						if f.async.reads>>in&1 != 0 || s.depth > 0 &&
							!g.every(func(w now) bool {
								x := w
								x.st[s.reg] ^= 1 << s.bit
								return f.async.is(&w) == f.async.is(&x)
							}) {
							continue
						}
						this, _ := g.gives(q, s.of, level)
						other, _ := g.gives(q, s.of, 1-level)
						if this && !other {
							sure[level^s.inv] = true
							depth[level^s.inv] = max(
								depth[level^s.inv], s.depth)
						}
					}
					for level := range 2 {
						if s.depth > 0 || whole {
							break
						}
						x, y := g.opposed(q, s.of, level)
						against[level] = against[level] || x
						gated[level] = gated[level] || y
					}
					continue
				}
				if !called {
					continue
				}
				var always, enabled [2]bool
				for level := range 2 {
					always[level], enabled[level] = g.gives(q, s.of, level)
				}
				for k := range 2 {
					n := stageName(q, k)
					inv, ok := g.follows(q, k, s.of)
					if !ok || seen[n] {
						continue
					}
					seen[n] = true
					x := source{func(w *now) int { return w.st[q] >> k & 1 },
						s.inv, s.depth + 1, n, q, k}
					if inv {
						x.inv ^= 1
					}
					all = append(all, x)
				}
				for level := range 2 {
					x, y := g.opposed(q, s.of, level)
					against[level^s.inv] = against[level^s.inv] || x
					gated[level^s.inv] = gated[level^s.inv] || y
					if f.parts && (x || y) {
						// Each bit is a register.
						on[level^s.inv] = true
						sure[level^s.inv] = sure[level^s.inv] || x
						depth[level^s.inv] = max(depth[level^s.inv], s.depth)
					}
					// Whoever gets one at both levels is not reset.
					named := f.wrote == s.name && f.at == level
					if enabled[level] && named && !enabled[1-level] ||
						always[level] && !always[1-level] {
						on[level^s.inv] = true
						depth[level^s.inv] = max(depth[level^s.inv], s.depth)
					}
					if always[level] && !always[1-level] {
						sure[level^s.inv] = true
					}
				}
			}
		}
		// What an enable gates counts only if nothing else is a reset.
		if sure[0] || sure[1] {
			on = sure
		}
		if on[0] != on[1] {
			level := 1
			if on[0] {
				level = 0
			}
			d := depth[level]
			if against[1-level] || !sure[level] && gated[1-level] {
				continue
			}
			out = append(out, taken{in, on[0], d})
		}
	}
	return out
}

// settle applies the asynchronous resets. All see the same moment, as
// processes do, so one may act on another by a value that is gone then.
// The condition of one reads registers before it only.
func (g *rtlMaker) settle(w now) now {
	for {
		next := w
		for i, f := range g.flops {
			if f.async != nil && f.async.is(&w) {
				next.st[i] = f.given(&w)
			}
		}
		if next == w {
			return w
		}
		w = next
	}
}

// point is a point of a run.
type point struct {
	st    [regs]int
	left  int // edges with every reset active that are to come
	off   int // the inputs that are released for good
	since int // the claims whose left side held at the last edge
}

// judge visits the runs that a proof has to cover and returns how each
// claim fails in one, "" if it does not.
func (g *rtlMaker) judge(cs []claim, rs []taken, once, declared bool,
) []string {
	bad := make([]string, len(cs))
	from := map[point]point{}
	said := map[point]string{}
	var work []point
	edges := 0
	mask, level := 0, 0
	for _, r := range rs {
		edges = max(edges, r.depth+1)
		mask |= 1 << r.in
		if !r.low {
			level |= 1 << r.in
		}
	}
	visit := func(p, by point, how string) {
		if _, ok := from[p]; !ok {
			from[p], said[p] = by, how
			work = append(work, p)
		}
	}
	fail := func(i int, p point, how string) {
		if bad[i] != "" {
			return
		}
		lines := []string{how}
		for {
			lines = append(lines, fmt.Sprintf("%v %s", p.st, said[p]))
			q := from[p]
			if q == p {
				break
			}
			p = q
		}
		slices.Reverse(lines)
		bad[i] = strings.Join(lines, "\n  ")
	}
	// What resets without a clock may change at the moment of an edge.
	moment := 0
	for _, f := range g.flops {
		if f.async != nil {
			moment |= f.async.reads
		}
	}
	// ok says whether the inputs may be in at p, and what is released.
	ok := func(p point, in int) (int, bool) {
		active := in&mask ^ ^level&mask // the bits of active resets
		if p.left > 0 {
			return p.off, active == mask
		}
		if !once {
			return 0, true
		}
		return p.off | mask&^active, active&p.off == 0
	}
	inputs := 1 << len(g.ins)
	start := func(st [regs]int) {
		for i, f := range g.flops {
			if f.fixed {
				st[i] = f.init
			}
		}
		p := point{st: st, left: edges}
		visit(p, p, "start")
	}
	if declared {
		var st, early [regs]int
		for i, f := range g.flops {
			st[i], early[i] = f.init, f.init
			if f.tied {
				early[i] = f.first
			}
		}
		start(st)
		// A simulation has the declared value of every signal, also of
		// those that are no registers, until all processes have run.
		for in := range inputs {
			w := now{in: in, st: early, boot: true}
			if _, may := ok(point{left: edges}, in); !may {
				continue
			}
			next := st
			for i, f := range g.flops {
				c := f.async
				if f.boot != nil {
					c = f.boot
				}
				if c != nil && c.is(&w) {
					next[i] = f.given(&w)
				}
			}
			start(next)
		}
	} else {
		g.every(func(w now) bool { start(w.st); return true })
	}
	for len(work) > 0 {
		p := work[len(work)-1]
		work = work[:len(work)-1]
		for in := range inputs {
			off, may := ok(p, in)
			if !may {
				continue
			}
			w := g.settle(now{in: in, st: p.st})
			q := p
			q.st, q.off = w.st, off
			visit(q, p, fmt.Sprintf("inputs %0*b", len(g.ins), in))
			started := p.left == 0
			for i, c := range cs {
				if started && c.kind == "rest" && !c.c.is(&w) {
					fail(i, q, "")
				}
			}
			// The edge. The assumption counts at each one, those during
			// the reset too, which no proof has to cover.
			if g.assume != nil && !g.assume.is(&w) {
				continue
			}
			since := 0
			for i, c := range cs {
				if !started {
					break
				}
				how := fmt.Sprintf("edge with inputs %0*b", len(g.ins), in)
				switch c.kind {
				case "always":
					if !c.c.is(&w) {
						fail(i, q, how)
					}
				case "cover":
					if c.c.is(&w) {
						fail(i, q, how)
					}
				case "next":
					if p.since>>i&1 != 0 && !c.c.is(&w) {
						fail(i, q, how)
					}
					if c.a.is(&w) {
						since |= 1 << i
					}
				}
			}
			for flip := range inputs {
				if flip&^moment != 0 || flip != 0 && !started {
					continue
				}
				at := now{in: in ^ flip, st: w.st}
				off2, may := ok(q, at.in)
				if !may {
					continue
				}
				// Each released register sees the change at a time of its
				// own, by the signals that follow it.
				ages := 1
				for range g.flops {
					ages *= g.depth + 1
				}
				if flip == 0 || g.depth == 0 {
					ages = 1
				}
				for age := range ages {
					x, rest := at, age
					for i, f := range g.flops {
						mine := rest % (g.depth + 1)
						rest /= g.depth + 1
						released := f.async != nil && f.async.is(&w)
						if !released && mine != 0 {
							x.st[i] = -1 // it does not have one
							break
						}
						if f.async != nil && f.async.is(&at) {
							x.st[i] = f.given(&at)
							continue
						}
						see := w
						if released {
							// It is in the else branch of its own reset,
							// so it reads that as it is by then.
							own := f.async.reads
							see.in = w.in&^own | at.in&own
							see.old, see.age = w.in, mine
						}
						x.st[i] = f.next(&see)
					}
					if slices.Contains(x.st[:], -1) {
						continue
					}
					x = g.settle(x)
					visit(point{x.st, max(0, p.left-1), off2, since}, q,
						fmt.Sprintf("edge with inputs %0*b then %0*b, "+
							"seen %d", len(g.ins), in, len(g.ins), at.in,
							age))
				}
			}
		}
	}
	return bad
}

var resetNames = []string{"rst", "rst", "rst_n", "reset", "arst", "nreset",
	"rst", "clear", "clr_n", "burst", "first", "worst_n", "first_rst",
	"load"}

// ports makes the inputs fields of one port if there is g.record.
func (g *rtlMaker) ports(src string) string {
	if g.record == "" {
		return src
	}
	list := strings.Join(g.ins, ", ")
	head, body, _ := strings.Cut(src, "architecture")
	head = strings.Replace(head, "entity top", "use work.pk.all;\nentity "+
		"top", 1)
	head = strings.Replace(head, "clk, "+list+" : in std_logic", "clk : "+
		"in std_logic; "+g.record+" : in ctl_t", 1)
	names := regexp.MustCompile(`\b(` + strings.Join(g.ins, "|") + `)\b`)
	return "library ieee; use ieee.std_logic_1164.all;\npackage pk is " +
		"type ctl_t is record " + list + " : std_logic; end record; " +
		"end;\n" + head + "architecture" +
		names.ReplaceAllString(body, g.record+".$1")
}

func newResetDesign(seed uint64) (g *rtlMaker, cs []claim, src string) {
	g = &rtlMaker{SplitMix64: &env.SplitMix64{State: seed ^ 0x7e5e7},
		kinds: map[string]int{}}
	g.theme = []int{0, chained, 0, releases}[seed%4]
	for len(g.ins) < 2+g.n(2) {
		if n := resetNames[g.n(len(resetNames))]; !slices.Contains(g.ins,
			n) {
			g.ins = append(g.ins, n)
		}
	}
	g.ins = append(g.ins, "a")
	for range 2 + g.n(3) {
		g.flop()
	}
	if seed/4%2 == 1 && len(g.flops) < 4 {
		g.extra(&env.SplitMix64{State: seed ^ 0xe4712a})
	}
	if more := (&env.SplitMix64{State: seed ^ 0x1a7e}); len(g.flops) < 5 {
		switch seed / 8 % 4 {
		case 1:
			g.late(more)
		case 2:
			g.booted(more)
		}
	}
	if seed/8%2 == 1 {
		g.record = []string{"ctl", "rst_ctl", "rst", "reset_n"}[seed/16%4]
	}
	if g.n(8) == 0 {
		c := both(g.pick("or", "xor"), g.input(g.n(len(g.ins)), g.n(2) == 0),
			g.input(g.n(len(g.ins)), g.n(2) == 0))
		some := false
		for in := range 1 << len(g.ins) {
			some = some || c.is(&now{in: in})
		}
		if some {
			g.assume = &c
			fmt.Fprintf(&g.b, "  m : assume always %s;\n", c.text)
		}
	}
	// What the registers do without any reset, but never after one, shows
	// an input that is taken for a reset and is none.
	var odd []sig
	for i, f := range g.flops {
		for v := range f.kind {
			odd = append(odd, sig{f.name + " /= " + f.decl(v),
				func(w *now) bool { return w.st[i] != v }, 0})
		}
		for j := range i {
			v, u := g.n(f.kind), g.n(g.flops[j].kind)
			odd = append(odd, sig{fmt.Sprintf("(%s /= %s or %s /= %s)",
				f.name, f.decl(v), g.flops[j].name, g.flops[j].decl(u)),
				func(w *now) bool { return w.st[i] != v || w.st[j] != u },
				0})
		}
	}
	for i := range odd {
		j := i + g.n(len(odd)-i)
		odd[i], odd[j] = odd[j], odd[i]
	}
	add := func(c claim) {
		n := len(cs)
		switch c.kind {
		case "always":
			c.text = fmt.Sprintf("p%d : assert always %s;", n, c.c.text)
		case "next":
			c.text = fmt.Sprintf("p%d : assert always (%s -> next %s);",
				n, c.a.text, c.c.text)
		case "cover":
			c.text = fmt.Sprintf("p%d : cover {%s};", n, c.c.text)
		case "rest":
			c.text = fmt.Sprintf("p%d : assert %s report \"r\";", n,
				c.c.text)
		}
		cs = append(cs, c)
	}
	for i, c := range odd[:min(5, len(odd))] {
		kind := []string{"always", "rest", "always", "always", "rest"}[i]
		add(claim{kind: kind, c: c})
	}
	add(claim{kind: "next", a: g.any(1), c: g.any(1)})
	add(claim{kind: "next", a: g.any(0), c: odd[len(odd)-1]})
	add(claim{kind: "always", c: both("or", g.any(1), g.any(1))})
	add(claim{kind: "cover", c: both("and", g.any(0), g.any(1))})
	if g.claim != nil {
		add(claim{kind: "always", c: *g.claim})
	}
	var s strings.Builder
	fmt.Fprintf(&s, "library ieee; use ieee.std_logic_1164.all;\n"+
		"entity top is port (clk, %s : in std_logic; y : out std_logic); "+
		"end;\narchitecture rtl of top is\n"+
		"  type state_t is (idle, run, stop);\n%s"+
		"  default clock is rising_edge(clk);\nbegin\n"+
		"  y <= '1' when %s else '0';\n%s", strings.Join(g.ins, ", "),
		g.decl, odd[0].text, g.b.String())
	g.tidy()
	for _, c := range cs {
		s.WriteString("  " + c.text + "\n")
	}
	s.WriteString("end;\n")
	text := g.ports(s.String())
	return g, cs, text
}

// sourceOptions returns the options to check the unit top of a source.
func sourceOptions(t *testing.T, src string, cfg config.Config,
) check.Options {
	t.Helper()
	text := []byte(src)
	res := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "top.vhd", Text: text}}})
	d, ds := synth.Elaborate(res, synth.Options{Top: "top",
		Properties: true})
	if d == nil {
		t.Fatalf("%v %v\n%s", res.Diagnostics, ds, src)
	}
	return check.Options{D: d, Top: "top", Config: cfg,
		Text:  func(string) []byte { return text },
		Limit: 1, Sim: simrun.Options{Result: res,
			Sim: cfg.Simulation, Code: simrun.DefaultCode}}
}

func TestResetJudge(t *testing.T) {
	kinds, count := map[string]int{}, map[string]int{}
	for seed := *resetFrom; seed < *resetFrom+*resetDesigns; seed++ {
		for _, wrong := range judgeResets(t, seed, nil, kinds, count) {
			t.Error(wrong)
		}
	}
	t.Log(count)
	t.Log(kinds)
}

// TestResetJudgeNotices: the judge does see a proof that is wrong. Each
// fault makes the proofs read what they would without one of the rules.
func TestResetJudgeNotices(t *testing.T) {
	for name, x := range map[string]struct {
		kind  int // of the designs that show it: see newResetDesign
		fault func(d *rtl.Design)
	}{
		// The name of the port counted for all its fields.
		"names of fields": {3, func(d *rtl.Design) {
			for i := range d.Types {
				for j := range d.Types[i].Fields {
					d.Types[i].Fields[j].Name = fmt.Sprintf("rst%d", j)
				}
			}
		}},
		// A signal is what drives it, at once.
		"signals without delay": {1, func(d *rtl.Design) {
			for _, m := range d.Modules {
				r := rtl.NewResolver(m)
				for i := range m.Cells {
					m.Cells[i].Inputs(func(_ string, s *rtl.Sig) {
						*s = r.Sig(*s)
					})
				}
				for i := range m.Nets {
					if len(m.Nets[i].Assign) > 0 {
						m.Nets[i].Assign = r.Sig(m.Nets[i].Assign)
					}
				}
			}
		}},
		// Only registers have a declared value.
		"declared values of logic": {2, func(d *rtl.Design) {
			for _, m := range d.Modules {
				for i := range m.Nets {
					m.Nets[i].SetAttr(rtl.AttrStarts, "")
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tried, seen := 0, 0
			for seed := range 800 {
				if seen < 3 && seed/8%4 == x.kind {
					tried++
					seen += min(1, len(judgeResets(t, seed, x.fault,
						map[string]int{}, map[string]int{})))
				}
			}
			if t.Logf("%d of %d designs", seen, tried); seen < 3 {
				t.Error("the judge does not notice it")
			}
		})
	}
}

// judgeResets returns what is wrong with the verdicts for a design, which
// fault changes behind the back of the judge.
func judgeResets(t *testing.T, seed int, fault func(*rtl.Design), kinds,
	count map[string]int,
) (wrong []string) {
	t.Helper()
	wrongf := func(format string, a ...any) {
		wrong = append(wrong, fmt.Sprintf(format, a...))
	}
	g, cs, src := newResetDesign(uint64(seed))
	for k, n := range g.kinds {
		kinds[k] += n
	}
	rule := []string{"first", "once", "first", "once", "free"}[seed%5]
	declared := seed%3 == 0
	cfg := config.Defaults()
	cfg.Formal.Reset = rule
	cfg.Formal.InitialValues = "free"
	if declared {
		cfg.Formal.InitialValues = "declared"
	}
	var rs []taken
	if rule != "free" {
		rs = g.resets()
	}
	o := sourceOptions(t, src, cfg)
	if fault != nil {
		fault(o.D)
	}
	r, err := check.Run(o)
	if err != nil {
		t.Fatalf("design %d: %v\n%s", seed, err, src)
	}
	if rule != "free" && !slices.Equal(rs, g.loose().resets()) {
		// It depends on how much synthesis finds out.
		count["unclear"]++
		return nil
	}
	bad := g.judge(cs, rs, rule == "once", declared)
	count["designs"]++
	count[fmt.Sprintf("%d resets", len(rs))]++
	found := 0
	for _, f := range r.Findings {
		var i int
		if _, err := fmt.Sscanf(f.Property.Name, "p%d", &i); err != nil {
			continue
		}
		found++
		s := f.Property.Status
		count[s.String()]++
		if bad[i] != "" {
			count["fail"]++
		}
		switch {
		case s == prove.Proved || s == prove.Unreachable:
			if bad[i] != "" {
				wrongf("design %d, reset %s, declared %v, resets "+
					"%s, not %+v: %s is %v, but\n  %s\n%s", seed, rule,
					declared, r.Resets, rs, f.Property.Name, s, bad[i],
					src)
			}
		case s != prove.Unknown && bad[i] == "":
			count["only refuted"]++
			if testing.Verbose() {
				t.Logf("design %d, reset %s, declared %v, resets %s, "+
					"not %+v: %s is %v\n%s", seed, rule, declared,
					r.Resets, rs, f.Property.Name, s, src)
			}
		}
		if f.Diagnostic == nil || f.Diagnostic.Code !=
			"formal/replay-mismatch" {
			continue
		}
		if g.wakes(declared) {
			count["replay differs at time 0"]++
			continue
		}
		wrongf("design %d: %s\n%s", seed, f.Diagnostic.Message, src)
	}
	if found != len(cs) {
		t.Fatalf("design %d: %d of %d properties\n%s", seed, found,
			len(cs), src)
	}
	return wrong
}
