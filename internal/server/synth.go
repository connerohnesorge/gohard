package server

import "strings"

// Hardware in the editor (#97). A Synthesizer infers the hardware of
// the design tops. The server runs it after the diagnostics of the
// first load and of each save, in slices like all work: they yield to
// the editor's requests, and an edit drops them, so that nothing is
// published for an older text (P3). The result replaces the published
// diagnostics until the next edit. Hovers and lenses keep the hardware
// of the last synthesis, for the units that did not change since.

// Synthesizer infers hardware for the editor. Like an Analyzer, every
// method is a pure function of its arguments.
type Synthesizer interface {
	// Synthesis checks the snapshot as gohard check --synth does. It is
	// nil if there is nothing to synthesize: no design top, or an
	// error in the design.
	Synthesis(snap *Snapshot) Task[*Synthesis]
	// HardwareHover returns the lines of the hover at q about the
	// hardware, as it was in the snapshot hw.
	HardwareHover(q Query, hw *Snapshot) Task[[]string]
	// HardwareLenses returns the lenses of the document uri of snap,
	// sorted by position.
	HardwareLenses(snap, hw *Snapshot, uri string) Task[[]Lens]
	// Estimate estimates what the hardware of the snapshot hw takes on
	// the device of a target, for the lenses. It reports whether they
	// changed.
	Estimate(hw *Snapshot) Task[bool]
	// StateMachines returns the state machines at q, or all of the
	// document if q.Offset is negative.
	// It answers from q.Snap itself.
	StateMachines(q Query) Task[[]StateMachine]
}

// Synthesis is the result of synthesizing a snapshot.
type Synthesis struct {
	// Diagnostics are all of the snapshot's: those of Analyzer without
	// the ones that synth/ findings replace, and the synth/ findings.
	Diagnostics []FileDiagnostics
}

// StateMachine is one state machine of the gohard/fsm request.
type StateMachine struct {
	// Name is the VHDL object, Module the hardware module it is in.
	Name, Module string
	Encoding     string
	// Reset is the index of the state after a reset or at power-up, or
	// -1.
	Reset       int
	At          *Location
	States      []MachineState
	Transitions []Transition
	// Partial reports that the machine was too large to follow every
	// transition.
	Partial bool
}

// MachineState is a state; At is the literal's declaration, if it is an
// enumeration literal.
type MachineState struct {
	Name, Code           string
	At                   *Location
	Unreachable, DeadEnd bool
}

// Transition is an edge between two states, taken when one of When
// holds: each is a conjunction, and an empty one always holds.
type Transition struct {
	From, To int
	When     [][]string
}

// methodSynthesis names the work in the log and marks it.
const methodSynthesis = "gohard/synthesis"

// methodEstimate names the work after the synthesis (#99).
const methodEstimate = "gohard/estimate"

// estimated is the result of that work.
type estimated bool

// methodFSM is the request for the state machines (#97), with the
// parameters textDocument and, optionally, position.
const methodFSM = "gohard/fsm"

// background reports whether w gives way to the editor's requests.
func (w work) background() bool {
	return w.sim != nil || w.method == methodSynthesis ||
		w.method == methodEstimate
}

func (s *State) wantSynthesis(path string) {
	if s.opts.Synthesizer != nil && isVHDLPath(path) {
		s.synthDue = true
	}
}

// startSynthesis synthesizes the latest snapshot, whose diagnostics are
// published, if a save asks for it.
func (s *State) startSynthesis() {
	if s.opts.Synthesizer == nil || s.rereading || !s.loaded {
		return
	}
	// The same text again (a file was opened or closed, an edit undone)
	// has the same hardware: it is not computed twice.
	if !s.synthDue && !s.snap.sameContent(s.hardware) {
		return
	}
	s.synthDue = false
	if !s.snap.Config.Synth.CheckOnSave || s.opts.SynthesizeNow {
		return
	}
	s.startWork(work{method: methodSynthesis,
		run: runTask(s.opts.Synthesizer.Synthesis(s.snap),
			func(r *Synthesis) any { return r })})
}

func (s *State) synthesized(o *out, r *Synthesis) {
	s.hardware = s.snap
	if r != nil {
		s.publishResults(o, r.Diagnostics)
	}
	s.refreshLenses(o)
	// The estimates are for the lenses and come after all of it.
	s.startWork(work{method: methodEstimate,
		run: runTask(s.opts.Synthesizer.Estimate(s.snap),
			func(ok bool) any { return estimated(ok) })})
}

// hardwareHover adds what the hardware says to a hover.
func (s *State) hardwareHover(q Query, h Task[*Hover]) Task[*Hover] {
	hw := s.hardwareFor(q.Snap)
	if hw == nil {
		return h
	}
	z := s.opts.Synthesizer
	return Chain(h, func(h *Hover) Task[*Hover] {
		if h == nil {
			return Done(h)
		}
		return mapTask(z.HardwareHover(q, hw), func(ls []string) *Hover {
			if len(ls) == 0 {
				return h
			}
			n := *h
			n.Markdown += "\n\n---\n\n" + strings.Join(ls, "  \n")
			return &n
		})
	})
}

func (s *State) hardwareLenses(snap *Snapshot, uri string,
	l Task[[]Lens],
) Task[[]Lens] {
	hw := s.hardwareFor(snap)
	if hw == nil {
		return l
	}
	z := s.opts.Synthesizer
	if s.opts.SynthesizeNow {
		sim := l
		l = Chain(z.Estimate(hw),
			func(bool) Task[[]Lens] { return sim })
	}
	return Chain(l, func(ls []Lens) Task[[]Lens] {
		return mapTask(z.HardwareLenses(snap, hw, uri),
			func(more []Lens) []Lens { return append(ls, more...) })
	})
}

// hardwareFor is the snapshot whose hardware the answers for snap show;
// nil if there is none.
func (s *State) hardwareFor(snap *Snapshot) *Snapshot {
	if s.opts.Synthesizer != nil && s.opts.SynthesizeNow {
		return snap
	}
	return s.hardware
}

func (c conv) machines(ms []StateMachine) any {
	type loc struct {
		URI   string `json:"uri"`
		Range Range  `json:"range"`
	}
	type state struct {
		Name        string `json:"name"`
		Code        string `json:"code"`
		Location    *loc   `json:"location,omitempty"`
		Unreachable bool   `json:"unreachable,omitempty"`
		DeadEnd     bool   `json:"deadEnd,omitempty"`
	}
	type edge struct {
		From int        `json:"from"`
		To   int        `json:"to"`
		When [][]string `json:"when"`
	}
	type machine struct {
		Name        string  `json:"name"`
		Module      string  `json:"module"`
		Encoding    string  `json:"encoding"`
		Reset       *int    `json:"reset"`
		Location    *loc    `json:"location,omitempty"`
		Partial     bool    `json:"partial,omitempty"`
		States      []state `json:"states"`
		Transitions []edge  `json:"transitions"`
		Mermaid     string  `json:"mermaid"`
	}
	at := func(l *Location) *loc {
		if l == nil {
			return nil
		}
		return &loc{l.URI, c.rng(l.URI, l.Span)}
	}
	out := make([]machine, 0, len(ms))
	for _, m := range ms {
		x := machine{Name: m.Name, Module: m.Module,
			Encoding: m.Encoding, Location: at(m.At),
			Partial: m.Partial, States: []state{},
			Transitions: []edge{}, Mermaid: m.Mermaid()}
		if m.Reset >= 0 {
			x.Reset = &m.Reset
		}
		for _, st := range m.States {
			x.States = append(x.States, state{st.Name, st.Code,
				at(st.At), st.Unreachable, st.DeadEnd})
		}
		for _, e := range m.Transitions {
			w := e.When
			if w == nil {
				w = [][]string{}
			}
			x.Transitions = append(x.Transitions, edge{e.From, e.To, w})
		}
		out = append(out, x)
	}
	return out
}

func init() {
	RegisterAction(positional("fsm", methodFSM,
		"the state machine at the position, or those of the file"))
}
