package mc

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

func count(t *testing.T, n int) uint64 {
	if testing.Short() {
		return uint64(n / 10)
	}
	return uint64(n)
}

// verify compares a result about property 0 with the reference model
// and checks its trace or certificate.
func verify(g *aig.Graph, r *Result, want int) error {
	switch r.Verdict {
	case Unknown:
		if want > 0 && r.Safe >= want {
			return fmt.Errorf("safe to %d, but a trace has %d steps",
				r.Safe, want)
		}
	case Reached:
		if want == 0 {
			return errors.New("an unreachable property is reached")
		}
		n := r.Trace.Steps()
		if n < want || r.Shortest && n != want {
			return fmt.Errorf("%d steps (shortest: %v), want %d", n,
				r.Shortest, want)
		}
		return g.CheckTrace(0, r.Trace)
	case Holds:
		if want > 0 {
			return fmt.Errorf("proved, but %d steps reach it", want)
		}
		return proof.Check(g, r.Proof, 0)
	}
	return nil
}

// TestEngines: every engine alone, and the portfolio, agree with the
// explicit model on random graphs; every trace replays, a BMC trace is
// a shortest one, and every certificate passes the checker (P4).
func TestEngines(t *testing.T) {
	verdicts := map[string]int{}
	for seed := range count(t, 600) {
		g := randomModel(seed, 1+int(seed%8))
		want := enumerate(g, 0).steps()
		for _, es := range [][]Engine{
			{BMC}, {KInduction}, {PDR}, nil,
		} {
			o := Options{Engines: es, Budget: 5_000_000, Depth: 300}
			if len(es) > 0 && es[0] == KInduction {
				o.Budget = 200_000 // it may need every state on a path
			}
			r, err := Check(g, 0, o)
			if err != nil {
				t.Fatalf("seed %d %v: %v", seed, es, err)
			}
			if (len(es) == 0 || es[0] == PDR) && r.Verdict == Unknown {
				t.Fatalf("seed %d %v: no verdict", seed, es)
			}
			if len(es) > 0 && es[0] == BMC && want > 0 &&
				r.Verdict != Reached {
				t.Fatalf("seed %d: BMC misses a trace of %d", seed, want)
			}
			if err := verify(g, r, want); err != nil {
				t.Fatalf("seed %d %v: %v", seed, es, err)
			}
			verdicts[fmt.Sprint(r.Engine, " ", r.Verdict)]++
			if r.Proof != nil && r.Proof.Unique {
				verdicts["unique"]++
			}
		}
	}
	t.Log(verdicts)
	for _, k := range []string{"pdr holds", "pdr reached",
		"k-induction holds", "bmc reached"} {
		if verdicts[k] == 0 {
			t.Errorf("no %s among the random graphs", k)
		}
	}
}

// TestJustice: liveness verdicts agree with a search for a lasso.
func TestJustice(t *testing.T) {
	lassos, safe := 0, 0
	for seed := range count(t, 400) {
		g := randomModel(seed+5000, 1+int(seed%5))
		want := enumerate(g, 0).lasso()
		r, err := CheckJustice(g, 0, Options{Budget: 20_000_000})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		switch r.Verdict {
		case Reached:
			lassos++
			if !want {
				t.Fatalf("seed %d: a lasso that cannot be", seed)
			}
			if err := g.CheckLasso(0, r.Trace); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		case Holds:
			safe++
			if want {
				t.Fatalf("seed %d: missed a lasso", seed)
			}
			if err := proof.Check(g.LiveToSafe(0), r.Proof, 0); err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
		default:
			t.Fatalf("seed %d: no verdict", seed)
		}
	}
	if lassos == 0 || safe == 0 {
		t.Errorf("%d lassos, %d proofs", lassos, safe)
	}
}

// TestMutatedProofs: after any change to one clause of a certificate,
// or without it, the checker accepts it exactly when it still proves
// the property by the definition, and most changes make it fail.
func TestMutatedProofs(t *testing.T) {
	failed, passed := 0, 0
	for seed := range count(t, 300) {
		g := randomModel(seed, 3+int(seed%4))
		r, err := Check(g, 0, Options{Engines: []Engine{PDR}})
		if err != nil {
			t.Fatal(err)
		}
		if r.Verdict != Holds {
			continue
		}
		x := enumerate(g, 0)
		if !x.proves(r.Proof) {
			t.Fatalf("seed %d: the certificate proves nothing", seed)
		}
		try := func(edit func(cs []proof.Clause) []proof.Clause) {
			c := *r.Proof
			c.Clauses = nil
			for _, cl := range r.Proof.Clauses {
				c.Clauses = append(c.Clauses, slices.Clone(cl))
			}
			c.Clauses = edit(c.Clauses)
			err := proof.Check(g, &c, 0)
			if err == nil != x.proves(&c) {
				t.Fatalf("seed %d: checker says %v\n%s", seed, err,
					c.Encode(g))
			}
			if err != nil {
				failed++
			} else {
				passed++
			}
		}
		for i, cl := range r.Proof.Clauses {
			try(func(cs []proof.Clause) []proof.Clause {
				return slices.Delete(cs, i, i+1)
			})
			for j := range cl {
				try(func(cs []proof.Clause) []proof.Clause {
					cs[i][j].Value = !cs[i][j].Value
					return cs
				})
				try(func(cs []proof.Clause) []proof.Clause {
					cs[i] = slices.Delete(cs[i], j, j+1)
					return cs
				})
			}
		}
	}
	t.Logf("%d changes fail, %d leave a proof", failed, passed)
	if failed <= passed {
		t.Error("most changes should fail")
	}
}

// TestInductionProofs: the checker accepts no certificate with a depth,
// with or without unique states and with whatever clauses, about a
// property that a trace reaches.
func TestInductionProofs(t *testing.T) {
	accepted, unique := 0, 0
	for seed := range count(t, 3000) {
		r := &env.SplitMix64{State: seed + 77}
		n := 2 + env.Intn(r, 5)
		g := randomModel(seed+40000, n)
		reached := enumerate(g, 0).steps() > 0
		var cls []proof.Clause
		if seed%2 == 0 {
			_, q := prepare(g, 0)
			cls = q.certificate(g, 0, nil, 0, false).Clauses
		}
		lit := func() proof.LatchLit {
			return proof.LatchLit{Latch: env.Intn(r, n),
				Value: env.Intn(r, 4) == 0}
		}
		for range env.Intn(r, 4) {
			a, b := lit(), lit()
			switch env.Intn(r, 3) {
			case 0:
				cls = append(cls, proof.Clause{a})
			case 1: // one side of an equality
				cls = append(cls, proof.Clause{a, b})
			default:
				c, d := a, b
				c.Value, d.Value = !a.Value, !b.Value
				cls = append(cls, proof.Clause{a, b}, proof.Clause{d, c})
			}
		}
		for depth := range 6 {
			for _, u := range []bool{false, true} {
				c := &proof.Certificate{Property: "p", Depth: depth,
					Unique: u, Clauses: cls}
				if proof.Check(g, c, 0) != nil {
					continue
				}
				if reached {
					t.Fatalf("seed %d: a false proof\n%s\n%s", seed,
						c.Encode(g), g.ASCII())
				}
				accepted++
				if u && depth > 0 {
					c.Unique = false
					if proof.Check(g, c, 0) != nil {
						unique++
					}
				}
			}
		}
	}
	if accepted == 0 || unique == 0 {
		t.Errorf("%d accepted, %d for unique states", accepted, unique)
	}
}

// TestReducedInduction: the certificate of a k-induction on a reduced
// model passes on the given one, where a latch that was replaced has a
// cone of its own.
func TestReducedInduction(t *testing.T) {
	g := ring(3)
	g.Props = nil
	z := g.AddLatch("z", aig.Init0)
	carry := aig.True
	for range 6 {
		b := g.AddLatch("", aig.Init0)
		g.SetNext(b, g.Xor(b, carry))
		carry = g.And(carry, b)
	}
	g.SetNext(z, g.And(z, carry))
	in := g.AddInput("")
	a, b := aig.MkLit(g.Latches[0].Node, false),
		aig.MkLit(g.Latches[1].Node, false)
	g.AddBad("", g.Or(g.AndN(in, a, b), z))
	r, err := Check(g, 0, Options{Engines: []Engine{KInduction}})
	if err != nil {
		t.Fatal(err)
	}
	if r.Verdict != Holds || !r.Proof.Unique ||
		len(r.Proof.Clauses) != 1 {
		t.Fatalf("%+v", r)
	}
}

// TestBaseTooLarge: k-induction whose base case outgrows its unrolling
// has no verdict, not a proof.
func TestBaseTooLarge(t *testing.T) {
	g := aig.New()
	a, b := g.AddLatch("a", aig.Init1), g.AddLatch("b", aig.Init0)
	g.SetNext(a, aig.False)
	g.SetNext(b, a)
	g.AddBad("", b) // reached at the second step
	d := newKind(g)
	d.base.room = 0
	d.holds, d.k = true, 2
	if st := d.run(1 << 30); st != sat.Unknown || !d.stuck() {
		t.Errorf("%v, stuck: %v", st, d.stuck())
	}
}

// ring returns a model that needs an invariant: a token moves around n
// one-hot latches when the input says so; the bad state has two.
func ring(n int) *aig.Graph {
	g := aig.New()
	go1 := g.AddInput("move")
	ls := make([]aig.Lit, n)
	for i := range ls {
		init := aig.Init0
		if i == 0 {
			init = aig.Init1
		}
		ls[i] = g.AddLatch(fmt.Sprintf("tb.token[%d]", i), init)
	}
	var two []aig.Lit
	for i, l := range ls {
		g.SetNext(l, g.Mux(go1, ls[(i+n-1)%n], l))
		for j := range i {
			two = append(two, g.And(l, ls[j]))
		}
	}
	g.AddBad("two tokens", g.OrN(two...))
	g.AddCover("last", ls[n-1])
	return g
}

// TestRing checks the text of a certificate and that breaking the
// design breaks its proof.
func TestRing(t *testing.T) {
	g := ring(4)
	r, err := Check(g, 0, Options{Engines: []Engine{PDR}})
	if err != nil || r.Verdict != Holds {
		t.Fatal(r, err)
	}
	text := r.Proof.Encode(g)
	if !strings.Contains(string(text),
		`clause !"tb.token[0]" !"tb.token[1]"`+"\n") {
		t.Errorf("certificate:\n%s", text)
	}
	c, err := proof.Parse(text, g)
	if err != nil || c.Stale(g) {
		t.Fatal(err, c.Stale(g))
	}
	if err := proof.Check(g, c, 0); err != nil {
		t.Fatal(err)
	}
	h := ring(4)
	h.Latches[2].Init = aig.Init1
	if c, err = proof.Parse(text, h); err != nil || !c.Stale(h) {
		t.Fatal(err, c.Stale(h))
	}
	if err := proof.Check(h, c, 0); err == nil {
		t.Error("the proof survives a second token")
	}
	cov, err := Check(g, 1, Options{})
	if err != nil || cov.Verdict != Reached || cov.Trace.Steps() != 4 {
		t.Fatal(cov, err)
	}
}

// backwards runs jobs from the last to the first.
type backwards struct{}

func (backwards) Run(_, n int, job func(int)) {
	for i := n - 1; i >= 0; i-- {
		job(i)
	}
}

// TestDeterminism: the result does not depend on the job runner (P1).
func TestDeterminism(t *testing.T) {
	show := func(g *aig.Graph, j env.Jobs) string {
		r, err := Check(g, 0, Options{Jobs: j})
		if err != nil {
			t.Fatal(err)
		}
		out := fmt.Sprintf("%v %v %d %d\n", r.Verdict, r.Engine, r.Safe,
			r.Steps)
		if r.Trace != nil {
			out += string(g.Witness(0, r.Trace))
		}
		if r.Proof != nil {
			out += string(r.Proof.Encode(g))
		}
		return out
	}
	for seed := range count(t, 200) {
		g := randomModel(seed, 8)
		a, b := show(g, env.Sequential{}), show(g, backwards{})
		if a != b {
			t.Fatalf("seed %d:\n%s\n%s", seed, a, b)
		}
	}
}

// multiplier returns a model whose bad state needs the factors of a
// 2n-bit number, which no small budget finds.
func multiplier(n int, product uint64) *aig.Graph {
	g := aig.New()
	word := func(name string) []aig.Lit {
		w := make([]aig.Lit, n)
		for i := range w {
			in := g.AddInput(fmt.Sprint(name, i))
			w[i] = g.AddLatch("", aig.Init0)
			g.SetNext(w[i], in)
		}
		return w
	}
	a, b := word("a"), word("b")
	sum := make([]aig.Lit, 2*n)
	for i, x := range a {
		carry := aig.False
		for j, y := range b {
			p, s := g.And(x, y), sum[i+j]
			t := g.Xor(p, s)
			sum[i+j] = g.Xor(t, carry)
			carry = g.Or(g.And(p, s), g.And(t, carry))
		}
		sum[i+n] = carry
	}
	eq := make([]aig.Lit, 2*n)
	for i, s := range sum {
		eq[i] = s.NotIf(product>>i&1 == 0)
	}
	one := func(w []aig.Lit) aig.Lit { return g.OrN(w[1:]...) }
	g.AddBad("factors", g.AndN(g.AndN(eq...), one(a), one(b)))
	return g
}

// TestBudget: a check stops within its budget, or when Stop says so,
// and says how far it got (P7).
func TestBudget(t *testing.T) {
	g := multiplier(20, 1000003*999983)
	r, err := Check(g, 0, Options{Budget: 1_000_000})
	if err != nil || r.Verdict != Unknown || r.Safe != 1 {
		t.Fatalf("%+v, %v", r, err)
	}
	if r.Steps > 3*1_200_000 {
		t.Errorf("%d steps on a budget of a million each", r.Steps)
	}
	polls := 0
	r, err = Check(g, 0, Options{Stop: func() bool {
		polls++
		return polls > 2
	}})
	if err != nil || r.Verdict != Unknown || r.Steps == 0 {
		t.Fatalf("%+v, %v", r, err)
	}
	r, err = Check(multiplier(6, 47*53), 0, Options{})
	if err != nil || r.Verdict != Reached || r.Trace.Steps() != 2 {
		t.Fatalf("%+v, %v", r, err)
	}
	// BMC alone, to a depth: the on-save tier.
	r, err = Check(ring(6), 1, Options{Engines: []Engine{BMC}, Depth: 5})
	if err != nil || r.Verdict != Unknown || r.Safe != 5 {
		t.Fatalf("%+v, %v", r, err)
	}
}

// TestCanonical: a trace has no input set that it does not need.
func TestCanonical(t *testing.T) {
	g := ring(3)
	noise := g.AddInput("noise")
	g.AddBad("needs one move", g.And(g.Props[1].Lit, g.Or(noise, aig.True)))
	r, err := Check(g, 1, Options{})
	if err != nil || r.Verdict != Reached {
		t.Fatal(r, err)
	}
	want := "1\nb1\n100\n10\n10\n00\n.\n"
	if got := string(g.Witness(1, r.Trace)); got != want {
		t.Errorf("witness:\n%s", got)
	}
}

// TestConstraintsEndTraces: when no trace is long enough for the
// property, it is proved.
func TestConstraintsEndTraces(t *testing.T) {
	g := aig.New()
	a := g.AddLatch("a", aig.Init0)
	b := g.AddLatch("b", aig.Init0)
	g.SetNext(a, aig.True)
	g.SetNext(b, a)
	g.AddConstraint("", a.Not())
	g.AddBad("", b)
	r, err := Check(g, 0, Options{})
	if err != nil || r.Verdict != Holds {
		t.Fatalf("%+v, %v", r, err)
	}
	if err := proof.Check(g, r.Proof, 0); err != nil {
		t.Fatal(err)
	}
}

// FuzzModelCheck checks the portfolio against the explicit model on
// random graphs.
func FuzzModelCheck(f *testing.F) {
	f.Add(uint64(1), byte(5))
	f.Fuzz(func(t *testing.T, seed uint64, latches byte) {
		g := randomModel(seed, 1+int(latches%8))
		r, err := Check(g, 0, Options{Budget: 5_000_000})
		if err == nil && r.Verdict == Unknown {
			err = errors.New("no verdict")
		}
		if err == nil {
			err = verify(g, r, enumerate(g, 0).steps())
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, g.ASCII())
		}
	})
}

// TestSlices: an engine interrupted every few steps still gives the
// verdict of the explicit model.
func TestSlices(t *testing.T) {
	for seed := range count(t, 300) {
		g := randomModel(seed+9000, 1+int(seed%7))
		want := enumerate(g, 0).steps() > 0
		small, _ := prepare(g, 0)
		if small.Props[0].Lit == aig.False {
			continue
		}
		p := newPDR(small)
		st := sat.Unknown
		for i := 0; st == sat.Unknown; i++ {
			if i > 100_000 {
				t.Fatalf("seed %d: no progress", seed)
			}
			st = p.run(300)
		}
		if want != (st == sat.Sat) {
			t.Fatalf("seed %d: %v, reachable: %v", seed, st, want)
		}
	}
}

// TestCorrespond: copies of a register, plain or inverted, and
// registers that never change leave the model, and the certificate
// says why they may.
func TestCorrespond(t *testing.T) {
	g := aig.New()
	in := g.AddInput("in")
	a := g.AddLatch("a", aig.Init0)
	b := g.AddLatch("b", aig.Init0)
	n := g.AddLatch("n", aig.Init1)
	z := g.AddLatch("z", aig.Init1)
	f := g.AddLatch("f", aig.InitFree)
	g.SetNext(a, g.Xor(a, in))
	g.SetNext(b, g.Xor(b, in))
	g.SetNext(n, g.Xor(n, in))
	g.SetNext(z, g.Or(z, in))
	g.AddBad("", g.OrN(g.Xor(a, b), g.Eq(a, n), z.Not()))
	g.AddBad("", g.And(f, g.And(a, n.Not())))
	small, q := prepare(g, 0)
	if small.Props[0].Lit != aig.False || len(q.facts) != 5 {
		t.Errorf("%d latches, facts %v", len(small.Latches), q.facts)
	}
	r, err := Check(g, 0, Options{})
	if err != nil || r.Verdict != Holds {
		t.Fatal(r, err)
	}
	if err := proof.Check(g, r.Proof, 0); err != nil {
		t.Error(err)
	}
	small, _ = prepare(g, 1)
	if len(small.Latches) != 2 {
		t.Errorf("%d latches are left, want a and f", len(small.Latches))
	}
	r, err = Check(g, 1, Options{})
	if err != nil || r.Verdict != Reached || r.Trace.Steps() != 2 ||
		!r.Trace.Init[4] || !r.Trace.Init[2] {
		t.Fatal(r, err)
	}
}

// TestGroups: BMC that checks frames in groups from the start still
// finds a shortest trace, in one run or in slices, and none beyond its
// limit or that breaks a constraint.
func TestGroups(t *testing.T) {
	long := 0
	for seed := range count(t, 600) {
		g := randomModel(seed+20000, 1+int(seed%8))
		want := enumerate(g, 0).steps()
		small, m := prepare(g, 0)
		if small.Props[0].Lit == aig.False {
			continue
		}
		if want == 0 {
			// A constraint may fail only at the last frame of a group.
			b := newBMC(small, 12)
			b.grow = 0
			if st := b.run(1 << 40); st != sat.Unknown || !b.stuck() {
				t.Fatalf("seed %d: %v, but no trace exists", seed, st)
			}
			continue
		}
		if want > 3 {
			long++
		}
		for _, steps := range []int64{1 << 40, 1000} {
			for _, limit := range []int{0, want, want - 1} {
				b := newBMC(small, 0)
				b.limit(limit)
				b.grow = 0
				st := sat.Unknown
				for st == sat.Unknown && !b.stuck() && want > 1 {
					st = b.run(steps)
				}
				switch {
				case want == 1:
				case limit == want-1:
					if st != sat.Unknown || b.k != limit {
						t.Fatalf("seed %d: %v at %d of %d", seed, st, b.k,
							limit)
					}
				case st != sat.Sat || b.trace.Steps() != want:
					t.Fatalf("seed %d: %v, want %d steps", seed, st, want)
				default:
					err := g.CheckTrace(0, m.trace(g, b.trace))
					if err != nil {
						t.Fatalf("seed %d: %v", seed, err)
					}
				}
			}
		}
	}
	if long == 0 {
		t.Error("no trace is longer than a group")
	}
}
