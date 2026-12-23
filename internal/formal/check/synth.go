package check

import (
	"cmp"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// This file decides the findings of synthesis with proofs (#103). The
// structure of the hardware gives the finding; a proof can take it back,
// and a run that a simulation repeats can add to it. Without either it
// stays, with "not proved" and the reason. docs/synth-checks.md says
// what each covers.

// checkBudget bounds the work for each of these properties: a design has
// many more of them than assertions.
const checkBudget = 4_000_000

// checkTotal is the work for all of them together, in budgets of one
// assertion. The initial values have as much again, in a model of their
// own.
const checkTotal = 10

// place is where a finding is.
type place struct {
	path      string
	line, col int
}

func placeOf(d *diag.Diagnostic) place {
	return place{d.Path, d.Line, d.Col}
}

// answer is what is known of a property that decides a finding.
type answer struct {
	*prove.Property
	res *prove.Result
	at  []place // of each of Srcs
	// why it is not decided, "" if it is.
	why string
	// note is what a run showed.
	note string
	// found: a simulation showed the violation.
	found bool
	first diag.Diagnostic // with the first place
	reg   *diag.Related   // of a state machine: its register
}

// answers sorts the properties of res that decide findings out.
func (r *Running) answers(res *prove.Result) []*answer {
	var out []*answer
	for i := range res.Props {
		p := &res.Props[i]
		if p.Check != nil || p.Bus != "" && r.o.Checks {
			out = append(out, r.answer(res, p))
		}
	}
	return out
}

func (r *Running) answer(res *prove.Result, p *prove.Property) *answer {
	a := &answer{Property: p, res: res}
	for i := range p.Srcs {
		l, ok := prove.Place(r.o.D, p.Srcs[i:], r.texts)
		if !ok {
			l.Path, l.Line, l.Col = "", 0, 0
		}
		a.at = append(a.at, place{l.Path, l.Line, l.Col})
		if i == 0 && ok {
			a.first = diag.Diagnostic{Path: l.Path, Line: l.Line,
				Col: l.Col, EndLine: l.EndLine, EndCol: l.EndCol}
		}
	}
	if c := p.Check; c != nil && c.Code == diag.SynthDeadEndState &&
		len(p.Srcs) > 1 {
		l, ok := prove.Place(r.o.D, p.Srcs[len(p.Srcs)-1:], r.texts)
		if ok {
			a.reg = &diag.Related{Path: l.Path, Line: l.Line, Col: l.Col,
				EndLine: l.EndLine, EndCol: l.EndCol,
				Message: "the state register"}
		}
	}
	if p.Status == prove.Unknown {
		a.why = p.Reason
		if a.why == "" {
			a.why = "it was not looked at"
		}
		if p.Safe > 0 {
			a.why += "; it does not happen in the first " +
				strconv.Itoa(p.Safe) + " steps"
		}
	}
	return a
}

// put is the finding d at the first place of a.
func (a *answer) put(d diag.Diagnostic) diag.Diagnostic {
	d.Path, d.Line, d.Col = a.first.Path, a.first.Line, a.first.Col
	d.EndLine, d.EndCol = a.first.EndLine, a.first.EndCol
	if a.reg != nil {
		d = d.WithRelated(*a.reg)
	}
	return d
}

// run repeats the run of a property in the simulator.
func (r *Running) run(a *answer) (*prove.Witness, simrun.Outcome, error) {
	job := fmt.Sprintf("%x", sha256.Sum256([]byte("gohard-check 1\n"+
		proof.ModelHash(a.res.Bits.Graph)+"\n"+a.Name+"\n")))
	w, err := a.res.Witness(a.Property, job, r.texts)
	if err != nil {
		return nil, simrun.Outcome{}, err
	}
	out, err := a.res.Simulate(a.Property, w, r.o.Sim)
	if err != nil {
		return nil, simrun.Outcome{}, err
	}
	a.found = a.res.Stale(a.Property, w, out)
	return w, out, nil
}

// decided is the part of a report that decides findings of synthesis.
type decided struct {
	answers []*answer
	// open: a loop is not proved to be none, so the model has more runs
	// than the design, and a run of it means nothing.
	open bool
	none string // why there is no model at all
	// after says which reset a proof rests on, "" if on none.
	after string
}

func (d *decided) comma() string {
	if d.after == "" {
		return ""
	}
	return "," + d.after
}

// decide fills in what the properties say that decide findings.
func (r *Running) decide(res *prove.Result, out *Report) error {
	if !r.o.Checks {
		return nil
	}
	d := &out.decided
	d.answers, d.none = r.answers(res), res.None
	if res.Model != nil {
		d.after = after(res.Model, r.o.Config.Formal.Reset)
	}
	count := map[prove.Status]int{}
	for _, a := range d.answers {
		if a.Check != nil && a.Check.Code == diag.SynthCombLoop &&
			a.Status != prove.Proved {
			d.open = true
		}
		if a.Proof != nil {
			out.keep(r.o.Top, ProofDir, a.Name, ".proof", a.Proof)
		}
		if a.Status != prove.Unknown || a.Reason != "" {
			count[a.Status]++ // not an example nobody needs
		}
	}
	over := res.Over
	defer func() {
		if out.Checked = summary(count); over > 0 {
			out.Checked += "; the budget of all checks was used up before " +
				strconv.Itoa(over) + " of them (raise formal.step_budget)"
		}
	}()
	if err := r.simulate(d, out); err != nil || r.initial == nil {
		return err
	}
	more := &prove.Result{}
	if r.initial.Running != nil {
		more = r.initial.Result()
		over += more.Over
	}
	for _, a := range r.answers(more) {
		if a.Check.Code != diag.SynthInitialValue {
			continue
		}
		if a.Status == prove.Refuted {
			if err := more.Unknown(a.Property); err != nil {
				a.why = err.Error()
			} else if len(more.Model.Resets) == 0 {
				a.why = "no reset was found"
			} else if why := r.initial.Doubt[a.Name]; why != "" {
				a.why = why
			}
		}
		count[a.Status]++
		d.answers = append(d.answers, a)
	}
	for _, name := range slices.Sorted(maps.Keys(r.initial.Why)) {
		p := r.initial.Checks[name]
		p.Reason = r.initial.Why[name]
		count[p.Status]++
		d.answers = append(d.answers, r.answer(more, &p))
	}
	return nil
}

// simulate repeats what a simulation can show.
func (r *Running) simulate(d *decided, out *Report) error {
	for _, a := range d.answers {
		if d.open || a.Status != prove.Refuted &&
			a.Status != prove.Covered {
			continue
		}
		save := func(w *prove.Witness) string {
			return out.keep(r.o.Top, WitnessDir, a.Name, ".trace",
				trace.Encode(w.Trace))
		}
		cycle := a.Trace.Steps() - 1
		switch {
		case a.Bus != "":
			w, err := a.res.Witness(a.Property, strings.Repeat("0", 64),
				r.texts)
			if err != nil {
				return err
			}
			c, err := a.res.Confirm(a.Property, w, r.o.Sim, r.texts)
			if err != nil {
				return err
			}
			if a.found = c.OK; c.OK {
				a.note = "in " + a.res.Step(cycle) + " (trace " +
					save(w) + ")"
			} else {
				a.why = "a simulation does not show the run found: " +
					c.Why
			}
		case a.Check.Code == diag.SynthRangeCheck:
			w, ran, err := r.run(a)
			if err != nil {
				return err
			}
			a.why = "a simulation does not show the run found"
			in, _, _ := strings.Cut(a.Name, "$")
			in = " in " + w.Trace.Header.Testbench + "." +
				strings.ToLower(in)
			for _, x := range ran.Diagnostics {
				if byZero(&x) && problem(a.Check.Args) == "by zero" {
					a.found, a.why = true, ""
					a.note = "a simulation reports: " + x.Message +
						" (trace " + save(w) + ")"
					break
				}
				if x.Code != diag.SimRuntimeError {
					continue
				}
				if !r.fails(a, &x, in) || !a.res.Counts(a.Property, w,
					ran) {
					a.why = "a run violates it, but a simulation of it " +
						"stops before that with: " + x.Message
					break
				}
				a.found, a.why = true, ""
				a.note = "a simulation stops with: " + x.Message +
					" (trace " + save(w) + ")"
				break
			}
		case strings.HasSuffix(a.Name, prove.ExampleSuffix):
			w, _, err := r.run(a)
			if err != nil {
				return err
			}
			if a.found {
				a.note = "from " + a.res.Step(cycle-1) + " to " +
					a.res.Step(cycle) + " no signal in the list changes, " +
					"but the result of the hardware does (trace " +
					save(w) + ")"
			}
		}
	}
	return nil
}

// fails reports whether the runtime error x of the simulator is that of
// a, a check in the process in. Others in the same process may stop the
// same run first.
func (r *Running) fails(a *answer, x *diag.Diagnostic, in string) bool {
	port, ok := within(x.Message, in)
	if !ok || !strings.Contains(x.Message, problem(a.Check.Args)) {
		return false
	}
	// The finding is at the process, and the message starts with the
	// place. Of a value that goes through a port map the finding has it.
	path, line, col := x.Path, x.Line, x.Col
	var err, err2 error
	at := strings.SplitN(x.Message, ":", 4)
	if len(at) == 4 {
		path = at[0]
		line, err = strconv.Atoi(at[1])
		col, err2 = strconv.Atoi(at[2])
	}
	if err != nil || err2 != nil {
		return false
	}
	if port || len(at) < 4 {
		f, p := &a.first, [2]int{line, col}
		return path == f.Path &&
			slices.Compare(p[:], []int{f.Line, f.Col}) >= 0 &&
			slices.Compare(p[:], []int{f.EndLine, f.EndCol}) < 0
	}
	return r.statement(a.first.Path,
		a.first.Line, a.first.Col) == r.statement(path, line, col)
}

// statement returns the span of the innermost statement at a place of
// the source, or the place if it is in none.
func (r *Running) statement(path string, line, col int) cst.Range {
	for _, u := range r.o.Sim.Result.Units {
		if u.File == nil || u.File.Path != path {
			continue
		}
		off, ok := u.File.Lines.OffsetOf(line, col)
		if !ok {
			break
		}
		n := u.File.Parse.Tree().Covering(off, off+1)
		for ; !n.IsZero(); n = n.Parent() {
			if (cst.SeqStmt{}).Accepts(n.Kind()) ||
				(cst.ConcStmt{}).Accepts(n.Kind()) {
				return n.Span()
			}
		}
		return cst.Range{Start: off, End: off}
	}
	return cst.Range{Start: -line, End: -col}
}

// within reports whether the simulator says in message that a check
// failed in the process or, for the actual of a port, the instance in.
func within(message, in string) (port, ok bool) {
	_, rest, ok := strings.Cut(message, in)
	rest, _, _ = strings.Cut(rest, " at ")
	formal, port := strings.CutSuffix(rest, ".actual")
	port = port && strings.LastIndex(formal, ".") == 0
	return port, ok && (port || rest == "")
}

// byZero reports whether x is what the packages of ieee say of a vector
// that is divided by 0. It does not say in which process.
func byZero(x *diag.Diagnostic) bool {
	return x.Code == diag.SimAssertError &&
		strings.Contains(x.Message, "DIV, MOD, or REM by zero")
}

// problem is what the simulator says of a check of values that fails.
func problem(args []string) string {
	if len(args) > 0 && strings.HasPrefix(args[0], "a divisor") {
		return "by zero"
	}
	return "out of range"
}

// Synth returns the findings ds of synthesis with what the proofs say of
// them, and those that only a proof finds.
func (r *Report) Synth(ds []diag.Diagnostic) []diag.Diagnostic {
	d := &r.decided
	loops := 0
	for i := range ds {
		if ds[i].Code == diag.SynthCombLoop {
			loops++
		}
	}
	var out []diag.Diagnostic
	for _, x := range ds {
		if y, keep := d.finding(x, ds, loops); keep {
			out = append(out, y)
		}
	}
	out = append(out, d.buses()...)
	out = append(out, d.ranges()...)
	if !d.open {
		out = d.states(out)
	}
	return out
}

// about returns the answers with the code and place of x, and its
// arguments if args says so.
func (d *decided) about(x *diag.Diagnostic) []*answer {
	var out []*answer
	for _, a := range d.answers {
		if a.Check == nil || a.Check.Code != x.Code || a.Cover {
			continue
		}
		for i, p := range a.at {
			if p != placeOf(x) {
				continue
			}
			args := a.Check.Args
			if x.Code == diag.SynthSensitivityList {
				if i >= len(args) {
					continue
				}
				args = args[i : i+1]
			} else if i > 0 {
				break
			}
			if x.Code == diag.SynthCombLoop ||
				diag.New(x.Code, args...).Message == x.Message {
				out = append(out, a)
				break
			}
		}
	}
	return out
}

// finding returns a finding of the structure with what is known of it;
// keep is false if it is none after all.
func (d *decided) finding(x diag.Diagnostic, ds []diag.Diagnostic,
	loops int,
) (_ diag.Diagnostic, keep bool) {
	switch x.Code {
	case diag.SynthCombLoop, diag.SynthSensitivityList,
		diag.SynthTruncation, diag.SynthInitialValue:
	default:
		return x, true
	}
	as := d.about(&x)
	why := ""
	proved := len(as) > 0
	var refuted *answer
	for _, a := range as {
		proved = proved && a.Status == prove.Proved
		if a.Status == prove.Refuted && a.why == "" && refuted == nil {
			refuted = a
		}
		if a.why != "" {
			why = a.why
		}
	}
	if len(as) == 0 {
		why = cmp.Or(d.none, "it has no property")
	}
	if x.Code == diag.SynthCombLoop && proved {
		// The loops of the structure and those of the proof are found
		// apart: only if none is missing do they speak of the same.
		same, all := 0, 0
		for i := range ds {
			if ds[i].Code == x.Code && placeOf(&ds[i]) == placeOf(&x) {
				same++
			}
		}
		for _, a := range d.answers {
			if a.Check != nil && a.Check.Code == x.Code {
				all++
			}
		}
		if same != len(as) || all != loops {
			proved, why = false, "it is not told from another loop"
		}
	}
	switch {
	case proved && x.Code == diag.SynthCombLoop:
		x.Severity = diag.Hint
		x.Message += "; it is proved that it never closes" + d.after
	case proved:
		return x, false
	case refuted == nil:
		x.Message += "; not proved: " + why
	case d.open && x.Code != diag.SynthCombLoop:
		x.Message += "; not proved: there is a combinational loop"
	case x.Code == diag.SynthTruncation:
		x.Message += "; a number that does not fit can get there"
	case x.Code == diag.SynthInitialValue:
		x.Severity = diag.Warning
		x.Message += "; an output depends on it in " +
			refuted.res.Step(refuted.Trace.Steps()-1)
	case x.Code == diag.SynthSensitivityList:
		note := "its value can matter, but no run " +
			"was found that shows an old result in a simulation"
		for _, a := range d.answers {
			if a.found && a.Name == refuted.Name+prove.ExampleSuffix {
				note = a.note
				break
			}
		}
		x.Message += "; " + note
	}
	return x, true
}

// buses returns the findings about nets with drivers that can be
// enabled at once.
func (d *decided) buses() []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, a := range d.answers {
		if a.Bus == "" || a.Status == prove.Proved {
			continue
		}
		x := a.put(diag.New(diag.SynthMultiDriver, a.Bus))
		switch {
		case a.found:
			x.Message += " " + a.note
		case d.open:
			continue // the loop comes first
		default:
			x.Severity = diag.Warning
			x.Message += " if two are enabled at once; not proved: " + a.why
		}
		out = append(out, x)
	}
	return out
}

// ranges returns the runtime checks of VHDL that can fail.
func (d *decided) ranges() []diag.Diagnostic {
	var out []diag.Diagnostic
	seen := map[string]int{}
	for _, a := range d.answers {
		if a.Check == nil || a.Check.Code != diag.SynthRangeCheck ||
			a.Status == prove.Proved || d.open {
			continue
		}
		x := a.put(diag.New(a.Check.Code, a.Check.Args...))
		if a.found {
			x.Message += ": " + a.note
		} else {
			x.Severity = diag.Hint
			x.Message += "; not proved: " + a.why
		}
		// One for each place, and one that was seen before others.
		k := fmt.Sprint(placeOf(&x), a.Check.Args)
		if i, ok := seen[k]; !ok {
			seen[k] = len(out)
			out = append(out, x)
		} else if x.Severity == diag.Error && out[i].Severity != diag.Error {
			out[i] = x
		}
	}
	return out
}

// A machine is a state machine of one instance.
type machine struct {
	reg, start string
	states     []string
	is         map[string]*answer
	next       map[string][]string // where no proof says that it cannot
	edges      bool
}

// machines returns the state machines by the place and name of their
// registers. whole is false if some property fits none.
func (d *decided) machines() (out map[string][]*machine, order []string,
	whole bool,
) {
	out, whole = map[string][]*machine{}, true
	by := map[string]*machine{}
	for _, a := range d.answers {
		if a.Check == nil || a.Check.Code != diag.SynthDeadEndState ||
			len(a.Check.Args) != 2 || len(a.at) == 0 {
			continue
		}
		reg, g := a.Check.Args[0], a.Check.Group
		scope, ok := strings.CutSuffix(a.Name, reg+"$"+
			strings.Join(g, "$"))
		if !ok {
			whole = false
			continue
		}
		key := fmt.Sprint(a.at[len(a.at)-1], reg)
		m := by[scope+"\t"+key]
		if m == nil {
			m = &machine{reg: reg, start: a.Check.Args[1],
				is: map[string]*answer{}, next: map[string][]string{}}
			by[scope+"\t"+key] = m
			if out[key] == nil {
				order = append(order, key)
			}
			out[key] = append(out[key], m)
		}
		switch {
		case g[0] == "state":
			m.states = append(m.states, g[1])
			m.is[g[1]] = a
		case len(g) == 3:
			m.edges = true
			if a.Status != prove.Unreachable {
				m.next[g[1]] = append(m.next[g[1]], g[2])
			}
		}
	}
	return out, order, whole
}

// reach returns the states from which to can be entered.
func (m *machine) reach(to string) map[string]bool {
	in := map[string]bool{to: true}
	for more := true; more; {
		more = false
		for _, s := range m.states {
			if !in[s] && slices.ContainsFunc(m.next[s],
				func(n string) bool { return in[n] }) {
				in[s], more = true, true
			}
		}
	}
	return in
}

// trapped returns the states that the machine enters and that have no
// way back to its first state, although others that it enters have one.
func (m *machine) trapped() []string {
	if m.start == "" || !m.edges {
		return nil
	}
	back := m.reach(m.start)
	var out []string
	returns := false
	for _, s := range m.states {
		if m.is[s] == nil || m.is[s].Status != prove.Covered {
			continue
		}
		if !back[s] {
			out = append(out, s)
		} else if s != m.start {
			returns = true
		}
	}
	if !returns {
		return nil
	}
	return out
}

// states adds what the proofs say of state machines to out.
func (d *decided) states(out []diag.Diagnostic) []diag.Diagnostic {
	all, order, whole := d.machines()
	add := func(a *answer, x diag.Diagnostic, base string) {
		x = a.put(x)
		for i := range out {
			// The structure shows it already.
			if out[i].Code == x.Code && placeOf(&out[i]) == placeOf(&x) &&
				out[i].Message == base {
				out[i].Message = x.Message
				return
			}
		}
		out = append(out, x)
	}
	// doubt says why what the structure shows of the state s is not
	// proved.
	doubt := func(code diag.Code, ms []*machine, s string) {
		x := ms[0].is[s].put(diag.New(code, s, ms[0].reg))
		why := ""
		for _, m := range ms {
			switch a := m.is[s]; {
			case a == nil || why != "":
			case a.why != "":
				why = a.why
			case code == diag.SynthDeadEndState:
			case a.Status == prove.Covered && d.after == "":
				why = "no reset was found, so a run may start in it"
			case a.Status == prove.Covered:
				why = "a run is in it" + d.after
			}
		}
		if why != "" {
			x.Message += "; not proved: " + why
		} else {
			x.Message += "; it is proved" + d.comma()
		}
		for i := range out {
			if out[i].Code == code && placeOf(&out[i]) == placeOf(&x) &&
				strings.HasPrefix(x.Message, out[i].Message+"; ") {
				out[i].Message = x.Message
			}
		}
	}
	for _, k := range order {
		ms := all[k]
		m := ms[0]
		for _, s := range m.states {
			never := true
			for _, x := range ms {
				a := x.is[s]
				never = never && a != nil && a.Status == prove.Unreachable
			}
			if !never {
				continue
			}
			end := m.is[s].put(diag.New(diag.SynthDeadEndState, s, m.reg))
			out = slices.DeleteFunc(out, func(x diag.Diagnostic) bool {
				return x.Code == end.Code && placeOf(&x) == placeOf(&end) &&
					x.Message == end.Message
			})
			x := diag.New(diag.SynthUnreachableState, s, m.reg)
			base := x.Message
			x.Message += "; it is proved" + d.comma()
			add(m.is[s], x, base)
		}
		for _, s := range m.states {
			doubt(diag.SynthUnreachableState, ms, s)
			doubt(diag.SynthDeadEndState, ms, s)
		}
		if !whole {
			continue
		}
		for _, m := range ms {
			trap := m.trapped()
			if len(trap) == 0 {
				continue
			}
			for _, s := range trap {
				if len(m.next[s]) > 0 {
					continue
				}
				x := diag.New(diag.SynthDeadEndState, s, m.reg)
				base := x.Message
				x.Message += "; it is proved" + d.comma()
				add(m.is[s], x, base)
			}
			trap = slices.DeleteFunc(trap, func(s string) bool {
				return len(m.next[s]) == 0
			})
			if len(trap) == 0 {
				continue
			}
			x := diag.New(diag.SynthDeadEndState, trap[0], m.reg)
			x.Message = "once " + m.reg + " is " +
				strings.Join(trap, " or ") + ", it never gets back to " +
				m.start + "; it is proved" + d.comma()
			add(m.is[trap[0]], x, x.Message)
		}
	}
	// Machines of several instances say the same once.
	slices.SortStableFunc(out, func(a, b diag.Diagnostic) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line), cmp.Compare(a.Col, b.Col),
			cmp.Compare(a.Code, b.Code), cmp.Compare(a.Message, b.Message))
	})
	return slices.CompactFunc(out, func(a, b diag.Diagnostic) bool {
		return a.Code == b.Code && placeOf(&a) == placeOf(&b) &&
			a.Message == b.Message
	})
}
