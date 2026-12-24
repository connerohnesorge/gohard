package psl

import (
	"slices"
	"strconv"

	"github.com/connerohnesorge/gohard/v3/internal/cst"
	"github.com/connerohnesorge/gohard/v3/internal/elab"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// A Directive is a PSL directive for a model checker (#85): what the
// runner of this package does at each tick, as an automaton.
type Directive struct {
	Kind     DirectiveKind
	Label    string
	Message  string // of an assert that failed, or a cover
	Severity trace.Severity
	// Clock is the clock expression, and Bools are the booleans that the
	// monitor reads at each tick.
	Clock *sema.Expr
	Bools []*sema.Expr
	// Builtins are the built-in calls in Bools, inner calls first.
	Builtins []Builtin
	Monitor  *Monitor
	// Antecedent, for an assert that is an implication, is the cover of
	// its left side, without what may abort it; else nil. If nothing hits
	// it the assert never has anything to check.
	Antecedent *Monitor
}

// DirectiveKind is the keyword of a directive.
type DirectiveKind uint8

// The directives.
const (
	Assert DirectiveKind = iota
	Assume
	Restrict
	Cover
)

// A Builtin is a call of prev, stable, rose, fell, onehot, onehot0 or
// isunknown in the booleans of a directive.
type Builtin struct {
	Call *sema.Expr
	Name string
	Arg  *sema.Expr
	// Depth is the number of earlier samples of Arg that it reads.
	Depth int
}

// A Monitor is an automaton with several active states at a time. The
// states are the open obligations of the runner, or the running matches
// of a cover. At a tick every active state reads the booleans it needs
// and names the states that are active at the next tick; the directive
// fails (a cover: is hit) at a tick where some active state says so. The
// first failure is the runner's; after it the runner may drop an
// obligation that a monitor keeps.
type Monitor struct {
	States []MonitorState
	// First: what it says is about the first tick and what follows, and
	// not about every tick, as always and never do.
	First bool
	// Liveness says why the infinite runs that violate the directive
	// are not those on which a Strong state has a Strong successor for
	// ever; "" if they are. Such a run never fails at a tick.
	Liveness string
}

// MonitorState is a state of a Monitor.
type MonitorState struct {
	Init bool
	// Strong: something must still happen. The runner fails if the run
	// ends while the state is active.
	Strong bool
	Next   *Branch
}

// Branch is a decision on a boolean of the letter, or, where Bool is
// -1, the outcome.
type Branch struct {
	Bool    int
	Yes, No *Branch
	// Fail is set where the directive fails or the cover is hit. To are
	// the next states.
	Fail bool
	To   []int
}

// UnsupportedError is why a directive has no Monitor.
type UnsupportedError struct{ What string }

func (u *UnsupportedError) Error() string { return u.What }

// The bounds of a monitor.
const (
	maxMonitor  = 1 << 11 // states
	maxBranches = 1 << 17
)

// Compile returns the directive of the process p, which must be one
// (IsDirective).
func Compile(d *elab.Design, p *elab.Proc) (*Directive, error) {
	n := p.Stmt.Node
	out := &Directive{}
	switch n.Kind() {
	case cst.KindPSLAssert:
	case cst.KindPSLCover:
		out.Kind = Cover
	case cst.KindPSLAssume, cst.KindPSLAssumeGuarantee:
		out.Kind = Assume
	case cst.KindPSLRestrict, cst.KindPSLRestrictGuarantee:
		out.Kind = Restrict
	default:
		return nil, &UnsupportedError{"a fairness directive"}
	}
	x := compileFor(d, p, true)
	switch {
	case x.err != nil:
		return nil, x.err
	case x.formal != "":
		return nil, &UnsupportedError{x.formal}
	case x.unsup != "":
		return nil, &UnsupportedError{x.unsup}
	}
	out.Label, out.Severity = x.label, x.severity
	out.Message = (&runner{dir: x}).message()
	out.Clock, out.Bools = x.clockExpr, x.bools
	for _, b := range x.builtins {
		out.Builtins = append(out.Builtins, Builtin{
			Call: b.call, Name: sema.PSLBuiltin(b.call), Arg: b.arg,
			Depth: b.depth,
		})
	}
	var err error
	out.Monitor, err = x.monitor(out.Kind == Restrict)
	if err == nil && out.Kind == Assert && x.ante != nil {
		// Without it only a warning is missing.
		out.Antecedent, _ = x.antecedentMonitor()
	}
	return out, err
}

func (d *directive) antecedentMonitor() (*Monitor, error) {
	b := &monitors{index: map[string]int{}, bools: len(d.bools)}
	if d.anteAll {
		b.add(neverP(d.ante, nil))
	} else {
		b.add(suffixP([]*sere{d.ante}, true, pF))
	}
	return b.build(true)
}

func (d *directive) monitor(restrict bool) (*Monitor, error) {
	b := &monitors{index: map[string]int{}, bools: len(d.bools)}
	if d.kind == dCover {
		b.add(&prop{k: pNever, seq: d.seq, key: "N" + d.seq.key})
	} else {
		p := d.prop
		if restrict && p.k == pSere {
			p = restrictP(p.ss)
		}
		for _, o := range open(conjuncts(p)) {
			if o.k != pTrue {
				b.add(o)
			}
		}
	}
	return b.build(d.kind == dCover)
}

// build makes the automaton of the obligations at the first tick.
func (b *monitors) build(cover bool) (*Monitor, error) {
	for i, o := range b.obls {
		b.out.States[i].Init = true
		b.out.First = b.out.First || o.k != pAlways && o.k != pNever
	}
	// expand appends to obls, so the length is read anew each time.
	done := 0
	for done < len(b.obls) {
		if err := b.expand(done); err != nil {
			return nil, err
		}
		done++
	}
	if !cover {
		b.out.Liveness = b.liveness()
	}
	return &b.out, nil
}

// monitors builds a Monitor.
type monitors struct {
	out   Monitor
	obls  []*prop // by state
	index map[string]int
	bools int
	size  int
}

func (b *monitors) add(o *prop) int {
	i, ok := b.index[o.key]
	if !ok {
		i = len(b.obls)
		b.index[o.key] = i
		b.obls = append(b.obls, o)
		b.out.States = append(b.out.States,
			MonitorState{Strong: pending(o)})
	}
	return i
}

// open splits the obligations that several running sequences share into
// one for each: they are the conjunction of those, and their sets would
// be the states of a deterministic automaton. An abort of a conjunction
// is split for the same reason.
func open(os []*prop) []*prop {
	var out []*prop
	for _, o := range os {
		switch {
		case o.k == pSuffix && len(o.ss) > 1:
			for _, s := range o.ss {
				out = append(out, suffixP([]*sere{s}, o.overlap, o.r))
			}
		case o.k == pNever && len(o.ss) > 0:
			out = append(out, neverP(o.seq, nil))
			for _, s := range o.ss {
				out = append(out, suffixP([]*sere{s}, true, pF))
			}
		case o.k == pAbort:
			for _, x := range open(conjuncts(o.l)) {
				if x = abortP(x, o.b); x.k != pTrue {
					out = append(out, x)
				}
			}
		default:
			out = append(out, o)
		}
	}
	return out
}

func (b *monitors) expand(i int) error {
	st := &stepper{known: make([]bool, b.bools)}
	letter := make([]bool, b.bools)
	n, err := b.branch(st, b.obls[i], letter)
	b.out.States[i].Next = n
	return err
}

// branch works out the progress of o for every value of the booleans it
// reads.
func (b *monitors) branch(st *stepper, o *prop, a []bool) (*Branch,
	error,
) {
	if b.size++; b.size > maxBranches || len(b.obls) > maxMonitor {
		return nil, &UnsupportedError{"a PSL directive whose automaton has " +
			"more than " + strconv.Itoa(maxMonitor) + " states"}
	}
	st.miss = -1
	var next []*prop
	fail := false
	switch {
	case o.k == pSuffix && o.r.k == pFalse:
		// Unlike prog, go on after a hit: a cover has more of them.
		hit, ss := st.advance(o.ss, a)
		fail, next = hit, []*prop{suffixP(ss, o.overlap, o.r)}
	case o.k == pNever:
		hit, ss := st.advance([]*sere{o.seq}, a)
		fail, next = hit, []*prop{neverP(o.seq, ss)}
	case o.k == pRestrict:
		hit, ss := st.advance(o.ss, a)
		if fail = len(ss) == 0 && !hit; len(ss) > 0 {
			next = []*prop{restrictP(ss)}
		}
	default:
		next = st.progress(o, a)
	}
	if i := st.miss; i >= 0 {
		st.known[i] = true
		defer func() { st.known[i], a[i] = false, false }()
		out := &Branch{Bool: i}
		var err error
		a[i] = true
		if out.Yes, err = b.branch(st, o, a); err != nil {
			return nil, err
		}
		a[i] = false
		out.No, err = b.branch(st, o, a)
		return out, err
	}
	out := &Branch{Bool: -1, Fail: fail}
	for _, x := range open(next) {
		switch x.k {
		case pFalse:
			out.Fail = true
		case pTrue:
		default:
			out.To = append(out.To, b.add(x))
		}
	}
	slices.Sort(out.To)
	out.To = slices.Compact(out.To)
	return out, nil
}

// liveness is Monitor.Liveness: every obligation has to be of a form
// that is violated exactly if it, and what it leaves, stays open and
// Strong for ever.
func (b *monitors) liveness() string {
	for _, o := range b.obls {
		if hasStrong(o) && !opens(o) && !plain(o) {
			return "a strong operator inside " + operator(o)
		}
	}
	return ""
}

// opens reports whether what o contains becomes obligations of their
// own before it matters.
func opens(o *prop) bool {
	switch o.k {
	case pAlways, pSuffix, pNever, pNext, pNextEvent:
		return true
	case pAbort:
		return opens(o.l)
	}
	return false
}

// plain reports whether o is violated on an infinite run exactly if it
// fails at a tick or stays open for ever.
func plain(o *prop) bool {
	switch o.k {
	case pEventually:
		return now(o.l)
	case pUntil, pBefore:
		return o.strong && now(o.l) && now(o.r)
	case pSere:
		return o.strong
	case pAbort:
		return plain(o.l)
	case pOr:
		return !slices.ContainsFunc(o.args,
			func(x *prop) bool { return !now(x) && !plain(x) })
	}
	return false
}

// now reports whether o is decided by one letter.
func now(o *prop) bool {
	switch o.k {
	case pTrue, pFalse, pBool:
		return true
	case pNot:
		return now(o.l)
	case pAnd, pOr:
		return !slices.ContainsFunc(o.args,
			func(x *prop) bool { return !now(x) })
	}
	return false
}

func hasStrong(o *prop) bool {
	if o == nil {
		return false
	}
	return o.strong || hasStrong(o.l) || hasStrong(o.r) ||
		slices.ContainsFunc(o.args, hasStrong)
}

func operator(o *prop) string {
	names := map[pKind]string{
		pNot: "not", pAnd: "and", pOr: "or", pEventually: "eventually!",
		pUntil: "until", pBefore: "before", pAbort: "abort",
	}
	return names[o.k]
}

// restrictP is the obligation of a restrict directive: the run so far
// is the beginning of a match of its sequence, or has a match with
// nothing left to match (IEEE 1850 7.1.4).
func restrictP(ss []*sere) *prop {
	if len(ss) == 0 {
		return pF
	}
	return &prop{k: pRestrict, ss: ss, key: "R" + stateKey(ss)}
}
