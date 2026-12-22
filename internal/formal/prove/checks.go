package prove

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/replay"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/gates"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// A Check says which finding of synthesis a property decides
// (synth.Options.Checks); see rtl.AttrCheck.
type Check struct {
	Code        diag.Code
	Args, Group []string
	// Scope is the path of the instance that the check is about, with a
	// dot at the end, "" for the top.
	Scope string
}

// The code of a loop, whose properties are made here.
const loopCheck = string(diag.SynthCombLoop)

// ExampleSuffix ends the name of the cover that looks for an example of
// a sensitivity list that is too short.
const ExampleSuffix = "$example"

func checkOf(name string, m rtl.Meta) *Check {
	code, ok := m.Attr(rtl.AttrCheck)
	if !ok {
		return nil
	}
	c := &Check{Code: diag.Code(code)}
	if s, ok := m.Attr(rtl.AttrArgs); ok {
		c.Args = strings.Split(s, rtl.ArgSep)
	}
	if s, ok := m.Attr(rtl.AttrGroup); ok {
		c.Group = strings.Split(s, rtl.ArgSep)
	}
	if len(c.Group) > 0 {
		c.Scope = strings.TrimSuffix(
			strings.TrimSuffix(name, ExampleSuffix), c.Group[0])
	}
	return c
}

// maxLoopGates bounds what gates.Cut adds.
const maxLoopGates = 1 << 20

// cut returns the flat design of d without its combinational loops, and
// a property for each that says it is none. outer is the module that
// flat was made from.
func cut(flat *rtl.Design, outer *rtl.Module) (*rtl.Design, error) {
	m := flat.Modules[0]
	out, err := gates.Cut(flat, maxLoopGates,
		func(b *rtl.Builder, i int, l rtl.Loop, known rtl.Sig) {
			b.Srcs, b.Scope = l.Srcs(m), ""
			id := b.Property(rtl.Assert, "$loop"+strconv.Itoa(i)+
				"$assert", known, rtl.C("1"))
			b.M.Cell(id).SetAttr(rtl.AttrCheck, loopCheck)
		})
	if err != nil || out == flat {
		return out, err
	}
	gates.Inner(out, outer)
	return out, nil
}

// examples adds a cover for each property about a sensitivity list: the
// signals in the list keep their values and the hardware does not. A
// simulation of such a run may show the difference.
func examples(m *model.Model) error {
	out := map[string]ts.Node{}
	for _, o := range m.Outputs {
		out[o.Name] = o.Node
	}
	return ts.Guard(func() error {
		s := m.System
		state := func(name string, w int, init rtl.Bit) ts.Node {
			m.StateNet = append(m.StateNet, 0)
			return s.AddState(name, rtl.Fill(w, init), nil)
		}
		var started, before ts.Node
		for i := range len(m.PropInfo) {
			p := m.PropInfo[i]
			c := checkOf(p.Name, p.Meta)
			if c == nil || c.Code != diag.SynthSensitivityList {
				continue
			}
			hw, ok := out[p.Name+rtl.HardwareSuffix]
			list, ok2 := out[p.Name+rtl.ListedSuffix]
			if !ok || !ok2 {
				continue
			}
			if before == 0 {
				started = s.Props[m.Alive].Bad
				before = state("$before", 1, rtl.Zero)
				s.SetNext(before, started)
			}
			was := func(n ts.Node, name string) ts.Node {
				q := state(p.Name+name+"$before", s.Width(n), rtl.Zero)
				s.SetNext(q, n)
				return q
			}
			bad := s.AndAll(started, before,
				s.Eq(list, was(list, rtl.ListedSuffix)),
				s.Not(s.Eq(hw, was(hw, rtl.HardwareSuffix))))
			p.Kind, p.Live = rtl.Cover, -1
			p.Name += ExampleSuffix
			s.Props = slices.Insert(s.Props, m.Alive, ts.Prop{
				Name: p.Name, Cover: true, Bad: bad, Srcs: p.Srcs})
			m.PropInfo = slices.Insert(m.PropInfo, m.Alive, p)
			m.Alive++
		}
		return nil
	})
}

// watched are the nets that examples reads.
func watched(m *rtl.Module) []string {
	var out []string
	for i := 1; i < len(m.Nets); i++ {
		if n := m.Nets[i].Name; strings.HasSuffix(n, rtl.HardwareSuffix) ||
			strings.HasSuffix(n, rtl.ListedSuffix) {
			out = append(out, n)
		}
	}
	return out
}

// Initial is the part of a run that decides whether outputs depend on
// the value that a register powers up with. It has a model of its own.
type Initial struct {
	*Running
	// Why says of a register, by the name of its net, why it is not
	// decided, and Doubt why one that is refuted is not.
	Why, Doubt map[string]string
	// Checks has the check of each register, by name, with its place.
	Checks map[string]Property
}

// maxTwins bounds the cells that are copied.
const maxTwins = 1 << 18

// StartInitial begins that part, nil if no register of d has the check.
func StartInitial(d *rtl.Design, o Options) (*Initial, error) {
	flat, err := rtl.Flatten(d, d.Top, flatLimit)
	if err != nil {
		return nil, err
	}
	out := &Initial{Why: map[string]string{}, Doubt: map[string]string{},
		Checks: map[string]Property{}}
	var regs []rtl.NetID
	for i := 1; i < len(flat.Modules[0].Nets); i++ {
		n := &flat.Modules[0].Nets[i]
		c := checkOf(n.Name, n.Meta)
		if n.Name == "" || c == nil {
			continue
		}
		regs = append(regs, rtl.NetID(i))
		out.Checks[n.Name] = Property{Name: n.Name, Srcs: n.Srcs,
			Check: c, Loop: -1}
	}
	if len(regs) == 0 {
		return nil, nil
	}
	all := func(why string) *Initial {
		for n := range out.Checks {
			if out.Why[n] == "" {
				out.Why[n] = why
			}
		}
		return out
	}
	x, err := cut(flat, d.Module(d.Top))
	if err != nil {
		return all(err.Error()), nil
	}
	if x == flat {
		x = gates.Clone(flat)
		gates.Inner(x, d.Module(d.Top))
	}
	m := x.Modules[0]
	// Only the assumptions of the inputs count here.
	for i := 1; i < len(m.Cells); i++ {
		if k := m.Cells[i].Kind; k == rtl.Assert || k == rtl.Cover {
			m.RemoveCell(rtl.CellID(i))
		}
	}
	b := rtl.NewBuilder(x, m)
	t := &gates.Twins{Nets: map[rtl.NetID]rtl.NetID{},
		Cells: map[rtl.CellID]rtl.CellID{}}
	left := maxTwins
	some := false
	for _, q := range regs {
		n := *m.Net(q)
		b.Srcs, b.Hint = n.Srcs, n.Name
		same, assumed, err := gates.Twin(b, q, t, &left)
		if err != nil {
			out.Why[n.Name] = err.Error()
			continue
		}
		some = true
		if assumed {
			out.Doubt[n.Name] = "an assumption reads it"
		}
		id := b.Property(rtl.Assert, n.Name+"$assert", same, rtl.C("1"))
		c := m.Cell(id)
		for _, a := range []string{rtl.AttrCheck, rtl.AttrArgs} {
			v, _ := n.Attr(a)
			c.SetAttr(a, v)
		}
	}
	if !some {
		return out, nil
	}
	o.Checks, o.Known = false, nil
	o.extend = func(m *model.Model) error { return equal(m, t) }
	if out.Running, err = Start(x, o); err != nil {
		return nil, err
	}
	return out, nil
}

// equal makes the copies of t start like their originals.
func equal(m *model.Model, t *gates.Twins) error {
	at := map[rtl.NetID]ts.Node{}
	words := map[model.Word]ts.Node{}
	for i, v := range m.States {
		if n := m.StateNet[i]; n != 0 {
			at[n] = v.Node
		}
		if w, ok := m.WordOf[i]; ok {
			words[w] = v.Node
		}
	}
	return ts.Guard(func() error {
		s := m.System
		first := s.AddState("$first", "1", nil)
		s.SetNext(first, s.Bool(false))
		m.StateNet = append(m.StateNet, 0)
		same := func(name string, a, b ts.Node) {
			s.Constraints = append(s.Constraints, ts.Named{
				Name: name + " starts like its copy",
				Node: s.Or(s.Not(first), s.Eq(a, b))})
		}
		for i, v := range m.States {
			if n, ok := t.Nets[m.StateNet[i]]; ok && at[n] != 0 {
				same(v.Name, v.Node, at[n])
			}
			w, ok := m.WordOf[i]
			if !ok {
				continue
			}
			if c, ok := t.Cells[w.Cell]; ok {
				old, ok := words[model.Word{Cell: c, Addr: w.Addr}]
				if ok {
					same(v.Name, v.Node, old)
				}
			}
		}
		return nil
	})
}

// errUnknownValue says that a run rests on a value that no source has.
var errUnknownValue = errors.New("the run found reads an unknown value")

// Unknown reports whether the run of p needs a value of an operator
// without a result, which a copy need not share.
func (r *Result) Unknown(p *Property) error {
	for _, in := range p.Trace.Inputs {
		for i, b := range r.Bits.InputBits {
			if k := r.Model.Inputs[b.Var].Kind; in[i] &&
				(k == ts.Unknown || k == ts.Box) {
				return errUnknownValue
			}
		}
	}
	return nil
}

// Simulate repeats the witness w of p in the simulator.
func (r *Result) Simulate(p *Property, w *Witness, o simrun.Options) (
	simrun.Outcome, error,
) {
	rd, err := trace.NewReader(trace.Encode(w.Trace), nil)
	if err != nil {
		return simrun.Outcome{}, fmt.Errorf(
			"the witness is no trace: %w", err)
	}
	o.Testbench = w.Trace.Header.Testbench
	o.Replay = &replay.Source{Trace: rd, Name: p.Name, ToEnd: true}
	return simrun.Run(o), nil
}

// Counts reports whether the simulation of the witness w of p ended where
// a check counts: in the step of the violation, or after the reset. What
// stops it before that is a first value that the model has made up.
func (r *Result) Counts(p *Property, w *Witness, out simrun.Outcome) bool {
	if out.Trace == nil {
		return false
	}
	k, ok := out.Replay.Step(0, out.Trace.Header.End)
	at, last := w.StepOf(k), w.Steps-1
	return ok && (at > r.Model.ResetSteps || at == last ||
		at == last-1 && !p.Edge)
}

// Stale reports whether a simulation of the witness w of an example (see
// examples) shows it: the signals that the process drives, Group[1:] of
// the check, have the same values in the last two steps. In the hardware
// one of them changes, so the simulation is wrong in one of the steps.
func (r *Result) Stale(p *Property, w *Witness, out simrun.Outcome) bool {
	if out.Trace == nil || p.Check == nil || len(p.Check.Group) < 2 ||
		w.Samples != parts || w.Steps < 2 {
		return false
	}
	// A run that a runtime error ends keeps its last values too.
	if k, ok := out.Replay.Step(0, out.Trace.Header.End); !ok ||
		w.StepOf(k) < w.Steps-1 || slices.ContainsFunc(out.Diagnostics,
		func(d diag.Diagnostic) bool {
			return d.Code == diag.SimRuntimeError
		}) {
		return false
	}
	settled := uint64(partRest)
	if p.Edge {
		settled = partEdge
	}
	scope := w.Trace.Header.Testbench + "." + strings.ToLower(p.Check.Scope)
	for _, name := range p.Check.Group[1:] {
		path := scope + strings.ToLower(name)
		sig := slices.IndexFunc(out.Trace.Signals,
			func(s trace.Signal) bool { return s.Path == path })
		if sig < 0 {
			return false
		}
		at := func(step int) (v trace.Value, ok bool) {
			last := uint64(step)*uint64(w.Samples) + settled
			for _, x := range out.Trace.Changes {
				k, in := out.Replay.Step(0, x.Time)
				if x.Signal == sig && (!in || k <= last) {
					v, ok = x.Value, true
				}
			}
			return v, ok
		}
		a, ok := at(w.Steps - 2)
		b, ok2 := at(w.Steps - 1)
		if !ok || !ok2 || !a.Equal(b) {
			return false
		}
	}
	return true
}
