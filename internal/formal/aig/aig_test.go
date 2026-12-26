package aig

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// table holds the values of six inputs over their 64 assignments.
var table = [6]uint64{
	0xaaaaaaaaaaaaaaaa, 0xcccccccccccccccc, 0xf0f0f0f0f0f0f0f0,
	0xff00ff00ff00ff00, 0xffff0000ffff0000, 0xffffffff00000000,
}

// TestGates: every constructor, on random operands over six inputs,
// computes its truth table, whatever the simplification did (P4).
func TestGates(t *testing.T) {
	for seed := range uint64(200) {
		r := &env.SplitMix64{State: seed}
		g := New()
		lits, want := []Lit{False}, []uint64{0}
		add := func(l Lit, w uint64) {
			lits, want = append(lits, l), append(want, w)
		}
		for i := range table {
			add(g.AddInput(""), table[i])
		}
		pick := func() (Lit, uint64) {
			i := env.Intn(r, len(lits))
			if env.Intn(r, 2) == 1 {
				return lits[i].Not(), ^want[i]
			}
			return lits[i], want[i]
		}
		for range 120 {
			a, x := pick()
			b, y := pick()
			c, z := pick()
			switch env.Intn(r, 8) {
			case 0, 1:
				add(g.And(a, b), x&y)
			case 2:
				add(g.Or(a, b), x|y)
			case 3:
				add(g.Xor(a, b), x^y)
			case 4:
				add(g.Eq(a, b), ^(x ^ y))
			case 5:
				add(g.Mux(a, b, c), x&y|^x&z)
			case 6:
				add(g.Implies(a, b), ^x|y)
			default:
				add(g.AndN(a, b, c), x&y&z)
				add(g.OrN(a, b, c), x|y|z)
			}
		}
		s := NewSim(g)
		for i, w := range table {
			s.SetInput(i, w)
		}
		s.Eval()
		for i, l := range lits {
			if s.Value(l) != want[i] {
				t.Fatalf("seed %d: literal %d is %x, want %x", seed, i,
					s.Value(l), want[i])
			}
		}
		for n := range g.NumNodes() {
			if !g.IsAnd(n) {
				continue
			}
			a, b := g.Fanins(n)
			if a <= b || a.Node() >= n {
				t.Fatalf("seed %d: node %d = (%d, %d) is out of order",
					seed, n, a, b)
			}
			if l := g.And(b, a); l.Node() != n && l.Node() > n {
				t.Fatalf("seed %d: node %d is not hashed", seed, n)
			}
		}
	}
	if g := New(); g.AndN() != True || g.OrN() != False {
		t.Error("the empty conjunction or disjunction is wrong")
	}
}

// randomGraph returns a sequential graph with every kind of latch and
// root.
func randomGraph(seed uint64, inputs, latches, ands int) *Graph {
	r := &env.SplitMix64{State: seed}
	g := New()
	lits := []Lit{False}
	for range inputs {
		lits = append(lits, g.AddInput(""))
	}
	for i := range latches {
		lits = append(lits, g.AddLatch("", Init(i%3)))
	}
	pick := func() Lit {
		return lits[env.Intn(r, len(lits))].NotIf(env.Intn(r, 2) == 1)
	}
	for range ands {
		lits = append(lits, g.And(pick(), pick()))
	}
	for _, l := range g.Latches {
		g.SetNext(MkLit(l.Node, false), pick())
	}
	g.AddOutput("out", pick())
	g.AddBad("bad", pick())
	g.AddCover("cov", pick())
	g.AddConstraint("con", g.Or(pick(), pick()))
	g.AddJustice("just", pick(), pick())
	g.AddJustice("")
	g.AddFairness("fair", pick())
	return g
}

// TestCone: the cone of a property agrees with the whole graph on
// random runs.
func TestCone(t *testing.T) {
	for seed := range uint64(100) {
		g := randomGraph(seed, 5, 9, 60)
		h, m := g.Cone([]int{1}, []int{0}, nil)
		if len(h.Props) != 1 || h.Props[0].Kind != Cover ||
			h.Props[0].Name != "cov" || len(h.Justice) != 1 ||
			len(h.Fairness) != 1 {
			t.Fatalf("seed %d: wrong roots: %+v", seed, h)
		}
		r := &env.SplitMix64{State: seed + 1000}
		a, b := NewSim(g), NewSim(h)
		for i := range g.Latches {
			a.SetLatch(i, r.Uint64())
		}
		for i, old := range m.Latches {
			if h.Latches[i].Init != g.Latches[old].Init {
				t.Fatalf("seed %d: latch %d resets differently", seed, i)
			}
			b.SetLatch(i, a.Value(MkLit(g.Latches[old].Node, false)))
		}
		for range 10 {
			for i := range g.Inputs {
				a.SetInput(i, r.Uint64())
			}
			for i, old := range m.Inputs {
				b.SetInput(i, a.Value(MkLit(g.Inputs[old].Node, false)))
			}
			a.Eval()
			b.Eval()
			for i, p := range [][2]Lit{
				{g.Props[1].Lit, h.Props[0].Lit},
				{g.Justice[0].Lits[0], h.Justice[0].Lits[0]},
				{g.Justice[0].Lits[1], h.Justice[0].Lits[1]},
				{g.Fairness[0].Lit, h.Fairness[0].Lit},
			} {
				if a.Value(p[0]) != b.Value(p[1]) {
					t.Fatalf("seed %d: root %d differs", seed, i)
				}
			}
			a.Step()
			b.Step()
		}
	}
}

// counter returns a two-bit counter that an input enables and whose bad
// state is 3.
func counter() *Graph {
	g := New()
	en := g.AddInput("en")
	a, b := g.AddLatch("a", Init0), g.AddLatch("b", Init0)
	g.SetNext(a, g.Xor(a, en))
	g.SetNext(b, g.Xor(b, g.And(a, en)))
	g.AddBad("three", g.And(a, b))
	return g
}

func bits(s string) []bool {
	out := make([]bool, len(s))
	for i := range s {
		out[i] = s[i] == '1'
	}
	return out
}

func trace(loop int, init string, steps ...string) *Trace {
	t := &Trace{Init: bits(init), Loop: loop}
	for _, s := range steps {
		t.Inputs = append(t.Inputs, bits(s))
	}
	return t
}

func TestCheckTrace(t *testing.T) {
	g := counter()
	h := counter()
	h.AddConstraint("", MkLit(h.Inputs[0].Node, false))
	for _, c := range []struct {
		name string
		g    *Graph
		t    *Trace
		ok   bool
	}{
		{"three steps", g, trace(-1, "00", "1", "1", "1", "0"), true},
		{"with a pause", g, trace(-1, "00", "1", "0", "1", "1", "0"),
			true},
		{"too short", g, trace(-1, "00", "1", "1", "1"), false},
		{"wrong reset", g, trace(-1, "11", "1"), false},
		{"no step", g, trace(-1, "00"), false},
		{"wrong shape", g, trace(-1, "0", "1"), false},
		{"wrong inputs", g, trace(-1, "00", "11"), false},
		{"constrained", h, trace(-1, "00", "1", "1", "1", "1"), true},
		{"constraint fails at the end", h,
			trace(-1, "00", "1", "1", "1", "0"), false},
	} {
		if err := c.g.CheckTrace(0, c.t); err == nil != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	want := "1\nb0\n00\n1\n1\n1\n0\n.\n"
	got := string(g.Witness(0, trace(-1, "00", "1", "1", "1", "0")))
	if got != want {
		t.Errorf("witness:\n%s", got)
	}
}

func TestCheckLasso(t *testing.T) {
	g := counter()
	a := MkLit(g.Latches[0].Node, false)
	b := MkLit(g.Latches[1].Node, false)
	g.AddJustice("a", a)
	g.AddFairness("b", b)
	for _, c := range []struct {
		name string
		t    *Trace
		ok   bool
	}{
		{"round", trace(0, "00", "1", "1", "1", "1"), true},
		{"stay at 3", trace(3, "00", "1", "1", "1", "0"), true},
		{"stay at 1", trace(1, "00", "1", "0"), false},
		{"does not close", trace(0, "00", "1", "1"), false},
		{"no loop", trace(-1, "00", "1", "1", "1", "1"), false},
	} {
		if err := g.CheckLasso(0, c.t); err == nil != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	// A lasso is a trace of the safety form, one step longer.
	s := g.LiveToSafe(0)
	full := trace(-1, "00"+"00"+"0"+"00",
		"10", "10", "10", "01", "00")
	if err := s.CheckTrace(0, full); err != nil {
		t.Fatal(err)
	}
	l, err := g.LassoOf(full)
	if err != nil || l.Loop != 3 || l.Steps() != 4 {
		t.Fatalf("lasso %+v, %v", l, err)
	}
	if err := g.CheckLasso(0, l); err != nil {
		t.Fatal(err)
	}
	if _, err := g.LassoOf(trace(-1, "0000000", "10")); err == nil {
		t.Error("a trace without a saved state gives a lasso")
	}
}

// TestReaches: a run that Reaches accepts reaches the property with any
// values of the free inputs, and one that needs their values is refused.
func TestReaches(t *testing.T) {
	g := New()
	a, b := g.AddInput("a"), g.AddInput("b")
	g.AddBad("either", g.Or(a, b))
	g.AddBad("both", g.And(a, b))
	isB := func(i int) bool { return i == 1 }
	run := trace(-1, "", "11")
	if !g.Reaches(0, run, isB) || g.Reaches(1, run, isB) {
		t.Error("two gates")
	}
	yes, no := 0, 0
	r := &env.SplitMix64{State: 7}
	for seed := range uint64(3000) {
		g := randomGraph(seed, 4, 5, 12)
		x := &Trace{Init: make([]bool, len(g.Latches)), Loop: -1}
		for i, l := range g.Latches {
			x.Init[i] = l.Init == Init1 ||
				l.Init == InitFree && env.Intn(r, 2) == 1
		}
		fill := func(free func(int) bool) {
			for _, in := range x.Inputs {
				for i := range in {
					if free(i) {
						in[i] = env.Intn(r, 2) == 1
					}
				}
			}
		}
		for range 1 + env.Intn(r, 4) {
			x.Inputs = append(x.Inputs, make([]bool, len(g.Inputs)))
		}
		fill(func(int) bool { return true })
		free := func(i int) bool { return i >= 2 }
		if g.CheckTrace(0, x) != nil {
			if g.Reaches(0, x, free) {
				t.Fatalf("seed %d: no run at all", seed)
			}
			continue
		}
		if !g.Reaches(0, x, func(int) bool { return false }) {
			t.Fatalf("seed %d: with all inputs known", seed)
		}
		if !g.Reaches(0, x, free) {
			no++
			continue
		}
		yes++
		for range 20 {
			fill(free)
			if err := g.CheckTrace(0, x); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		}
	}
	if yes < 100 || no < 100 {
		t.Errorf("%d yes, %d no", yes, no)
	}
}
