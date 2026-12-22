// Package infer names the hardware that a module of the RTL IR
// describes (#77): registers with a synchronous reset, synchronous read
// ports, multiply-accumulates, state machines, counters and shift
// registers. docs/inference.md is its description.
//
// Registers runs on one module, before its unused logic is removed. Run
// does the rest on a whole design. Every pass rewrites the module so
// that it behaves as before at every clock edge, or adds only notes and
// aliases; each new cell has the origins of those it replaces. What the
// designer should hear is returned as a Finding.
//
// Extract returns a state machine with its transitions and conditions,
// Classify says what a net became, and Collect lists the hardware of a
// design. They are pure and read only, for reports and for the editor.
package infer

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// The attributes of the VHDL that Run follows: EncodingAttr on the net
// of a state register, EnumAttr in Options.Codes.
const (
	EncodingAttr = "fsm_encoding"
	EnumAttr     = "enum_encoding"
)

// The kinds of notes.
const (
	NoteFSM     = "fsm"
	NoteCounter = "counter"
	NoteShift   = "shift"
	NoteMacc    = "macc"
)

// A Problem is the kind of a Finding.
type Problem uint8

// The problems.
const (
	// Unreachable: no transition leads to State.
	Unreachable Problem = iota
	// DeadEnd: State is never left, except by a reset.
	DeadEnd
	// BadEncoding: the attribute Attr has no usable value; Detail says
	// why.
	BadEncoding
)

// A Finding is something about the design that its author may not have
// meant.
type Finding struct {
	Problem Problem
	Module  *rtl.Module
	Subject string // the state register
	Type    string // of the register, as in FSM
	State   string
	Attr    string
	Detail  string
	Srcs    []rtl.Span
}

// Options bound the work.
type Options struct {
	// Notes leaves the cells and nets as they are: only notes and
	// findings are added. It is for a design with properties. Outputs
	// keep their values in the other passes, but the power-up value of a
	// read port that takes over the register of its address does not
	// follow from the VHDL, and they do not know the attributes that
	// say which power-up values a proof may use (rtl.AttrImplied).
	Notes bool
	// Steps bounds the evaluations per module (0: DefaultSteps). Past
	// it a state machine is not described.
	Steps int
	// Codes are the values of the attribute enum_encoding of the
	// enumeration types that have one, by the type's name in the
	// design: the codes of the literals, separated by blanks.
	Codes map[string]string
}

// DefaultSteps is the default of Options.Steps.
const DefaultSteps = 4_000_000

// Run infers the hardware of every module of d. The design must be
// valid and stays so. Running it again changes nothing.
func Run(d *rtl.Design, o Options) []Finding {
	if o.Steps <= 0 {
		o.Steps = DefaultSteps
	}
	var out []Finding
	for _, m := range d.Modules {
		if m.Kind != rtl.Logic {
			continue
		}
		cells, nets := unused(m)
		if !o.Notes {
			readAddresses(m)
			fuseProducts(m)
		}
		noteMaccs(m)
		out = append(out, machines(d, m, o)...)
		patterns(d, m)
		if !o.Notes {
			clean(m, cells, nets)
		}
	}
	return out
}

// index is what the passes look up in a module.
type index struct {
	m      *rtl.Module
	r      *rtl.Resolver
	driver []rtl.CellID // of each net: the cell whose output it is
	uses   []int        // of each net: the operands that read it
	// readers are the nets assigned from each net, once per chunk.
	readers map[rtl.NetID][]rtl.NetID
}

func newIndex(m *rtl.Module) *index {
	x := &index{m: m, r: rtl.NewResolver(m),
		driver:  make([]rtl.CellID, len(m.Nets)),
		uses:    make([]int, len(m.Nets)),
		readers: map[rtl.NetID][]rtl.NetID{}}
	use := func(s rtl.Sig) {
		for _, c := range s {
			x.uses[c.Net]++
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		use(m.Nets[i].Assign)
		for _, c := range m.Nets[i].Assign {
			if c.Net != 0 {
				x.readers[c.Net] = append(x.readers[c.Net], rtl.NetID(i))
			}
		}
	}
	for _, p := range m.Ports {
		x.uses[p.Net]++
	}
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		c.Inputs(func(_ string, s *rtl.Sig) { use(*s) })
		c.Buses(func(_ string, s *rtl.Sig) { use(*s) })
		c.Outputs(func(_ string, n rtl.NetID) {
			x.driver[n] = rtl.CellID(i)
		})
	}
	return x
}

// cell returns the driver of all of s if it is of kind k and s is its
// whole output, seen through assignments.
func (x *index) cell(s rtl.Sig, k rtl.Kind) (rtl.CellID, bool) {
	n, ok := x.m.Whole(x.r.Sig(s))
	if !ok || x.driver[n] == 0 || x.m.Cell(x.driver[n]).Kind != k {
		return 0, false
	}
	return x.driver[n], true
}

// same reports whether a and b are the same bits.
func (x *index) same(a, b rtl.Sig) bool {
	return x.r.Sig(a).Same(x.r.Sig(b))
}

// users returns the number of operands that read net n, those of nets
// that are assigned from it included.
func (x *index) users(n rtl.NetID) int {
	total := 0
	seen := map[rtl.NetID]bool{n: true}
	for work := []rtl.NetID{n}; len(work) > 0; {
		n, work = work[len(work)-1], work[:len(work)-1]
		total += x.uses[n]
		for _, to := range x.readers[n] {
			total--
			if !seen[to] {
				seen[to] = true
				work = append(work, to)
			}
		}
	}
	return total
}

// generated reports whether a name is of the lowering's own making.
func generated(name string) bool { return strings.Contains(name, "$") }

// unused returns the cells and nets no operand reads.
func unused(m *rtl.Module) (map[rtl.CellID]bool, map[rtl.NetID]bool) {
	x := newIndex(m)
	cells, nets := map[rtl.CellID]bool{}, map[rtl.NetID]bool{}
	for i := 1; i < len(m.Cells); i++ {
		if x.idle(rtl.CellID(i)) {
			cells[rtl.CellID(i)] = true
		}
	}
	for i := 1; i < len(m.Nets); i++ {
		if x.uses[i] == 0 {
			nets[rtl.NetID(i)] = true
		}
	}
	return cells, nets
}

// idle reports whether nothing reads the outputs of a cell without
// effects, which all have generated names.
func (x *index) idle(id rtl.CellID) bool {
	c := x.m.Cell(id)
	if !c.Kind.Comb() && c.Kind != rtl.Dff {
		return false
	}
	return x.uses[c.Y] == 0 && generated(x.m.Net(c.Y).Name)
}

// clean removes the cells and nets that the passes left without a
// reader: all that are idle but those of cells and nets, which were
// before. One of those may matter to somebody else: rtl.AttrAlive is on
// a net that nothing reads.
func clean(m *rtl.Module, cells map[rtl.CellID]bool,
	nets map[rtl.NetID]bool,
) {
	x := newIndex(m)
	drop := func(s rtl.Sig) {
		for _, c := range s {
			x.uses[c.Net]--
		}
	}
	for again := true; again; {
		again = false
		for i := len(m.Nets) - 1; i > 0; i-- {
			n := &m.Nets[i]
			if x.uses[i] == 0 && len(n.Assign) > 0 && generated(n.Name) &&
				!nets[rtl.NetID(i)] && !aliased(m, rtl.NetID(i)) {
				drop(n.Assign)
				m.RemoveNet(rtl.NetID(i))
				again = true
			}
		}
		for i := len(m.Cells) - 1; i > 0; i-- {
			id := rtl.CellID(i)
			c := m.Cell(id)
			if cells[id] || !x.idle(id) || aliased(m, c.Y) {
				continue
			}
			c.Inputs(func(_ string, s *rtl.Sig) { drop(*s) })
			m.RemoveNet(c.Y)
			m.RemoveCell(id)
			again = true
		}
	}
}

func aliased(m *rtl.Module, n rtl.NetID) bool {
	for i := range m.Aliases {
		if slices.ContainsFunc(m.Aliases[i].Sig,
			func(c rtl.Chunk) bool { return c.Net == n }) {
			return true
		}
	}
	return false
}

// note adds a note unless the module has one of the kind and subject.
func note(m *rtl.Module, kind, subject string, srcs []rtl.Span,
	attrs ...rtl.Attr,
) {
	n := rtl.Note{Kind: kind, Subject: subject}
	n.Srcs = slices.Clone(srcs)
	for _, a := range attrs {
		if a.Value != "" {
			n.SetAttr(a.Key, a.Value)
		}
	}
	for i := range m.Notes {
		if x := &m.Notes[i]; x.Kind == kind && x.Subject == subject {
			return
		}
	}
	m.Notes = append(m.Notes, n)
}
