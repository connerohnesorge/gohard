package proof_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v3/internal/formal/proof"
)

// design returns a two-bit counter that runs 0, 1, 2, 0 and whose bad
// state is 3, with a delayed copy of the bad state as property 1 and a
// reachable state as property 2.
func design() *aig.Graph {
	g := aig.New()
	a := g.AddLatch("c[0]", aig.Init0)
	b := g.AddLatch("c[1]", aig.Init0)
	d := g.AddLatch("", aig.Init0)
	g.SetNext(a, g.And(a.Not(), b.Not()))
	g.SetNext(b, a)
	three := g.And(a, b)
	g.SetNext(d, three)
	g.AddBad("three", three)
	g.AddBad("was three", d)
	g.AddBad("two", b)
	return g
}

const invariant = `clause !"c[0]" !"c[1]"` + "\n"

func text(g *aig.Graph, body string) string {
	return "gohard-proof 1\nmodel " + proof.ModelHash(g) + "\n" + body +
		"end\n"
}

// TestCheck: hand-written certificates pass or fail for the reason
// their query gives.
func TestCheck(t *testing.T) {
	g := design()
	for _, c := range []struct{ name, body, want string }{
		{"invariant", "property 0 \"three\"\ndepth 0\n" + invariant, ""},
		{"1-induction", "property 0 \"three\"\ndepth 1\n", ""},
		{"nothing at depth 0", "property 0 \"three\"\ndepth 0\n",
			"safety"},
		{"unnamed latch", "property 1 \"was three\"\ndepth 0\n" +
			"clause !#2\n" + invariant, ""},
		{"not inductive", "property 1 \"was three\"\ndepth 0\n" +
			"clause !#2\n", "consecution"},
		{"depth 1 is too low", "property 1 \"was three\"\ndepth 1\n",
			"induction step"},
		{"depth 2", "property 1 \"was three\"\ndepth 2\n", ""},
		{"unique", "property 1 \"was three\"\ndepth 2\nunique\n", ""},
		{"wrong at reset", "property 0 \"three\"\ndepth 0\n" +
			"clause \"c[0]\"\n", "initiation"},
		{"empty clause", "property 0 \"three\"\ndepth 0\nclause\n",
			"initiation"},
		{"reachable", "property 2 \"two\"\ndepth 5\n", "base case"},
		{"another property", "property 1 \"three\"\ndepth 2\n",
			"the certificate is about"},
		{"reachable at depth 2", "property 2 \"two\"\ndepth 2\nunique\n",
			"induction step"},
	} {
		src := text(g, c.body)
		cert, err := proof.Parse([]byte(src), g)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if got := string(cert.Encode(g)); c.want == "" && got != src {
			t.Errorf("%s: encoded as\n%s", c.name, got)
		}
		err = proof.Check(g, cert, 0)
		if c.want == "" && err != nil ||
			c.want != "" && (err == nil ||
				!strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// TestUnique: a property that no depth proves without unique states. A
// latch that holds its value forever may start bad after any number of
// good-looking steps.
func TestUnique(t *testing.T) {
	g := aig.New()
	hold := g.AddLatch("hold", aig.Init0)
	seen := g.AddLatch("seen", aig.Init0)
	in := g.AddInput("in")
	g.SetNext(seen, g.And(hold, in))
	g.AddBad("", seen)
	c := &proof.Certificate{Depth: 3}
	if err := proof.Check(g, c, 0); err == nil {
		t.Error("the property is 3-inductive without unique states")
	}
	c.Unique = true
	if err := proof.Check(g, c, 0); err != nil {
		t.Error(err)
	}
}

// spinner returns n latches in a ring with one token, whose bad state,
// two tokens side by side while the input says so, needs unique states
// and depth n. Next to it runs a six-bit counter that may set the latch
// z only when z is set already, so z is 0 for good.
func spinner(n int) *aig.Graph {
	g := aig.New()
	in := g.AddInput("in")
	ls := make([]aig.Lit, n)
	for i := range ls {
		init := aig.Init0
		if i == 0 {
			init = aig.Init1
		}
		ls[i] = g.AddLatch("", init)
	}
	for i, l := range ls {
		g.SetNext(l, ls[(i+1)%n])
	}
	z := g.AddLatch("z", aig.Init0)
	carry := aig.True
	for range 6 {
		b := g.AddLatch("", aig.Init0)
		g.SetNext(b, g.Xor(b, carry))
		carry = g.And(carry, b)
	}
	g.SetNext(z, g.And(z, carry))
	g.AddBad("", g.Or(g.AndN(in, ls[0], ls[1]), z))
	return g
}

// TestUniqueSupport: states that differ only in latches that feed a
// constant one do not count as different, so the certificate that the
// engine finds on the reduced model holds on the whole one. Without the
// clause, z could depend on them.
func TestUniqueSupport(t *testing.T) {
	g := spinner(3)
	c := &proof.Certificate{Depth: 3, Unique: true,
		Clauses: []proof.Clause{{{Latch: 3}}}}
	if err := proof.Check(g, c, 0); err != nil {
		t.Error(err)
	}
	c.Clauses = nil
	if err := proof.Check(g, c, 0); err == nil {
		t.Error("the counter's 64 states are left out without a reason")
	}
}

// TestDeepCertificates: a long path with unique states is checked with
// few of its pairs, and a depth that a file makes up ends the check
// instead of the memory.
func TestDeepCertificates(t *testing.T) {
	g := spinner(120)
	c := &proof.Certificate{Depth: 120, Unique: true,
		Clauses: []proof.Clause{{{Latch: 120}}}}
	// All 7260 pairs would take 871200 variables.
	if err := proof.Check(g, c, 100_000_000); err != nil {
		t.Error(err)
	}
	for _, d := range []int{100_000, 1 << 40} {
		c := &proof.Certificate{Depth: d, Property: "three"}
		err := proof.Check(design(), c, 10_000_000)
		if !errors.Is(err, proof.ErrBudget) {
			t.Errorf("depth %d: %v", c.Depth, err)
		}
	}
}

func TestCheckLimits(t *testing.T) {
	// Two parities of the same inputs, taken in different orders.
	p := aig.New()
	in := make([]aig.Lit, 10)
	x, y := aig.False, aig.False
	for i := range in {
		in[i] = p.AddInput("")
		x = p.Xor(x, in[i])
	}
	for i := range in {
		y = p.Xor(y, in[(i*3+4)%len(in)])
	}
	p.AddBad("", p.Xor(x, y))
	c := &proof.Certificate{}
	if err := proof.Check(p, c, 100); !errors.Is(err, proof.ErrBudget) {
		t.Errorf("a budget of 100 steps gives %v", err)
	}
	if err := proof.Check(p, c, 0); err != nil {
		t.Error(err)
	}
	g := design()
	for _, c := range []*proof.Certificate{
		{Index: 9}, {Index: -1}, {Depth: -1, Property: "three"},
		{Property: "three", Clauses: []proof.Clause{{{Latch: 7}}}},
	} {
		if err := proof.Check(g, c, 0); err == nil {
			t.Errorf("%+v is accepted", c)
		}
	}
}

func TestParseErrors(t *testing.T) {
	g := design()
	ok := text(g, "property 0 \"three\"\ndepth 0\n"+invariant)
	for _, c := range []struct{ name, old, new, want string }{
		{"magic", "proof 1", "proof 2", "line 1: not a proof"},
		{"model", "model", "modal", "expected the model"},
		{"property", "property 0", "property 7", "no property"},
		{"negative property", "property 0", "property -1", "no property"},
		{"name", `"three"`, `three`, "bad property name"},
		{"depth", "depth 0", "depth x", "bad depth"},
		{"latch", "c[1]", "c[2]", "line 6: the model has no latch"},
		{"quote", `c[1]"`, "c[1]", "bad latch name"},
		{"index", `!"c[1]"`, "#0", "no latch #0"},
		{"word", "clause !", "clauses !", "expected a space"},
		{"end", "end\n", "", "expected a clause or the end"},
		{"tail", "end\n", "end\nmore\n", "expected a clause or the end"},
	} {
		_, err := proof.Parse([]byte(strings.Replace(ok, c.old, c.new, 1)),
			g)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.name, err, c.want)
		}
	}
}

// FuzzProof: Parse never panics, what it accepts is stable under
// writing and reading, and Check never panics on it.
func FuzzProof(f *testing.F) {
	g := design()
	f.Add([]byte(text(g, "property 0 \"three\"\ndepth 0\n"+invariant)))
	f.Add([]byte(text(g, "property 1 \"\"\ndepth 2\nunique\nclause #2\n")))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := proof.Parse(data, g)
		if err != nil {
			return
		}
		a := c.Encode(g)
		d, err := proof.Parse(a, g)
		if err != nil || !bytes.Equal(d.Encode(g), a) {
			t.Fatalf("not stable (%v):\n%s", err, a)
		}
		if c.Depth < 20 {
			_ = proof.Check(g, c, 100_000)
		}
	})
}
