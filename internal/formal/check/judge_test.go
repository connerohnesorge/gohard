package check_test

import (
	"flag"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/check"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// The designs here are made at random as VHDL and as functions in Go at
// once. The functions visit every state that the design can reach with
// every input, so they know what each check has to say: the judge
// shares nothing with synthesis, the model or the proofs.

var judged = flag.Int("check.designs", 40,
	"random designs of each kind of TestJudge")

// A world is what an expression reads. bad has the lines of the checks
// that fail; a run is over there.
type world struct {
	in   int // a, b, c and the two bits of d
	s, n int
	h    int // the register h without a reset
	k    int // of a loop
	v    int // a variable
	bad  int // a line, 0 if none
}

const inputs = 32

func (w *world) bit(i int) bool { return w.in>>i&1 != 0 }
func (w *world) d() int         { return w.in >> 3 }

func (w *world) fail(line int) int {
	if w.bad == 0 {
		w.bad = line
	}
	return 0
}

// text is a source in the making.
type source struct {
	strings.Builder
	line int
}

func (s *source) put(format string, args ...any) int {
	fmt.Fprintf(s, format+"\n", args...)
	s.line++
	return s.line
}

type (
	cond struct {
		text string
		is   func(w *world) bool
	}
	number struct {
		text string
		of   func(w *world) int
	}
	// stmt changes next, and the variable in w.
	stmt func(w, next *world)
)

type maker struct {
	rnd    *env.SplitMix64
	src    source
	high   int // of the register n
	loop   bool
	states []string
}

func (g *maker) intn(n int) int { return env.Intn(g.rnd, n) }

// cond is a condition for the next line.
func (g *maker) cond(depth int) cond {
	line := g.src.line + 1
	k := g.intn(g.high + 1)
	is := func(b bool) string {
		return map[bool]string{true: "=",
			false: "/="}[b]
	}
	switch c := g.intn(12); {
	case c < 3 && depth > 0:
		x, y := g.cond(depth-1), g.cond(depth-1)
		if g.intn(2) == 0 {
			return cond{"(" + x.text + " and " + y.text + ")",
				func(w *world) bool { return x.is(w) && y.is(w) }}
		}
		return cond{"(" + x.text + " or " + y.text + ")",
			func(w *world) bool { return x.is(w) || y.is(w) }}
	case c < 6:
		i, yes := g.intn(3), g.intn(2) == 0
		return cond{fmt.Sprintf("%c %s '1'", 'a'+i, is(yes)),
			func(w *world) bool { return w.bit(i) == yes }}
	case c == 6:
		yes := g.intn(2) == 0
		return cond{fmt.Sprintf("d %s %d", is(yes), k%4),
			func(w *world) bool { return w.d() == k%4 == yes }}
	case c == 7:
		return cond{fmt.Sprintf("n < %d", k),
			func(w *world) bool { return w.n < k }}
	case c == 8:
		return cond{fmt.Sprintf("n > %d", k),
			func(w *world) bool { return w.n > k }}
	case c == 9:
		// An index into a vector of four bits, 6 in all.
		return cond{"bits(n) = '1'", func(w *world) bool {
			if w.n > 3 {
				w.fail(line)
				return false
			}
			return 6>>w.n&1 != 0
		}}
	default:
		yes := g.intn(2) == 0
		return cond{fmt.Sprintf("n %s %d", is(yes), k),
			func(w *world) bool { return w.n == k == yes }}
	}
}

// number is an integer for the next line.
func (g *maker) number() number {
	line := g.src.line + 1
	k := g.intn(3)
	rom := []int{2, 0, 3, 1, 2}
	if g.loop && g.intn(2) == 0 {
		return number{"n + k", func(w *world) int { return w.n + w.k }}
	}
	switch g.intn(10) {
	case 0, 1:
		return number{fmt.Sprintf("n + %d", 1+k),
			func(w *world) int { return w.n + 1 + k }}
	case 2, 3:
		return number{fmt.Sprintf("n - %d", 1+k),
			func(w *world) int { return w.n - 1 - k }}
	case 4:
		return number{fmt.Sprintf("to_integer(d) + %d", k),
			func(w *world) int { return w.d() + k }}
	case 5:
		return number{"rom(n)", func(w *world) int {
			if w.n >= len(rom) {
				return w.fail(line)
			}
			return rom[w.n]
		}}
	case 6:
		return number{fmt.Sprintf("%d / n", 4+k), func(w *world) int {
			if w.n == 0 {
				return w.fail(line)
			}
			return (4 + k) / w.n
		}}
	case 7:
		return number{fmt.Sprintf("n mod (to_integer(d) - %d)", k),
			func(w *world) int {
				m := w.d() - k
				if m == 0 {
					return w.fail(line)
				}
				return ((w.n % m) + m) % m
			}}
	case 8:
		return number{"to_integer(d) - n",
			func(w *world) int { return w.d() - w.n }}
	}
	return number{strconv.Itoa(k), func(*world) int { return k }}
}

func block(list []stmt) stmt {
	return func(w, next *world) {
		for _, f := range list {
			if w.bad == 0 {
				f(w, next)
			}
		}
	}
}

func (g *maker) load() stmt {
	x := g.number()
	switch g.intn(5) {
	case 0:
		// Through a function with a parameter of a narrow subtype.
		line := g.src.put("n <= half(%s);", x.text)
		return func(w, next *world) {
			v := x.of(w)
			switch {
			case w.bad != 0:
			case v < 0 || v > 5:
				w.fail(line)
			default:
				next.n = v / 2
			}
		}
	case 1:
		line := g.src.put("v := %s;", x.text)
		at := g.src.put("n <= v;")
		return func(w, next *world) {
			v := x.of(w)
			switch {
			case w.bad != 0:
			case v < 0 || v > 7:
				w.fail(line)
			case v > g.high:
				w.fail(at)
			default:
				w.v, next.n = v, v
			}
		}
	}
	line := g.src.put("n <= %s;", x.text)
	return func(w, next *world) {
		v := x.of(w)
		switch {
		case w.bad != 0:
		case v < 0 || v > g.high:
			w.fail(line)
		default:
			next.n = v
		}
	}
}

func (g *maker) stmts(depth int) stmt {
	var list []stmt
	for range 1 + g.intn(2) {
		switch c := g.intn(8); {
		case c < 4 && depth > 0:
			x := g.cond(1)
			g.src.put("if %s then", x.text)
			yes, no := g.stmts(depth-1), stmt(func(_, _ *world) {})
			if g.intn(2) == 0 {
				g.src.put("else")
				no = g.stmts(depth - 1)
			}
			g.src.put("end if;")
			list = append(list, func(w, next *world) {
				if on := x.is(w); w.bad != 0 {
					return
				} else if on {
					yes(w, next)
				} else {
					no(w, next)
				}
			})
		case c < 6:
			i := g.intn(len(g.states))
			g.src.put("s <= %s;", g.states[i])
			list = append(list, func(_, next *world) { next.s = i })
		case c == 6 && !g.loop:
			g.src.put("for k in 0 to 2 loop")
			g.src.put("if d = k then")
			g.loop = true
			f := g.load()
			g.loop = false
			g.src.put("end if;")
			g.src.put("end loop;")
			list = append(list, func(w, next *world) {
				for k := range 3 {
					if w.k = k; w.d() == k && w.bad == 0 {
						f(w, next)
					}
				}
			})
		default:
			list = append(list, g.load())
		}
	}
	return block(list)
}

// A random is a design with what the judge needs of it.
type random struct {
	text  string
	start world
	// step is the clock edge without a reset, and settle the checks of
	// the concurrent statements.
	step   stmt
	settle func(w *world)
	names  []string
	high   int
	// Of the kinds.
	loop  func(w *world, p, q bool) (bool, bool)
	list  func(w *world) int // what the list has, as a number
	f     func(w *world) bool
	bus   func(w *world) (on [2]bool, v [2]bool)
	shown func(w *world) bool // the output that may depend on h
	loads func(w *world) bool // h gets b
}

const judgeHead = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
port (clk, rst, a, b, c : in std_logic; d : in unsigned(1 downto 0);
x, y, z : out std_logic; q : out unsigned(3 downto 0));
end entity;
architecture rtl of top is`

func (g *maker) design(kind int) *random {
	x := &random{names: []string{"i", "r", "e", "f"}[:3+g.intn(2)]}
	g.states, g.high = x.names, 2+g.intn(6)
	x.high = g.high
	for l := range strings.SplitSeq(judgeHead, "\n") {
		g.src.put("%s", l)
	}
	x.start = world{s: g.intn(len(x.names)), n: g.intn(g.high + 1)}
	g.src.put("type s_t is (%s);", strings.Join(x.names, ", "))
	g.src.put("signal s : s_t := %s;", x.names[x.start.s])
	g.src.put("signal n : natural range 0 to %d := %d;", g.high, x.start.n)
	g.src.put("type rom_t is array (0 to 4) of natural range 0 to 3;")
	g.src.put("constant rom : rom_t := (2, 0, 3, 1, 2);")
	g.src.put("constant bits : std_logic_vector(3 downto 0) := \"0110\";")
	g.src.put("signal h, p, l : std_logic := '0';")
	g.src.put("function half(i : natural range 0 to 5) return natural is")
	g.src.put("begin return i / 2; end;")
	g.src.put("begin")
	reset := fmt.Sprintf("s <= %s; n <= %d;", x.names[x.start.s],
		x.start.n)
	last := g.intn(3) == 0
	g.src.put("process (clk) variable v : natural range 0 to 7; begin")
	g.src.put("if rising_edge(clk) then")
	if !last {
		g.src.put("if rst = '1' then %s else", reset)
	}
	g.src.put("case s is")
	in := make([]stmt, len(x.names))
	for i, name := range x.names {
		g.src.put("when %s =>", name)
		in[i] = g.stmts(2)
	}
	g.src.put("end case;")
	if last {
		g.src.put("if rst = '1' then %s end if;", reset)
	} else {
		g.src.put("end if;")
	}
	g.src.put("end if; end process;")
	x.step = func(w, next *world) { in[w.s](w, next) }
	x.settle = func(*world) {}
	kinds[kind].make(g, x)
	g.src.put("end architecture;")
	x.text = g.src.String()
	return x
}

var kinds = []struct {
	name string
	make func(g *maker, x *random)
}{
	{"values", (*maker).values}, {"loop", (*maker).loops},
	{"list", (*maker).lists}, {"bus", (*maker).buses},
	{"initial", (*maker).initial},
}

func (g *maker) values(x *random) {
	k, on := g.number(), g.cond(1)
	line := g.src.put("q <= to_unsigned(%s, 4) when %s else \"0000\";",
		k.text, on.text)
	x.settle = func(w *world) {
		if on.is(w) && w.bad == 0 {
			if v := k.of(w); w.bad == 0 && v < 0 {
				w.fail(line)
			}
		}
	}
}

// calm has the parts of a condition that no check can stop.
func (g *maker) calm() cond {
	for {
		if c := g.cond(1); !strings.Contains(c.text, "bits") {
			return c
		}
	}
}

func (g *maker) loops(x *random) {
	c, e := g.calm(), g.calm()
	if g.intn(3) == 0 {
		t := c
		e = cond{"not (" + c.text + ")",
			func(w *world) bool { return !t.is(w) }}
	}
	inv := g.intn(2) == 0
	not := map[bool]string{true: "not "}[inv]
	g.src.put("p <= a when %s else l;", c.text)
	g.src.put("l <= b when %s else %sp;", e.text, not)
	g.src.put("x <= p;")
	x.loop = func(w *world, p, q bool) (bool, bool) {
		np, nq := q, p != inv
		if c.is(w) {
			np = w.bit(0)
		}
		if e.is(w) {
			nq = w.bit(1)
		}
		return np, nq
	}
}

func (g *maker) lists(x *random) {
	c, e := g.calm(), g.calm()
	var in []string
	has := map[string]bool{}
	for _, s := range []string{"a", "b", "c", "d", "n", "s"} {
		if g.intn(3) > 0 {
			in, has[s] = append(in, s), true
		}
	}
	if len(in) == 0 {
		in, has["a"] = []string{"a"}, true
	}
	g.src.put("process (%s) begin", strings.Join(in, ", "))
	g.src.put("if %s then x <= c; elsif %s then x <= b;", c.text, e.text)
	g.src.put("elsif s = r then x <= '1'; else x <= '0'; end if;")
	g.src.put("end process;")
	x.f = func(w *world) bool {
		switch {
		case c.is(w):
			return w.bit(2)
		case e.is(w):
			return w.bit(1)
		}
		return w.s == 1
	}
	x.list = func(w *world) int {
		v := 0
		add := func(name string, k, n int) {
			if v *= n; has[name] {
				v += k
			}
		}
		add("a", w.in&1, 2)
		add("b", w.in>>1&1, 2)
		add("c", w.in>>2&1, 2)
		add("d", w.d(), 4)
		add("n", w.n, 8)
		add("s", w.s, 4)
		return v
	}
}

func (g *maker) buses(x *random) {
	c, e := g.calm(), g.calm()
	i, j := g.intn(3), g.intn(3)
	g.src.put("z <= %c when %s else 'Z';", 'a'+i, c.text)
	g.src.put("z <= %c when %s else 'Z';", 'a'+j, e.text)
	x.bus = func(w *world) (on, v [2]bool) {
		return [2]bool{c.is(w), e.is(w)}, [2]bool{w.bit(i), w.bit(j)}
	}
}

func (g *maker) initial(x *random) {
	c, e := g.calm(), g.calm()
	g.src.put("process (clk) begin if rising_edge(clk) then")
	g.src.put("if %s then h <= b; end if;", c.text)
	g.src.put("end if; end process;")
	g.src.put("x <= h when %s else '0';", e.text)
	x.loads = c.is
	x.shown = func(w *world) bool { return e.is(w) && w.h == 1 }
}

// A verdict is what is right.
type verdict struct {
	bad     map[int]bool // lines whose check fails in some run
	reached map[int]bool // states
	edges   map[[2]int]bool
	open    bool // the loop closes
	stale   bool // the list shows an old value
	fight   bool // on the bus
	depends bool // on the first h
	// Something else than the first h can get into it, and some edge
	// keeps it.
	loads, keeps bool
}

// judge visits everything.
func (x *random) judge() *verdict {
	v := &verdict{bad: map[int]bool{}, reached: map[int]bool{},
		edges: map[[2]int]bool{}}
	seen := map[world]bool{x.start: true}
	todo := []world{x.start}
	for len(todo) > 0 {
		at := todo[0]
		todo = todo[1:]
		v.reached[at.s] = true
		for in := range inputs {
			w := at
			w.in = in
			now := w
			if x.settle(&w); w.bad != 0 {
				v.bad[w.bad] = true
				continue
			}
			x.more(v, &now)
			next := at
			if x.step(&w, &next); w.bad != 0 {
				v.bad[w.bad] = true
				continue
			}
			v.edges[[2]int{at.s, next.s}] = true
			if !seen[next] {
				seen[next] = true
				todo = append(todo, next)
			}
		}
	}
	if x.f != nil {
		v.stale = x.old()
	}
	if v.loads && v.keeps {
		v.depends = x.first()
	}
	return v
}

func (x *random) more(v *verdict, w *world) {
	if x.loop != nil {
		// Any start must come to the same rest.
		ends := map[[2]bool]bool{}
		for i := range 4 {
			p, q := i&1 != 0, i&2 != 0
			for range 8 {
				p, q = x.loop(w, p, q)
			}
			ends[[2]bool{p, q}] = true
			p2, q2 := x.loop(w, p, q)
			v.open = v.open || p2 != p || q2 != q
		}
		v.open = v.open || len(ends) > 1
	}
	if x.loads != nil {
		on := x.loads(w)
		v.loads, v.keeps = v.loads || on, v.keeps || !on
	}
	if x.bus != nil {
		on, val := x.bus(w)
		v.fight = v.fight || on[0] && on[1] && val[0] != val[1]
	}
}

// moves reports whether any state has a way out for some value of n, or
// else the machine is none for the inference.
func (x *random) moves() bool {
	for s := range x.names {
		for n := range x.high + 1 {
			for in := range inputs {
				w := world{s: s, n: n, in: in}
				if to, ok := x.next(w); ok && to.s != s {
					return true
				}
			}
		}
	}
	return false
}

// next is the state after a clock edge; ok is false if a check stops it.
func (x *random) next(w world) (world, bool) {
	at := w
	if x.settle(&w); w.bad == 0 {
		next := at
		if x.step(&w, &next); w.bad == 0 {
			return next, true
		}
	}
	return at, false
}

// old plays the events one by one: the inputs change at any time, and
// the process runs when a signal in its list does.
func (x *random) old() bool {
	type node struct {
		w world
		x bool
	}
	var todo []node
	seen := map[node]bool{}
	push := func(n node) {
		if !seen[n] {
			seen[n] = true
			todo = append(todo, n)
		}
	}
	for in := range inputs {
		w := x.start
		w.in = in
		push(node{w, x.f(&w)})
	}
	for len(todo) > 0 {
		n := todo[0]
		todo = todo[1:]
		if n.x != x.f(&n.w) {
			return true
		}
		move := func(to world) {
			out := n.x
			if x.list(&to) != x.list(&n.w) {
				out = x.f(&to)
			}
			push(node{to, out})
		}
		for in := range inputs {
			to := n.w
			to.in = in
			move(to)
		}
		if to, ok := x.next(n.w); ok {
			move(to)
		}
		// The reset comes back in between.
		to := x.start
		to.in = n.w.in
		move(to)
	}
	return false
}

// first plays two designs whose h starts with 0 and with 1.
func (x *random) first() bool {
	one := x.start
	one.h = 1
	type pair [2]world
	todo := []pair{{x.start, one}}
	seen := map[pair]bool{todo[0]: true}
	for len(todo) > 0 {
		at := todo[0]
		todo = todo[1:]
		for in := range inputs {
			at[0].in, at[1].in = in, in
			if x.shown(&at[0]) != x.shown(&at[1]) {
				return true
			}
			var to pair
			ok := true
			for i := range to {
				var yes bool
				to[i], yes = x.next(at[i])
				to[i].in = 0
				if x.loads(&at[i]) {
					to[i].h = at[i].in >> 1 & 1
				}
				ok = ok && yes
			}
			if ok && !seen[to] {
				seen[to] = true
				todo = append(todo, to)
			}
		}
	}
	return false
}

var stateFinding = regexp.MustCompile(
	`the state (\w) of s is never (reached|left)`)

// duringReset matches a run that a first value stops that the proof has
// made up. The first clock edge is at 5 ns.
var duringReset = regexp.MustCompile(` at (0 fs|5 ns)`)

// compare returns what the findings say that the judge does not. loose
// counts findings that are only less than what can be known.
func (x *random) compare(v *verdict, ds []diag.Diagnostic, loose *int,
) string {
	var out []string
	say := func(format string, args ...any) {
		out = append(out, fmt.Sprintf(format, args...))
	}
	found := map[diag.Code][]diag.Diagnostic{}
	lines, shown := map[int]bool{}, map[int]bool{}
	never := map[string]bool{}
	for _, d := range ds {
		found[d.Code] = append(found[d.Code], d)
		switch d.Code {
		case diag.SynthRangeCheck:
			lines[d.Line] = true
			shown[d.Line] = shown[d.Line] || d.Severity == diag.Error ||
				duringReset.MatchString(d.Message)
			if d.Severity == diag.Error && !v.bad[d.Line] {
				say("line %d: no value fails: %s", d.Line, d.Message)
			} else if !v.bad[d.Line] {
				if *loose++; len(v.bad) == 0 {
					say("line %d: not proved: %s", d.Line, d.Message)
				}
			}
		case diag.SynthUnreachableState, diag.SynthDeadEndState:
			if m := stateFinding.FindStringSubmatch(d.Message); m != nil &&
				!strings.Contains(d.Message, "not proved") {
				never[m[1]+" "+m[2]] = true
			}
		}
	}
	loop := slices.ContainsFunc(found[diag.SynthCombLoop],
		func(d diag.Diagnostic) bool { return d.Severity == diag.Error })
	for l := range v.bad {
		if !lines[l] && !loop { // else the loop comes first
			say("line %d: a value fails and nothing says so", l)
		} else if len(v.bad) == 1 && !loop && !shown[l] {
			say("line %d: a value fails and no run shows it", l)
		}
	}
	if len(v.bad) == 0 && !loop && (x.moves() || len(never) > 0) {
		x.machine(v, never, say)
	}
	has := func(c diag.Code) (string, bool) {
		if len(found[c]) == 0 {
			return "", false
		}
		return found[c][0].Message, true
	}
	if x.loop != nil {
		m, ok := has(diag.SynthCombLoop)
		proved := strings.Contains(m, "never closes") || !ok
		if proved && v.open || !proved && !v.open && len(v.bad) == 0 {
			say("the loop closes: %v, but %q", v.open, m)
		}
	}
	if x.f != nil {
		m, ok := has(diag.SynthSensitivityList)
		if v.stale && !ok {
			say("the list shows an old value, and nothing says so")
		} else if !v.stale && ok {
			if *loose++; strings.Contains(m, "trace") {
				say("the list is no problem: %s", m)
			}
		}
	}
	if x.bus != nil {
		if m, ok := has(diag.SynthMultiDriver); ok != v.fight &&
			len(v.bad) == 0 || v.fight && !ok {
			say("two drivers fight: %v, but %q", v.fight, m)
		}
	}
	if v.loads && v.keeps { // else it is a constant or forgets it
		m, ok := has(diag.SynthInitialValue)
		if v.depends && !ok {
			say("an output shows the first h, and nothing says so")
		} else if !v.depends && ok && len(v.bad) == 0 {
			say("no output shows the first h: %s", m)
		}
	}
	return strings.Join(out, "\n")
}

func (x *random) machine(v *verdict, never map[string]bool,
	say func(string, ...any),
) {
	back := map[int]bool{x.start.s: true}
	for range x.names {
		for e := range v.edges {
			back[e[0]] = back[e[0]] || back[e[1]]
		}
	}
	others := false
	for i := range x.names {
		others = others || i != x.start.s && back[i]
	}
	for i, name := range x.names {
		if r := never[name+" reached"]; r == v.reached[i] {
			say("state %s reached: %v, a finding: %v", name,
				v.reached[i], r)
		}
		end := v.reached[i] && !back[i]
		if i == x.start.s {
			// It is one if the machine never does anything else.
			end = never[name+" left"] && !slices.ContainsFunc(
				slices.Collect(maps.Keys(v.edges)),
				func(e [2]int) bool { return e[0] == i && e[1] != i })
		}
		if l := never[name+" left"]; l && !end || !l && end && others {
			say("state %s is a dead end: %v, a finding: %v", name, end, l)
		}
	}
}

// findings checks the design, after change has done something to it.
func (x *random) findings(t *testing.T, change func(d *rtl.Design)) (
	[]diag.Diagnostic, bool,
) {
	t.Helper()
	cfg := config.Defaults()
	text := []byte(x.text)
	res := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "top.vhd", Text: text}}})
	for _, d := range res.Diagnostics {
		if d.Severity == diag.Error {
			t.Fatalf("%d:%d: %s\n%s", d.Line, d.Col, d.Message, x.text)
		}
	}
	d, ds := synth.Elaborate(res, synth.Options{Top: "top",
		Properties: true, Checks: true})
	if d == nil {
		t.Fatalf("%v\n%s", ds, x.text)
	}
	if change != nil {
		if change(d); rtl.Validate(d) != nil {
			return nil, false
		}
	}
	r, err := check.Run(check.Options{D: d, Top: "top", Config: cfg,
		Text:   func(string) []byte { return text },
		Checks: true, Limit: 1,
		Sim: simrun.Options{Result: res, Sim: cfg.Simulation,
			Code: simrun.DefaultCode}})
	if err != nil {
		t.Fatalf("%v\n%s", err, x.text)
	}
	return r.Synth(ds), true
}

func makeRandom(kind int, seed uint64) *random {
	g := &maker{rnd: &env.SplitMix64{State: seed}}
	return g.design(kind)
}

// TestJudge: the checks say what an exhaustive simulation of the design
// says: a finding that a proof drops or that is an error is right.
func TestJudge(t *testing.T) {
	for k, kind := range kinds {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			loose, yes := 0, 0
			for seed := range uint64(*judged) {
				x := makeRandom(k, seed)
				v := x.judge()
				ds, _ := x.findings(t, nil)
				if why := x.compare(v, ds, &loose); why != "" {
					t.Errorf("%s seed %d: %s\n%v\n%s", kind.name, seed, why, ds,
						x.text)
				}
				if len(v.bad) > 0 && x.settle != nil || v.open ||
					v.stale || v.fight || v.depends {
					yes++
				}
			}
			t.Logf("%d of %d have a problem, %d findings are loose", yes,
				*judged, loose)
		})
	}
}

// TestJudgeNotices: the judge does see a proof that is wrong. Each fault
// is a change of the hardware that the proofs read: a check that always
// holds, two gates in each other's place, a constant that is another one.
func TestJudgeNotices(t *testing.T) {
	const seeds = 12
	for name, fault := range map[string]func(d *rtl.Design, r int) bool{
		"check that holds": func(d *rtl.Design, r int) bool {
			return change(d, r, func(c *rtl.Cell) bool {
				_, ok := c.Attr(rtl.AttrCheck)
				if ok && c.Kind == rtl.Assert {
					c.A = rtl.C("1")
				}
				return ok && c.Kind == rtl.Assert
			})
		},
		"or for and": func(d *rtl.Design, r int) bool {
			return change(d, r, func(c *rtl.Cell) bool {
				ok := c.Kind == rtl.And
				if ok {
					c.Kind = rtl.Or
				}
				return ok
			})
		},
		"other constant": func(d *rtl.Design, r int) bool {
			return change(d, r, func(c *rtl.Cell) bool {
				k, ok := c.B.Const()
				if ok = ok && c.Kind == rtl.Eq; ok {
					b := []byte(k)
					b[len(b)-1] ^= 1
					c.B = rtl.C(rtl.Const(b))
				}
				return ok
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tried, seen := 0, 0
			for k, kind := range kinds {
				for seed := range uint64(seeds) {
					x := makeRandom(k, seed)
					done := false
					ds, ok := x.findings(t, func(d *rtl.Design) {
						done = fault(d, int(seed))
					})
					if !ok || !done {
						continue
					}
					tried++
					loose := 0
					if x.compare(x.judge(), ds, &loose) != "" {
						seen++
					}
				}
				t.Logf("%s: %d of %d noticed so far", kind.name, seen, tried)
			}
			if seen*10 < tried {
				t.Errorf("only %d of %d noticed", seen, tried)
			}
		})
	}
}

// change applies f to a third of the cells that it takes, from the r-th.
func change(d *rtl.Design, r int, f func(c *rtl.Cell) bool) bool {
	m := d.Modules[len(d.Modules)-1]
	var can []int
	for i := 1; i < len(m.Cells); i++ {
		c := m.Cells[i]
		if f(&c) {
			can = append(can, i)
		}
	}
	for i := range (len(can) + 2) / 3 {
		f(&m.Cells[can[(r+3*i)%len(can)]])
	}
	return len(can) > 0
}
