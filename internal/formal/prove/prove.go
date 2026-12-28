// Package prove decides the properties of an RTL design (#85): it
// builds the model (package model), runs the engines (package mc) and
// says what the answer means for each assertion and cover.
//
//	r, err := prove.Run(d, prove.Options{})
//	for _, p := range r.Props { ... p.Status ... }
//
// A Proved or Unreachable status has a certificate that package proof
// has accepted. It is only given if nothing speaks against it: the
// assumptions can hold together, registers that clock each other come to
// rest, and no part of the property is missing. A Refuted or Covered one
// has a run of the model; Confirm repeats it in the simulator (#96).
package prove

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v3/internal/formal/mc"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/proof"
	"github.com/connerohnesorge/gohard/v3/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// Status is what is known about a property.
type Status uint8

// The statuses. Proved and Refuted are of assertions, Unreachable and
// Covered of cover directives.
const (
	Unknown Status = iota
	Proved
	Refuted
	Unreachable
	Covered
)

func (s Status) String() string {
	return [...]string{"unknown", "proved", "refuted", "unreachable",
		"covered"}[s]
}

// Options configures Run.
type Options struct {
	Model model.Options
	// Depth bounds the steps that are searched, 0 is no bound. Budget
	// is the number of steps of work for each property and engine, 0
	// for mc.DefaultBudget.
	Depth  int
	Budget int64
	// Capped: Budget is less than the user allows.
	Capped bool
	// Jobs works on several properties at once, at most Limit.
	Jobs  env.Jobs
	Limit int
	// Stop ends the work, for good, once it returns true. What is not
	// decided by then stays Unknown.
	Stop func() bool
	// Known returns an earlier certificate of a property, nil if there
	// is none. It is checked and not trusted.
	Known func(name string) []byte
	// Only, if set, selects the properties to decide. The others are
	// Unknown without a Reason.
	Only func(p *Property) bool
	// Checks decides the findings of synthesis too (#103): the design is
	// of synth.Options.Checks and may have combinational loops.
	// CheckBudget is the budget of each, and CheckTotal of all of them
	// but the loops: a design may have thousands. 0 is no bound.
	Checks      bool
	CheckBudget int64
	CheckTotal  int64
	// extend may add to the model.
	extend func(*model.Model) error
}

// raise ends the reason of an Unknown that more work may decide.
func (o *Options) raise() string {
	if o.Capped {
		return " (gohard check --formal looks longer than the editor)"
	}
	return " (raise formal.step_budget)"
}

// Result is about a whole design.
type Result struct {
	Props []Property
	Model *model.Model // nil if there is none
	Bits  *ts.BitModel
	// Over counts the properties that were not looked at since
	// Options.CheckTotal was used up.
	Over int
	// None is why there is no model, "" if there is one.
	None string
}

// Property is the result for one property.
type Property struct {
	Name  string // the path in the design, without the top
	Cover bool
	Bus   string // see model.Prop
	// Assumed: it is an assumption of an instance.
	Assumed bool
	PSL     bool
	// First: see rtl.AttrFirst.
	First   bool
	Srcs    []rtl.Span
	Message string
	Status  Status
	// Reason says why the status is Unknown.
	Reason string
	// Missing: the source has it but the design does not.
	Missing bool
	// Safe is the number of first steps in which it is known not to
	// happen, for Unknown.
	Safe int
	// Trace is the run that ends with the violation or hit. Loop is
	// the step to which a violation without an end goes back, else -1.
	Trace *aig.Trace
	Loop  int
	// Edge: see model.Prop.
	Edge bool
	// Unknown: Trace may need the values that it gives to bits that are
	// unknown in the design.
	Unknown bool
	// Check is set for a property that is not of the source.
	Check *Check
	// Proof is the encoded certificate, and Live the one about runs
	// without an end, if the property has such violations.
	Proof, Live []byte
}

// LiveSuffix ends the name of a certificate about runs without an end.
const LiveSuffix = ".live"

// Run decides every property of the top of d. The error is about the
// design as a whole; one that is only beyond the model makes every
// property Unknown.
func Run(d *rtl.Design, o Options) (*Result, error) {
	r, err := Start(d, o)
	if err != nil {
		return nil, err
	}
	if o.Jobs == nil {
		o.Jobs = env.Sequential{}
	}
	errs := make([]error, r.Len())
	o.Jobs.Run(o.Limit, r.Len(), func(i int) { errs[i] = r.Decide(i) })
	return r.Result(), errors.Join(errs...)
}

// Running is a run that decides one property after the other.
type Running struct {
	c       *checker // nil if there is no model
	out     *Result
	flat    *rtl.Design
	settles int // see model.Prop, -1
	// doubt and unsettled say why no result means anything, and ends
	// why no proof does.
	doubt, unsettled, ends string
	// strict has the runs that c leaves out (model.Options.Still), nil
	// if there are none that matter.
	strict *Running
}

// Start builds the model and checks what every property rests on.
//
// The model leaves out that a reset changes at the very moment of a
// clock edge, as a run in which it does shows nobody what is wrong with
// the design. But what is proved has to hold in such runs too.
func Start(d *rtl.Design, o Options) (*Running, error) {
	o.Model.Still = true
	if stop := o.Stop; stop != nil {
		var stopped atomic.Bool // for good
		o.Stop = func() bool {
			if !stopped.Load() && stop() {
				stopped.Store(true)
			}
			return stopped.Load()
		}
	}
	r, err := start(d, o)
	if err == nil && r.c != nil && len(r.c.m.Still)+len(r.c.m.Begin) > 0 {
		o.Model.Still, o.Known, o.CheckTotal = false, nil, 0
		r.strict, err = start(d, o)
	}
	return r, err
}

func start(d *rtl.Design, o Options) (*Running, error) {
	flat, err := rtl.Flatten(d, d.Top, flatLimit)
	if err != nil {
		return nil, err
	}
	r, whole := &Running{out: &Result{}, flat: flat, settles: -1}, d
	if o.Checks {
		if d, err = cut(flat, d.Module(d.Top)); err != nil {
			r.out.all(flat, err)
			return r, nil
		}
		if d == flat {
			d = whole
		} else {
			d.Top = d.Modules[0].Name
		}
		o.Model.Watch = append(slices.Clip(o.Model.Watch),
			watched(flat.Modules[0])...)
		o.extend = examples
	}
	m, err := model.Build(d, d.Top, o.Model)
	if err == nil && o.extend != nil {
		err = o.extend(m)
	}
	if err == nil {
		r.out.Model = m
		r.out.Bits, err = m.Blast(aig.MaxNodes)
	}
	if err != nil {
		r.out.all(flat, err)
		return r, nil
	}
	r.c = &checker{o: o, m: m, g: r.out.Bits.Graph, bits: r.out.Bits,
		spent: make([]atomic.Int64, len(m.PropInfo))}
	r.out.Props = make([]Property, len(m.PropInfo))
	for i, p := range m.PropInfo {
		r.out.Props[i] = r.c.describe(i)
		if p.Settles {
			r.settles = i
		}
	}
	// Nothing else means anything unless these two are right.
	if len(m.PropInfo) > 0 {
		if r.doubt, err = r.c.alive(); err != nil {
			return nil, err
		}
	}
	if m.Assumes > 0 && r.doubt == "" && len(m.PropInfo) > 0 {
		v, err := r.c.endless()
		if err != nil {
			return nil, err
		}
		switch {
		case v == mc.Holds:
			r.ends = "the assumptions contradict each other some time " +
				"after the reset, so every run comes to an end and a " +
				"proof would mean nothing"
		case v == mc.Unknown && o.Stop != nil && o.Stop():
			r.ends = "the check of the assumptions was stopped"
		case v == mc.Unknown:
			r.ends = "no run was found that goes on for ever under the " +
				"assumptions; if all come to an end, a proof means " +
				"nothing" + o.raise()
		}
	}
	if r.settles >= 0 && r.doubt == "" {
		x, err := r.c.check(r.settles)
		if err != nil {
			return nil, err
		}
		if x.Verdict != mc.Holds {
			r.unsettled = "registers that clock or reset each other in " +
				"a loop may not come to rest"
			if x.Verdict == mc.Unknown {
				r.unsettled += o.raise()
			}
		}
	}
	return r, nil
}

// Len is the number of steps of the run.
func (r *Running) Len() int {
	if r.c == nil {
		return 0
	}
	return len(r.out.Props)
}

// Nodes is the size of the graph that every step reads.
func (r *Running) Nodes() int {
	if r.c == nil {
		return 0
	}
	return r.c.g.NumNodes()
}

// Decide does step i. Different steps may be done at once.
func (r *Running) Decide(i int) error {
	p := &r.out.Props[i]
	if r.c.o.Only != nil && !r.c.o.Only(p) {
		return nil
	}
	switch {
	case i == r.settles:
		return nil
	case r.doubt != "":
		p.Reason = r.doubt
		return nil
	case r.over(i):
		return nil // see Result
	}
	err := r.c.decide(i, p)
	if r.unsettled != "" && p.Status != Unknown {
		*p = r.c.describe(i)
		p.Reason = r.unsettled
	}
	if p.Status != Proved && p.Status != Unreachable {
		return err
	}
	if r.ends != "" {
		*p = r.c.describe(i)
		p.Reason = r.ends
	}
	if r.strict == nil || err != nil {
		return err
	}
	x := r.strict
	if x.c != nil {
		err = x.Decide(i)
	}
	if x.c == nil || x.out.Props[i].Status != p.Status {
		*p = r.c.describe(i)
		p.Reason = "it is proved only for runs in which " + leftOut(r.c.m)
		if x.c == nil {
			p.Reason += "; the others are too much for a proof"
		} else if q := &x.out.Props[i]; q.Status == Unknown &&
			q.Reason != "" {
			p.Reason += "; of the others it is not known: " + q.Reason
		}
	}
	return err
}

// leftOut says which runs m does not have because of Options.Still.
func leftOut(m *model.Model) string {
	var out []string
	if len(m.Still) > 0 {
		out = append(out, strings.Join(m.Still, " and ")+" does not "+
			"change at the very moment of a clock edge")
	}
	if len(m.Begin) > 0 {
		out = append(out, "the declared value of a signal that is no "+
			"register does not change "+strings.Join(m.Begin, " or ")+
			" at time 0")
	}
	return strings.Join(out, " and ")
}

// limited reports whether property i counts for Options.CheckTotal.
func (c *checker) limited(i int) bool {
	code, ok := c.m.PropInfo[i].Meta.Attr(rtl.AttrCheck)
	return ok && code != loopCheck && c.o.CheckTotal > 0
}

// over reports whether the properties before i used up what all may
// take. Only those that are done count, so while others still run it may
// say no too often. Of the properties before the first that has to be
// left out none is ever left out: so once all are done it is exact, in
// whatever order they were.
func (r *Running) over(i int) bool {
	if !r.c.limited(i) {
		return false
	}
	left := r.c.o.CheckTotal
	for j := range i {
		if r.c.limited(j) {
			left -= r.c.spent[j].Load()
			if r.strict != nil && r.strict.c != nil {
				left -= r.strict.c.spent[j].Load()
			}
		}
	}
	return left < 0
}

// Result returns the result once every step is done.
func (r *Running) Result() *Result {
	out := *r.out
	out.Props = slices.Clone(out.Props)
	for i := range r.Len() {
		if r.doubt != "" || !r.over(i) {
			continue
		}
		p := &out.Props[i]
		*p = r.c.describe(i)
		if !strings.HasSuffix(p.Name, ExampleSuffix) {
			p.Reason = "the budget of all checks was used up" +
				r.c.o.raise()
			out.Over++
		}
	}
	if r.settles >= 0 {
		out.Props = slices.Delete(out.Props, r.settles, r.settles+1)
	}
	out.missing(r.flat)
	return &out
}

// flatLimit bounds the objects of the flat design.
const flatLimit = 1 << 22

// all makes every property of the flat design Unknown.
func (r *Result) all(flat *rtl.Design, err error) {
	reason := err.Error()
	if errors.Is(err, ts.ErrLimit) {
		reason = "the design is too large for a proof"
	}
	r.None = reason
	for i := range flat.Modules[0].Cells {
		c := &flat.Modules[0].Cells[i]
		if c.Kind == rtl.Assert || c.Kind == rtl.Cover {
			p := of(c.Name, c.Kind, c.Srcs, c.Meta)
			p.Reason = reason
			r.Props = append(r.Props, p)
		}
	}
}

// missing adds what the source has and the design has not.
func (r *Result) missing(flat *rtl.Design) {
	for _, n := range flat.Modules[0].Notes {
		if n.Kind != rtl.NoteUnchecked {
			continue
		}
		p := of(n.Subject, rtl.Assert, n.Srcs, n.Meta)
		p.Reason, _ = n.Attr(rtl.AttrSafety)
		p.Missing = true
		r.Props = append(r.Props, p)
	}
}

func of(name string, k rtl.Kind, srcs []rtl.Span, m rtl.Meta) Property {
	p := Property{Name: Name(name), Cover: k == rtl.Cover, Srcs: srcs,
		Loop: -1}
	p.Message, _ = m.Attr(rtl.AttrMessage)
	_, p.PSL = m.Attr(rtl.AttrPSL)
	_, p.First = m.Attr(rtl.AttrFirst)
	p.Check = checkOf(name, m)
	return p
}

// Name returns the name of a property without what synthesis adds to
// the path in the source.
func Name(cell string) string {
	for _, s := range []string{"$assert", "$assume", "$cover",
		"$restrict"} {
		if i := strings.LastIndex(cell, s); i > 0 {
			return cell[:i] + cell[i+len(s):]
		}
	}
	return cell
}

type checker struct {
	o Options
	m *model.Model
	g *aig.Graph
	// bits relates g to m, and spent is the work of each property: see
	// Running.over.
	bits  *ts.BitModel
	spent []atomic.Int64
}

func (c *checker) describe(i int) Property {
	x := c.m.PropInfo[i]
	p := of(x.Name, x.Kind, x.Srcs, x.Meta)
	p.Assumed, p.Edge, p.Bus = x.Assumed, x.Edge, x.Bus
	if p.Bus != "" {
		p.Message = "two drivers of " + p.Bus + " differ"
	}
	return p
}

func (c *checker) options() mc.Options {
	return mc.Options{Depth: c.o.Depth, Budget: c.o.Budget,
		Stop: c.o.Stop}
}

func (c *checker) check(i int) (*mc.Result, error) {
	o := c.options()
	if _, ok := c.m.PropInfo[i].Meta.Attr(rtl.AttrCheck); ok &&
		c.o.CheckBudget > 0 {
		o.Budget = c.o.CheckBudget
	}
	r, err := mc.Check(c.g, i, o)
	if err == nil {
		c.spent[i].Add(r.Steps)
	}
	return r, err
}

const aliveBudget = 100_000_000

// alive returns why no result means anything, or "".
func (c *checker) alive() (string, error) {
	// Whether there is a run at all must not depend on a small budget.
	o := c.options()
	o.Budget = max(o.Budget, aliveBudget)
	r, err := mc.Check(c.g, c.m.Alive, o)
	switch {
	case err != nil:
		return "", err
	case r.Verdict == mc.Holds:
		return "the assumptions contradict each other or the reset, so " +
			"there is no run to check", nil
	case r.Verdict == mc.Unknown:
		return "no run was found that meets the assumptions" + c.o.raise(), nil
	}
	return "", nil
}

// endlessBudget is the least that endless gets: a small budget must not
// leave every proof undecided. In the editor other work goes on meanwhile, and
// it may stop the check: then nothing was decided.
const endlessBudget = 4_000_000

// endless decides whether some run goes on for ever under the
// assumptions, with every clock running. Only what they read counts.
func (c *checker) endless() (mc.Verdict, error) {
	s := *c.m.System
	s.Fairness = c.m.Ticks
	s.Justice = []ts.Named{{Name: "$endless", Node: s.Props[c.m.Alive].Bad}}
	s.Props = nil
	bits, err := s.Blast(aig.MaxNodes)
	if err != nil {
		return mc.Unknown, err
	}
	g, _ := bits.Cone(nil, []int{0}, nil)
	o := c.options()
	o.Budget = max(o.Budget, endlessBudget)
	r, err := mc.CheckJustice(g, 0, o)
	if err != nil {
		return mc.Unknown, err
	}
	return r.Verdict, nil
}

// known returns an earlier certificate if it still holds of property i
// of g.
func (c *checker) known(name string, g *aig.Graph, i int) []byte {
	if c.o.Known == nil {
		return nil
	}
	data := c.o.Known(name)
	if data == nil {
		return nil
	}
	x, err := proof.Parse(data, g)
	if err != nil || x.Stale(g) || x.Index != i ||
		x.Property != g.Props[i].Name || proof.Check(g, x, 0) != nil {
		return nil
	}
	return x.Encode(g)
}

func (c *checker) decide(i int, p *Property) error {
	info := c.m.PropInfo[i]
	if !c.limited(i) { // else a second run had more budget for the rest
		p.Proof = c.known(p.Name, c.g, i)
	}
	if p.Proof == nil {
		r, err := c.check(i)
		if err != nil {
			return err
		}
		switch r.Verdict {
		case mc.Unknown:
			p.Safe = r.Safe
			p.Reason = "the search ended"
			return nil
		case mc.Reached:
			if len(c.m.Free) > 0 && !c.g.Reaches(i, r.Trace, c.unread) {
				p.Reason = "the memory " + c.m.Free[0] + " is too " +
					"large for the model, and the run found may read " +
					"values from it that it does not hold"
				return nil
			}
			p.Status, p.Trace = Refuted, r.Trace
			p.Unknown = c.hidden(c.m.Props[i].Bad)
			if p.Cover {
				p.Status = Covered
			}
			return nil
		}
		p.Proof = r.Proof.Encode(c.g)
	}
	if p.Cover {
		p.Status = Unreachable
		return nil
	}
	if why, ok := info.Meta.Attr(rtl.AttrSafety); ok {
		p.Proof = nil
		p.Reason = "it does not fail at any clock edge, but " + why +
			" is not checked"
		return nil
	}
	if info.Live < 0 {
		p.Status = Proved
		return nil
	}
	return c.live(info.Live, p)
}

// unread reports whether the input i is a value that no source has, as
// the words of a memory that is too large for the model are.
func (c *checker) unread(i int) bool {
	return c.m.Inputs[c.bits.InputBits[i].Var].Kind == ts.Unknown
}

// hidden reports whether the nodes can depend on an unknown value that is
// not one of a whole net. No run can show such a value. It goes by words,
// not bits: a simulation adds up to X if one bit is.
func (c *checker) hidden(nodes ...ts.Node) bool {
	for _, x := range c.m.Constraints {
		nodes = append(nodes, x.Node)
	}
	found, seen := false, map[ts.Node]bool{}
	for len(nodes) > 0 {
		var next []ts.Node
		c.m.Leaves(func(v *ts.Var, state bool) {
			if state && !seen[v.Node] {
				seen[v.Node] = true
				next = append(next, v.Next)
			}
			if !state && v.Kind == ts.Unknown &&
				c.m.InputNet[c.m.Expr(v.Node).Lo] == 0 {
				found = true
			}
		}, nodes...)
		nodes = next
	}
	return found
}

// live decides the violations without an end.
func (c *checker) live(j int, p *Property) error {
	safe := c.g.LiveToSafe(j)
	if p.Live = c.known(p.Name+LiveSuffix, safe, 0); p.Live != nil {
		p.Status = Proved
		return nil
	}
	r, err := mc.CheckJustice(c.g, j, c.options())
	if err != nil {
		return err
	}
	switch r.Verdict {
	case mc.Holds:
		p.Status, p.Live = Proved, r.Proof.Encode(safe)
	case mc.Reached:
		p.Proof = nil
		if len(c.m.Free) > 0 {
			p.Reason = "the memory " + c.m.Free[0] + " is too large " +
				"for the model"
			return nil
		}
		p.Status, p.Trace, p.Loop = Refuted, r.Trace, r.Trace.Loop
		p.Unknown = c.hidden(c.m.Justice[j].Node)
	default:
		p.Proof = nil
		p.Reason = "it does not fail at any clock edge, but whether " +
			"what it waits for always comes is not known"
	}
	return nil
}

// Step names a step for a reader.
func (r *Result) Step(k int) string {
	what := "clock cycle "
	if r.Model.Encoding == model.Instant {
		what = "step "
	}
	return what + strconv.Itoa(k)
}
