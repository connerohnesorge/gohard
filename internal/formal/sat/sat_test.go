package sat_test

import (
	"fmt"
	"slices"
	"strconv"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/sat"
)

type cnf struct {
	vars    int
	clauses [][]sat.Lit
}

func (f *cnf) solver() (*sat.Solver, *proof.RUP) {
	r := &proof.RUP{}
	s := &sat.Solver{Budget: sat.NoLimit, Trace: r}
	for range f.vars {
		s.NewVar()
	}
	return s, r
}

// brute decides f under the assumptions by trying every assignment.
func (f *cnf) brute(assumps []sat.Lit) bool {
	holds := func(m int, l sat.Lit) bool {
		return m>>l.Var()&1 == 1 != l.Neg()
	}
next:
	for m := range 1 << f.vars {
		for _, l := range assumps {
			if !holds(m, l) {
				continue next
			}
		}
		for _, c := range f.clauses {
			if !slices.ContainsFunc(c,
				func(l sat.Lit) bool { return holds(m, l) }) {
				continue next
			}
		}
		return true
	}
	return false
}

func randomCNF(r env.Rand, vars, clauses, size int) *cnf {
	f := &cnf{vars: vars}
	for range clauses {
		c := make([]sat.Lit, 1+env.Intn(r, size))
		for i := range c {
			c[i] = sat.Lit(env.Intn(r, 2*vars))
		}
		f.clauses = append(f.clauses, c)
	}
	return f
}

// check compares one Solve with brute force, the model with the
// clauses, and the core and the learned clauses with the checker.
func check(t *testing.T, f *cnf, s *sat.Solver, r *proof.RUP,
	assumps []sat.Lit) {
	t.Helper()
	got := s.Solve(assumps...)
	want := sat.Unsat
	if f.brute(assumps) {
		want = sat.Sat
	}
	if got != want {
		t.Fatalf("Solve(%v) = %v, want %v\n%v", assumps, got, want, f)
	}
	if got == sat.Sat {
		for _, l := range assumps {
			if !s.Value(l) {
				t.Fatalf("the model breaks assumption %d", l)
			}
		}
		for _, c := range f.clauses {
			if !slices.ContainsFunc(c, s.Value) {
				t.Fatalf("the model breaks clause %v", c)
			}
		}
	} else {
		var neg []sat.Lit
		for _, l := range s.Core() {
			if !slices.Contains(assumps, l) {
				t.Fatalf("core %v is not among %v", s.Core(), assumps)
			}
			neg = append(neg, l.Not())
		}
		if f.brute(s.Core()) {
			t.Fatalf("core %v is satisfiable", s.Core())
		}
		if !r.Implied(neg) {
			t.Fatalf("core %v has no proof", s.Core())
		}
	}
	if r.Err != nil {
		t.Fatal(r.Err)
	}
}

// TestBruteForce: every answer on small random formulas, solved in
// pieces under changing assumptions, is the brute-force answer (P4).
func TestBruteForce(t *testing.T) {
	n := 3000
	if testing.Short() {
		n = 300
	}
	for seed := range n {
		r := &env.SplitMix64{State: uint64(seed)}
		vars := 1 + env.Intn(r, 12)
		full := randomCNF(r, vars, env.Intn(r, 5*vars+2), 4)
		f := &cnf{vars: vars}
		s, rup := f.solver()
		for i, c := range full.clauses {
			s.AddClause(c...)
			f.clauses = append(f.clauses, c)
			if i%7 != 6 && i != len(full.clauses)-1 {
				continue
			}
			as := make([]sat.Lit, env.Intn(r, 4))
			for j := range as {
				as[j] = sat.Lit(env.Intn(r, 2*vars))
			}
			check(t, f, s, rup, as)
		}
	}
}

// pigeons returns the unsatisfiable formula that puts n+1 pigeons into
// n holes.
func pigeons(n int) *cnf {
	f := &cnf{vars: n * (n + 1)}
	at := func(p, h int, neg bool) sat.Lit {
		return sat.MkLit(p*n+h, neg)
	}
	for p := range n + 1 {
		var c []sat.Lit
		for h := range n {
			c = append(c, at(p, h, false))
			for q := range p {
				f.clauses = append(f.clauses,
					[]sat.Lit{at(p, h, true), at(q, h, true)})
			}
		}
		f.clauses = append(f.clauses, c)
	}
	return f
}

// threeSAT returns a random formula near the hardest ratio, planted
// with a solution when plant is set.
func threeSAT(seed uint64, vars int, plant bool) *cnf {
	r := &env.SplitMix64{State: seed}
	model := make([]bool, vars)
	for i := range model {
		model[i] = r.Uint64()&1 == 1
	}
	f := &cnf{vars: vars}
	for len(f.clauses) < vars*43/10 {
		c := make([]sat.Lit, 3)
		ok := !plant
		for i := range c {
			c[i] = sat.Lit(env.Intn(r, 2*vars))
			ok = ok || model[c[i].Var()] != c[i].Neg()
		}
		if ok {
			f.clauses = append(f.clauses, c)
		}
	}
	return f
}

// TestProofs: on formulas that take thousands of conflicts, with
// reductions, vivification and mode switches, every learned clause
// passes the checker and every model satisfies the clauses.
func TestProofs(t *testing.T) {
	forms := []*cnf{pigeons(7)}
	for seed := range uint64(6) {
		forms = append(forms, threeSAT(seed, 170, false),
			threeSAT(seed, 200, true))
	}
	for i, f := range forms {
		s, r := f.solver()
		for _, c := range f.clauses {
			s.AddClause(c...)
		}
		st := s.Solve()
		t.Logf("%d: %v %+v", i, st, s.Stats)
		if r.Err != nil {
			t.Fatalf("formula %d: %v", i, r.Err)
		}
		switch st {
		case sat.Sat:
			for _, c := range f.clauses {
				if !slices.ContainsFunc(c, s.Value) {
					t.Fatalf("formula %d: model breaks %v", i, c)
				}
			}
			if i == 0 {
				t.Fatal("the pigeons fit")
			}
		case sat.Unsat:
			if !r.Implied(nil) {
				t.Fatalf("formula %d: no proof of false", i)
			}
			if i > 0 && i%2 == 0 {
				t.Fatalf("formula %d has a planted model", i)
			}
		default:
			t.Fatalf("formula %d: %v without a limit", i, st)
		}
	}
}

// TestBudget: a solver stops within its budget, and in slices gives the
// answer of one run (P7).
func TestBudget(t *testing.T) {
	f := pigeons(7)
	s, r := f.solver()
	for _, c := range f.clauses {
		s.AddClause(c...)
	}
	s.Budget = sat.Budget{Conflicts: 0, Steps: -1}
	if st := s.Solve(); st != sat.Unknown {
		t.Fatalf("no budget gives %v", st)
	}
	slices := 0
	for st := sat.Unknown; st == sat.Unknown; slices++ {
		s.Budget.Conflicts = s.Stats.Conflicts + 200
		if st = s.Solve(); st == sat.Sat {
			t.Fatal("the pigeons fit")
		}
		if s.Stats.Conflicts > s.Budget.Conflicts {
			t.Fatalf("%d conflicts on a budget of %d",
				s.Stats.Conflicts, s.Budget.Conflicts)
		}
	}
	if slices < 3 || r.Err != nil || !r.Implied(nil) {
		t.Fatalf("%d slices, %v", slices, r.Err)
	}
}

// TestDeterminism: two runs do the same work and find the same model.
func TestDeterminism(t *testing.T) {
	run := func() string {
		f := threeSAT(3, 220, true)
		s, _ := f.solver()
		s.Trace = nil
		for _, c := range f.clauses {
			s.AddClause(c...)
		}
		out := fmt.Sprint(s.Solve(), s.Stats)
		for v := range f.vars {
			out += strconv.FormatBool(s.Value(sat.MkLit(v, false)))
		}
		return out
	}
	if a, b := run(), run(); a != b {
		t.Fatalf("runs differ:\n%s\n%s", a, b)
	}
}

// TestCheckerRejects: the RUP checker does not accept a clause that
// does not follow.
func TestCheckerRejects(t *testing.T) {
	r := &proof.RUP{}
	r.Input([]sat.Lit{0, 2})
	r.Learn([]sat.Lit{0, 2, 4})
	if r.Err != nil {
		t.Fatalf("a weaker clause is refused: %v", r.Err)
	}
	r.Learn([]sat.Lit{0})
	if r.Err == nil {
		t.Fatal("a clause that does not follow is accepted")
	}
}

// FuzzSAT decodes the input into clauses and assumptions over eight
// variables and compares with brute force.
func FuzzSAT(f *testing.F) {
	f.Add([]byte{0x01, 0x10, 0xff, 0x03, 0xfe, 0x22, 0xff})
	f.Fuzz(func(t *testing.T, data []byte) {
		form := &cnf{vars: 8}
		s, r := form.solver()
		var c []sat.Lit
		for _, b := range data[:min(len(data), 400)] {
			switch {
			case b == 0xff:
				s.AddClause(c...)
				form.clauses = append(form.clauses, c)
				c = nil
			case b == 0xfe:
				check(t, form, s, r, c)
				c = nil
			default:
				c = append(c, sat.Lit(b&15))
			}
		}
		check(t, form, s, r, nil)
	})
}
