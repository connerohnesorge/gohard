package sat

import "math"

// Lit is a variable with a sign: variable index times two, plus one
// when negated.
type Lit uint32

// MkLit returns the literal of variable v, negated when neg is set.
func MkLit(v int, neg bool) Lit {
	l := Lit(v) << 1
	if neg {
		l |= 1
	}
	return l
}

// Var returns the literal's variable.
func (l Lit) Var() int { return int(l >> 1) }

// Neg reports whether the literal is negated.
func (l Lit) Neg() bool { return l&1 != 0 }

// Not returns the negation of the literal.
func (l Lit) Not() Lit { return l ^ 1 }

// Status is the answer of Solve.
type Status int8

// The answers.
const (
	Unknown Status = iota // the budget ran out
	Sat
	Unsat
)

func (s Status) String() string {
	switch s {
	case Sat:
		return "sat"
	case Unsat:
		return "unsat"
	}
	return "unknown"
}

// Budget bounds the work of a solver in total over its life. A negative
// field is no limit.
type Budget struct {
	Conflicts int64
	Steps     int64
}

// NoLimit is the budget without limits.
var NoLimit = Budget{-1, -1}

// Stats counts the work of a solver.
type Stats struct {
	Conflicts int64
	Decisions int64
	Steps     int64 // literals propagated and clauses visited
	Restarts  int64
	Learned   int64
	Deleted   int64
}

// Tracer receives the clauses of a solver, for proof checking. The
// slices are valid only during the call.
type Tracer interface {
	// Input is a clause the caller added.
	Input(lits []Lit)
	// Learn is a clause implied by the clauses so far, by unit
	// propagation alone. The empty clause and the negated core of an
	// Unsat answer are learned last.
	Learn(lits []Lit)
	// Delete is a clause the solver no longer uses.
	Delete(lits []Lit)
}

// cref is the position of a clause in the arena; 0 is none.
type cref uint32

// binary marks the cref of a two-literal clause in a watch.
const binary cref = 1 << 31

type watch struct {
	blocker Lit
	c       cref
}

// A clause in the arena is its size, a word of flags, and its literals;
// the first two are watched. The arena is a []Lit, so the first two
// words are numbers held in a Lit.
const (
	hdr = 2

	flagLearnt  = 1 << 0
	flagDead    = 1 << 1
	flagMoved   = 1 << 2 // the size word is the new cref
	flagVivi    = 1 << 3 // tried by vivify
	flagUsedPos = 4      // two bits, rounds left to keep it
	flagUsed    = 3 << flagUsedPos
	lbdPos      = 8
)

const noLevel = math.MaxInt32

// Solver is an incremental SAT solver. The zero Solver is ready to use.
type Solver struct {
	// Budget is the limit on Stats; the zero value permits nothing, so
	// set it (or NoLimit) before Solve.
	Budget Budget
	Stats  Stats
	// Trace, when set before the first clause, receives every clause.
	Trace Tracer

	arena   []Lit
	learnts []cref
	origs   []cref
	wasted  int

	watches [][]watch // by literal: the clauses that watch it
	vals    []int8    // by literal: 1 true, -1 false, 0 open
	level   []int32
	reason  []cref
	phase   []bool // saved value, true for positive
	best    []bool
	bestLen int
	unsat   bool // the clauses are contradictory without assumptions

	trail  []Lit
	limits []int
	qhead  int

	act    []float64
	actInc float64
	heap   varHeap
	decide []bool

	seen     []uint8
	toClear  []int
	stack    []Lit
	learnt   []Lit
	levels   []uint32 // by level: stamp for LBD
	stamp    uint32
	marks    []uint32 // by literal: stamp for binary minimization
	markStmp uint32

	assumps []Lit
	core    []Lit
	model   bool

	fast, slow   int64 // glue averages, 32 fraction bits
	stable       bool
	modeLeft     int64
	modeLen      int64
	luby         int64
	lubyLeft     int64
	reduceAt     int64
	reduceN      int64
	vivifyAt     int64
	rephaseAt    int64
	rephaseN     int64
	simplified   int // trail length at level 0 of the last simplify
	simplifyAt   int64
	viviSteps    int64
	sinceRestart int64
	buf          []Lit
}

// NewVar adds a variable and returns its index.
func (s *Solver) NewVar() int {
	v := len(s.level)
	if v == 0 {
		s.init()
	}
	s.watches = append(s.watches, nil, nil)
	s.vals = append(s.vals, 0, 0)
	s.level = append(s.level, 0)
	s.reason = append(s.reason, 0)
	s.phase = append(s.phase, false)
	s.best = append(s.best, false)
	s.act = append(s.act, 0)
	s.seen = append(s.seen, 0)
	s.marks = append(s.marks, 0, 0)
	s.decide = append(s.decide, true)
	s.heap.grow(v + 1)
	s.heap.push(v, s.act)
	return v
}

func (s *Solver) init() {
	s.arena = append(s.arena, 0) // no clause has cref 0
	s.actInc = 1
	s.levels = append(s.levels, 0)
	s.modeLen = 1000
	s.modeLeft = s.modeLen
	s.reduceAt = 2000
	s.vivifyAt = 4000
	s.rephaseAt = 1000
}

// NumVars returns the number of variables.
func (s *Solver) NumVars() int { return len(s.level) }

// NumClauses returns the number of clauses kept, given and learned,
// without the unit clauses.
func (s *Solver) NumClauses() int { return len(s.origs) + len(s.learnts) }

// SetPhase sets the value variable v is first tried with.
func (s *Solver) SetPhase(v int, value bool) { s.phase[v] = value }

// Bump raises the priority of variable v among the decisions.
func (s *Solver) Bump(v int) { s.bump(v) }

// SetDecision says whether Solve may branch on v. A model leaves a
// variable open when it is not a decision variable and nothing implies
// it; the caller vouches that any value then completes the model.
func (s *Solver) SetDecision(v int, on bool) {
	s.decide[v] = on
	if on {
		s.heap.push(v, s.act)
	}
}

func (s *Solver) lits(c cref) []Lit {
	return s.arena[c+hdr : c+hdr+cref(s.arena[c])]
}

func (s *Solver) decisionLevel() int { return len(s.limits) }

// AddClause adds a clause. It returns false when the clauses have
// become contradictory. It ends the validity of the last model.
func (s *Solver) AddClause(lits ...Lit) bool {
	s.cancel(0)
	s.model = false
	if s.Trace != nil {
		s.Trace.Input(lits)
	}
	if s.unsat {
		return false
	}
	// Drop false and repeated literals; skip satisfied clauses.
	s.markStmp++
	out := s.buf[:0]
	sat := false
	for _, l := range lits {
		switch {
		case s.vals[l] > 0 || s.marks[l^1] == s.markStmp:
			sat = true
		case s.vals[l] < 0 || s.marks[l] == s.markStmp:
			continue
		}
		s.marks[l] = s.markStmp
		out = append(out, l)
	}
	s.buf = out
	if sat {
		return true
	}
	if s.Trace != nil && len(out) < len(lits) {
		s.Trace.Learn(out)
	}
	switch len(out) {
	case 0:
		s.unsat = true
		return false
	case 1:
		s.enqueue(out[0], 0)
		if s.propagate() != 0 {
			s.contradiction()
			return false
		}
	default:
		s.origs = append(s.origs, s.alloc(out, 0))
	}
	return true
}

func (s *Solver) contradiction() {
	s.unsat = true
	if s.Trace != nil {
		s.Trace.Learn(nil)
	}
}

func (s *Solver) alloc(lits []Lit, flags Lit) cref {
	c := cref(len(s.arena))
	if len(s.arena)+len(lits)+hdr >= int(binary) {
		panic("sat: the clause arena is full")
	}
	s.arena = append(s.arena, Lit(len(lits)), flags)
	s.arena = append(s.arena, lits...)
	s.attach(c)
	return c
}

func (s *Solver) attach(c cref) {
	a, b := s.arena[c+hdr], s.arena[c+hdr+1]
	w := c
	if s.arena[c] == 2 {
		w |= binary
	}
	s.watches[a] = append(s.watches[a], watch{b, w})
	s.watches[b] = append(s.watches[b], watch{a, w})
}

func (s *Solver) enqueue(l Lit, r cref) {
	v := l >> 1
	s.vals[l] = 1
	s.vals[l^1] = -1
	s.level[v] = int32(len(s.limits))
	s.reason[v] = r
	s.trail = append(s.trail, l)
}

// propagate assigns every consequence of the trail and returns a
// clause that became false, or 0.
func (s *Solver) propagate() cref {
	vals, arena := s.vals, s.arena
	steps := int64(0)
	var confl cref
	for s.qhead < len(s.trail) && confl == 0 {
		np := s.trail[s.qhead] ^ 1
		s.qhead++
		ws := s.watches[np]
		steps += 1 + int64(len(ws)>>3)
		j := 0
		for i := 0; i < len(ws); i++ {
			w := ws[i]
			bv := vals[w.blocker]
			if bv > 0 {
				ws[j] = w
				j++
				continue
			}
			if w.c&binary != 0 {
				ws[j] = w
				j++
				if bv < 0 {
					confl = w.c &^ binary
					j += copy(ws[j:], ws[i+1:])
					break
				}
				s.enqueue(w.blocker, w.c&^binary)
				continue
			}
			steps++
			size := arena[w.c]
			ls := arena[w.c+hdr:][:size]
			// The other watch goes first.
			first := ls[0] ^ ls[1] ^ np
			fv := vals[first]
			if fv > 0 {
				ws[j] = watch{first, w.c}
				j++
				continue
			}
			found := false
			for k := 2; k < len(ls); k++ {
				if l := ls[k]; vals[l] >= 0 {
					ls[0], ls[1] = first, l
					ls[k] = np
					s.watches[l] = append(s.watches[l],
						watch{first, w.c})
					found = true
					break
				}
			}
			if found {
				continue
			}
			ws[j] = watch{first, w.c}
			j++
			if fv < 0 {
				confl = w.c
				j += copy(ws[j:], ws[i+1:])
				break
			}
			ls[0], ls[1] = first, np
			s.enqueue(first, w.c)
		}
		s.watches[np] = ws[:j]
	}
	s.Stats.Steps += steps
	return confl
}

// cancel undoes every level above lvl.
func (s *Solver) cancel(lvl int) {
	if len(s.limits) <= lvl {
		return
	}
	lim := s.limits[lvl]
	for i := len(s.trail) - 1; i >= lim; i-- {
		l := s.trail[i]
		v := int(l >> 1)
		s.vals[l] = 0
		s.vals[l^1] = 0
		s.reason[v] = 0
		s.phase[v] = l&1 == 0
		if !s.heap.has(v) {
			s.heap.push(v, s.act)
		}
	}
	s.trail = s.trail[:lim]
	s.limits = s.limits[:lvl]
	s.qhead = lim
}

func (s *Solver) bump(v int) {
	s.act[v] += s.actInc
	if s.act[v] > 1e100 {
		for i := range s.act {
			s.act[i] *= 1e-100
		}
		s.actInc *= 1e-100
	}
	if s.heap.has(v) {
		s.heap.up(int(s.heap.pos[v]), s.act)
	}
}

func (s *Solver) exhausted() bool {
	b := &s.Budget
	return b.Conflicts >= 0 && s.Stats.Conflicts >= b.Conflicts ||
		b.Steps >= 0 && s.Stats.Steps >= b.Steps
}

// Solve decides the clauses under the assumptions. After Sat, Value
// gives a model; after Unsat, Core gives the assumptions used.
func (s *Solver) Solve(assumps ...Lit) Status {
	s.cancel(0)
	s.model = false
	s.core = s.core[:0]
	if s.unsat {
		return Unsat
	}
	s.assumps = append(s.assumps[:0], assumps...)
	s.simplify()
	if s.unsat {
		return Unsat
	}
	s.bestLen = 0
	for {
		if s.exhausted() {
			s.cancel(0)
			return Unknown
		}
		if confl := s.propagate(); confl != 0 {
			s.Stats.Conflicts++
			if s.decisionLevel() == 0 {
				s.contradiction()
				return Unsat
			}
			s.conflict(confl)
			continue
		}
		if s.maintain() {
			if s.unsat {
				return Unsat
			}
			continue
		}
		switch l, st := s.next(); st {
		case Unsat:
			return Unsat
		case Sat:
			s.model = true
			return Sat
		default:
			s.limits = append(s.limits, len(s.trail))
			if l != noLit {
				s.enqueue(l, 0)
			}
		}
	}
}

const noLit = Lit(math.MaxUint32)

// next returns the literal of the next level: an open assumption (or
// noLit for one that already holds), else a decision. It reports Unsat
// when an assumption is false, with its core, and Sat when every
// variable has a value.
func (s *Solver) next() (Lit, Status) {
	for s.decisionLevel() < len(s.assumps) {
		l := s.assumps[s.decisionLevel()]
		switch s.vals[l] {
		case 0:
			return l, Unknown
		case -1:
			s.finalCore(l)
			return 0, Unsat
		}
		s.limits = append(s.limits, len(s.trail))
	}
	for {
		v, ok := s.heap.pop(s.act)
		if !ok {
			return 0, Sat
		}
		if s.vals[v*2] == 0 && s.decide[v] {
			s.Stats.Decisions++
			return MkLit(v, !s.phase[v]), Unknown
		}
	}
}

// Value returns the value of a literal in the model of the last Solve,
// which must have answered Sat with no clause added since. A variable
// the model leaves open is false for both literals.
func (s *Solver) Value(l Lit) bool { return s.vals[l] > 0 }

// Open reports whether the last model leaves the variable of l open.
func (s *Solver) Open(l Lit) bool { return s.vals[l] == 0 }

// Core returns the assumptions that the last Unsat answer used, in no
// particular but fixed order. It is empty when the clauses alone are
// contradictory, and valid until the next Solve.
func (s *Solver) Core() []Lit { return s.core }

// Fixed returns 1 when l is implied by the clauses at level 0, -1 when
// its negation is, and 0 when neither is known.
func (s *Solver) Fixed(l Lit) int {
	if s.vals[l] != 0 && s.level[l>>1] == 0 {
		return int(s.vals[l])
	}
	return 0
}
