package rtl

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// Limits a valid design stays within. They bound the memory a small
// text can ask for (P6).
const (
	MaxWidth   = 1 << 20 // bits of one net
	MaxMemBits = 1 << 30 // bits of one memory
)

// A Design is a set of modules with one top.
type Design struct {
	Top     string
	Files   []File // span.FileID i is Files[i-1]
	Types   []Type
	Modules []*Module
	// Processes are those that synthesis read in full, with their
	// sensitivity lists. They are about the sources and in no text form.
	Processes []span.Span
}

// A File is a source file that origins refer to.
type File struct {
	Path string // project-relative, with forward slashes
	Hash string // of the contents, "" if unknown
}

// AddFile returns the ID of path, adding it if new.
func (d *Design) AddFile(path, hash string) span.FileID {
	for i, f := range d.Files {
		if f.Path == path {
			return span.FileID(i + 1)
		}
	}
	d.Files = append(d.Files, File{path, hash})
	return span.FileID(len(d.Files))
}

// FilePath returns the path of id, "" if there is none.
func (d *Design) FilePath(id span.FileID) string {
	if id == span.NoFile || int(id) > len(d.Files) {
		return ""
	}
	return d.Files[id-1].Path
}

// Module returns the module called name, or nil.
func (d *Design) Module(name string) *Module {
	for _, m := range d.Modules {
		if m.Name == name {
			return m
		}
	}
	return nil
}

// Hash returns the SHA-256 of the canonical text, in hex: the IR hash
// that traces and proofs record.
func (d *Design) Hash() string {
	h := sha256.Sum256(Encode(d))
	return hex.EncodeToString(h[:])
}

// ModuleKind says whether a module has a body.
type ModuleKind uint8

const (
	// Logic has a body.
	Logic ModuleKind = iota
	// BlackBox is a unit without a synthesizable body: an opaque
	// (IEEE 1735) unit, an unbound component or a user's choice.
	BlackBox
	// Primitive is a technology primitive, for example SB_LUT4.
	Primitive
)

// A Module is one specialisation of an entity: the entity, its
// architecture and its generic values.
type Module struct {
	Name     string
	Kind     ModuleKind
	Library  string
	Entity   string
	Arch     string
	Generics []Param
	// Nets and Cells are indexed by NetID and CellID; index 0 is unused
	// and a removed entry has no name. Use NewModule.
	Nets    []Net
	Cells   []Cell
	Ports   []Port // declaration order
	Aliases []Alias
	Notes   []Note
	Meta
}

// NewModule returns an empty module.
func NewModule(name string) *Module {
	return &Module{Name: name, Nets: make([]Net, 1), Cells: make([]Cell, 1)}
}

// Net returns the net with the given ID.
func (m *Module) Net(id NetID) *Net { return &m.Nets[id] }

// Cell returns the cell with the given ID.
func (m *Module) Cell(id CellID) *Cell { return &m.Cells[id] }

// Sig returns the whole net id as a Sig.
func (m *Module) Sig(id NetID) Sig {
	return Sig{{Net: id, Width: m.Nets[id].Width}}
}

// AddNet appends a net and returns its ID.
func (m *Module) AddNet(n Net) NetID {
	m.Nets = append(m.Nets, n)
	return NetID(len(m.Nets) - 1)
}

// AddCell appends a cell and returns its ID.
func (m *Module) AddCell(c Cell) CellID {
	m.Cells = append(m.Cells, c)
	return CellID(len(m.Cells) - 1)
}

// RemoveNet removes a net; its ID is not reused.
func (m *Module) RemoveNet(id NetID) { m.Nets[id] = Net{} }

// RemoveCell removes a cell; its ID is not reused.
func (m *Module) RemoveCell(id CellID) { m.Cells[id] = Cell{} }

// FindNet returns the net called name, or 0. It is a linear search.
func (m *Module) FindNet(name string) NetID {
	for i := 1; i < len(m.Nets); i++ {
		if m.Nets[i].Name == name && name != "" {
			return NetID(i)
		}
	}
	return 0
}

// FindCell returns the cell called name, or 0. It is a linear search.
func (m *Module) FindCell(name string) CellID {
	for i := 1; i < len(m.Cells); i++ {
		if m.Cells[i].Name == name && name != "" {
			return CellID(i)
		}
	}
	return 0
}

// Port returns the port called name.
func (m *Module) Port(name string) (Port, bool) {
	for _, p := range m.Ports {
		if m.Nets[p.Net].Name == name {
			return p, true
		}
	}
	return Port{}, false
}

// Meta is what every named object of the IR can carry.
type Meta struct {
	// Srcs are the source constructs the object came from; the first is
	// the primary one.
	Srcs []span.Span
	// Attrs are free-form annotations, sorted by Key (see SetAttr).
	Attrs []Attr
}

// An Attr is one annotation.
type Attr struct{ Key, Value string }

// Attr returns the value of an annotation.
func (m *Meta) Attr(key string) (string, bool) {
	for _, a := range m.Attrs {
		if a.Key == key {
			return a.Value, true
		}
	}
	return "", false
}

// SetAttr sets an annotation, keeping the list sorted.
func (m *Meta) SetAttr(key, value string) {
	i := 0
	for i < len(m.Attrs) && m.Attrs[i].Key < key {
		i++
	}
	if i < len(m.Attrs) && m.Attrs[i].Key == key {
		m.Attrs[i].Value = value
		return
	}
	m.Attrs = append(m.Attrs, Attr{})
	copy(m.Attrs[i+1:], m.Attrs[i:])
	m.Attrs[i] = Attr{key, value}
}

// MergeSrcs returns a followed by the spans of b that a lacks: the
// origins of an object made from two others.
func MergeSrcs(a, b []span.Span) []span.Span {
	out := append([]span.Span(nil), a...)
next:
	for _, s := range b {
		for _, t := range out {
			if s == t {
				continue next
			}
		}
		out = append(out, s)
	}
	return out
}

// Dir is a port direction.
type Dir uint8

// The port directions. VHDL's buffer is Out and linkage is InOut.
const (
	In Dir = iota
	Out
	InOut
)

var dirNames = [...]string{"in", "out", "inout"}

func (d Dir) String() string {
	if int(d) >= len(dirNames) {
		return "?"
	}
	return dirNames[d]
}

// A Port exposes a net. The port's name is the net's.
type Port struct {
	Net NetID
	Dir Dir
}

// A Net is a named vector of bits with exactly one driver: an input
// port, the output of one cell, or Assign. A Tri net instead is driven
// by any number of Tribuf cells and inout connections.
type Net struct {
	Name   string
	Width  int
	Type   string // name of a Type, "" for plain bits
	Tri    bool
	Assign Sig // what drives the net, if no cell or port does
	Meta
}

// CellID indexes Module.Cells. 0 is no cell.
type CellID int32

// A Cell is one operator. Which fields a kind uses is listed at Kind;
// the others must be zero.
type Cell struct {
	Name string
	Kind Kind
	// Scope is the path of the block, generate or process the cell came
	// from, relative to the module: "gen(3).p1".
	Scope      string
	Signed     bool
	Sub        bool // Macc only
	A, B, C, S Sig
	Bus        Sig   // Tribuf only: slices of tri nets
	Y          NetID // the output: always a whole net
	Reg        *Reg
	Mem        *Memory
	Inst       *Instance
	Meta
}

// InitFrom says where a power-up value comes from (#78 Q3).
type InitFrom uint8

const (
	// InitNone is no power-up value; Init is empty and the state is x.
	InitNone InitFrom = iota
	// InitDecl is the declaration's default, which an FPGA bitstream can
	// load but no reset establishes.
	InitDecl
	// InitReset is also the value of the register's reset.
	InitReset
)

var initNames = [...]string{"none", "declaration", "reset"}

func (f InitFrom) String() string {
	if int(f) >= len(initNames) {
		return "?"
	}
	return initNames[f]
}

// ResetKind is the kind of reset of a register.
type ResetKind uint8

// The kinds of reset.
const (
	ResetNone  ResetKind = iota
	ResetAsync           // Value while Rst is active
	ResetSync            // Value at a clock edge with Rst active
	ResetLoad            // Load (a signal) while Rst is active
)

// Reg is the state behind a Dff or a Latch. The clock, reset and enable
// are one bit wide.
type Reg struct {
	Clock    Sig  // Dff only
	ClockNeg bool // falling edge
	D        Sig
	// En: a Dff samples D only at edges where En is 1 (nil: always); a
	// Latch is transparent while En is 1 (required).
	En     Sig
	Reset  ResetKind
	Rst    Sig
	RstLow bool  // Rst is active low
	Value  Const // ResetAsync and ResetSync
	Load   Sig   // ResetLoad
	// EnGatesReset: a synchronous reset acts only when En is 1. If
	// false it has priority over En.
	EnGatesReset bool
	Init         Const // empty if InitFrom is InitNone
	InitFrom     InitFrom
}

// Memory is an array of Depth words of Width bits. Addresses are
// unsigned and count from 0, the leftmost word: VHDL index i is at
// i-left of an ascending range and at left-i of a descending one.
// Reading at or above Depth gives x and writing there does nothing.
type Memory struct {
	Depth  int
	Width  int
	Reads  []ReadPort
	Writes []WritePort
	// Init holds the words with a power-up value, sorted by address.
	Init     []Word
	InitFrom InitFrom // InitDecl, or InitNone if Init is empty
}

// A Word is the power-up value of one address.
type Word struct {
	Addr int
	Data Const
}

// Collision is what a synchronous read returns when a write port writes
// the same address at the same clock edge.
type Collision uint8

// What a read of the address being written gives.
const (
	ReadOld Collision = iota // read-first: a VHDL signal
	ReadNew                  // write-first: a VHDL shared variable
	ReadX                    // unspecified
)

var collisionNames = [...]string{"old", "new", "x"}

func (c Collision) String() string {
	if int(c) >= len(collisionNames) {
		return "?"
	}
	return collisionNames[c]
}

// ReadPort reads one word: combinationally if Clock is nil, else into
// an output register at each edge where En is 1 (nil: always).
type ReadPort struct {
	Addr     Sig
	Data     NetID
	Clock    Sig
	ClockNeg bool
	En       Sig
	// Rst (active high, nil: none) sets the output register to Value at
	// an edge, with priority over En.
	Rst   Sig
	Value Const
	Init  Const // power-up value of the output register, "" for x
	// Collide has one entry per write port, for synchronous ports.
	Collide []Collision
	Srcs    []Span
}

// InitFrom returns where Init comes from: InitReset if the port's reset
// gives the same value, else InitDecl.
func (r *ReadPort) InitFrom() InitFrom {
	switch {
	case r.Init == "":
		return InitNone
	case len(r.Rst) > 0 && r.Init == r.Value:
		return InitReset
	}
	return InitDecl
}

// WritePort writes the bits of Data whose En bit is 1 at each clock
// edge. When ports with the same clock and edge write the same bit, the
// later one in Memory.Writes wins; with different clocks the bit
// becomes x.
type WritePort struct {
	Addr     Sig
	Data     Sig
	En       Sig // one bit per data bit
	Clock    Sig
	ClockNeg bool
	Srcs     []Span
}

// Span is a source range (see internal/span).
type Span = span.Span

// Instance places another module.
type Instance struct {
	Of     string  // Module.Name
	Params []Param // of a black box or primitive, sorted by name
	Conns  []Conn  // sorted by port name
}

// Conn connects one port. An In port takes any Sig, an Out port drives
// one whole net, an InOut port joins slices of tri nets. Every In port
// is connected; the others may be left out.
type Conn struct {
	Port string
	Dir  Dir
	Sig  Sig
}

// ParamKind is the kind of a generic or parameter value.
type ParamKind uint8

// The parameter kinds.
const (
	ParamInt ParamKind = iota
	ParamBits
	ParamText // strings, enumeration literals and reals
)

// Param is a generic or a primitive's parameter.
type Param struct {
	Name string
	Kind ParamKind
	Int  int64
	Bits Const
	Text string
}

// Param returns the parameter called name.
func (n *Instance) Param(name string) (Param, bool) {
	for _, p := range n.Params {
		if p.Name == name {
			return p, true
		}
	}
	return Param{}, false
}

// An Alias maps a VHDL object without a net of its own name, for
// example a renamed, split or re-encoded one, to the bits holding it.
type Alias struct {
	Path string // relative to the module
	Sig  Sig
	Type string
	Meta
}

// A Note records a fact that a pass found, for the editor and reports:
// Kind is for example "fsm", "counter" or "ram", Subject the name of
// the net, cell or alias, and the facts are Attrs. Notes never change
// what the design means.
type Note struct {
	Kind    string
	Subject string
	Meta
}

// Inputs calls f for every input operand of c with its port name. f may
// change the Sig. Inout connections and Bus are not inputs.
func (c *Cell) Inputs(f func(port string, s *Sig)) {
	use := func(port string, s *Sig) {
		if len(*s) > 0 {
			f(port, s)
		}
	}
	use("a", &c.A)
	use("b", &c.B)
	use("c", &c.C)
	use("s", &c.S)
	if r := c.Reg; r != nil {
		use("clk", &r.Clock)
		use("d", &r.D)
		use("en", &r.En)
		use("rst", &r.Rst)
		use("load", &r.Load)
	}
	if m := c.Mem; m != nil {
		for i := range m.Reads {
			r, n := &m.Reads[i], "read"+itoa(i)+"."
			use(n+"addr", &r.Addr)
			use(n+"clk", &r.Clock)
			use(n+"en", &r.En)
			use(n+"rst", &r.Rst)
		}
		for i := range m.Writes {
			w, n := &m.Writes[i], "write"+itoa(i)+"."
			use(n+"addr", &w.Addr)
			use(n+"data", &w.Data)
			use(n+"en", &w.En)
			use(n+"clk", &w.Clock)
		}
	}
	if n := c.Inst; n != nil {
		for i := range n.Conns {
			if n.Conns[i].Dir == In {
				use(n.Conns[i].Port, &n.Conns[i].Sig)
			}
		}
	}
}

// Outputs calls f for every net c is the single driver of.
func (c *Cell) Outputs(f func(port string, net NetID)) {
	if c.Y != 0 {
		f("y", c.Y)
	}
	if c.Mem != nil {
		for i := range c.Mem.Reads {
			f("read"+itoa(i)+".data", c.Mem.Reads[i].Data)
		}
	}
	if c.Inst != nil {
		for _, n := range c.Inst.Conns {
			if n.Dir == Out && len(n.Sig) > 0 {
				f(n.Port, n.Sig[0].Net)
			}
		}
	}
}

// Buses calls f for every connection of c to tri nets.
func (c *Cell) Buses(f func(port string, s *Sig)) {
	if len(c.Bus) > 0 {
		f("bus", &c.Bus)
	}
	if c.Inst != nil {
		for i := range c.Inst.Conns {
			if c.Inst.Conns[i].Dir == InOut {
				f(c.Inst.Conns[i].Port, &c.Inst.Conns[i].Sig)
			}
		}
	}
}
