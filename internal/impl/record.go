package impl

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Schema is the version of the implementation record. It changes when a
// field changes its meaning or goes away; new fields do not change it.
const Schema = 1

// Record is the implementation record, .gohard/impl/<target>/record.json
// (docs/impl.md). Every list has a fixed order, so equal inputs and
// tools give equal bytes (P1).
type Record struct {
	Schema   int        `json:"schema"`
	Gohard   string     `json:"gohard"`
	Target   string     `json:"target"`
	Top      string     `json:"top"`
	Generics []string   `json:"generics"`
	Part     Part       `json:"part"`
	Frontend string     `json:"frontend"`
	Seed     int        `json:"seed"`
	Threads  int        `json:"threads"`
	Inputs   []Input    `json:"inputs"`
	Tools    []Tool     `json:"tools"`
	Commands [][]string `json:"commands"`

	// Incremental is set for a run with Options.Incremental.
	Incremental *Incremental `json:"incremental,omitempty"`

	Bitstream Output `json:"bitstream"`
	// NetlistSHA256, ReportSHA256 and PlacedSHA256 hash the normalized
	// files (normalize.go): no install path, no tool banner, no thread
	// count.
	NetlistSHA256 string `json:"netlist_sha256"`
	ReportSHA256  string `json:"report_sha256"`
	PlacedSHA256  string `json:"placed_sha256"`
	// PlacementSHA256 hashes only where each cell was placed.
	PlacementSHA256 string `json:"placement_sha256"`

	Ports         []Port        `json:"ports"`
	Cells         []CellCount   `json:"cells"`
	Utilization   []Utilization `json:"utilization"`
	Clocks        []Clock       `json:"clocks"`
	CriticalPaths []Path        `json:"critical_paths"`
	// Diagnostics are what GoHard's synthesis and mapping reported
	// about the design (the front end "gohard").
	Diagnostics []Note `json:"diagnostics,omitempty"`
	// Late, Instances and Signals are the build seen from the VHDL
	// (feedback.go, #87).
	Late      []LateRegister `json:"late_registers"`
	Instances []InstanceUse  `json:"instances"`
	Signals   []SignalUse    `json:"signals"`
}

// Input is one input file. A record is stale when an input no longer
// has this hash. The hash is "" in a record made from reports for a
// file that was written after them: nobody knows what it was.
type Input struct {
	Path    string `json:"path"`
	Role    string `json:"role"`
	Library string `json:"library,omitempty"`
	SHA256  string `json:"sha256"`
}

// RoleReport is the role of a report that a record was made from.
const RoleReport = "report"

// RoleConfig is the role of gohard.yaml, which has the hash of an empty
// file when there is none.
const RoleConfig = "config"

// NewInput is the entry of f in the record.
func NewInput(f File) Input {
	return Input{Path: f.Path, Role: f.Role, Library: f.Library,
		SHA256: hash(f.Data)}
}

// Tool is one program the flow ran, with the version it reports; see
// identify for the programs that report none.
type Tool struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// Output is a file the flow wrote, relative to the record's folder.
type Output struct {
	Path   string `json:"path"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Port is a top-level port of the mapped netlist, under the name the
// constraint files use.
type Port struct {
	Name      string `json:"name"`
	Direction string `json:"direction"`
	Width     int    `json:"width"`
}

// CellCount counts the mapped cells of one type.
type CellCount struct {
	Type  string `json:"type"`
	Count int    `json:"count"`
}

// Utilization is nextpnr's use of one kind of device resource (bel).
type Utilization struct {
	Bel       string `json:"bel"`
	Used      int    `json:"used"`
	Available int    `json:"available"`
}

// Clock is the timing of one clock after routing. Constraint is the
// tool's 12 MHz default when nothing constrains the clock. Signal is
// the VHDL name the net was matched to, or "".
type Clock struct {
	Net           string  `json:"net"`
	Signal        string  `json:"signal"`
	AchievedMHz   float64 `json:"achieved_mhz"`
	ConstraintMHz float64 `json:"constraint_mhz"`
	Met           bool    `json:"met"`
	// FullMHz is AchievedMHz of the last full build, for a build that
	// kept cells of the one before.
	FullMHz float64 `json:"full_mhz,omitempty"`
}

// Path is the critical path between two clock events, such as
// "posedge clk" and "async".
type Path struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	DelayNS float64 `json:"delay_ns"`
	// Clock is the net of the clock that captures the path, "" if none
	// does. RequiredNS is the time the path has and SlackNS what is
	// left of it, less than zero when the path fails; both are left out
	// unless one constrained clock launches and captures the path.
	Clock      string   `json:"clock,omitempty"`
	RequiredNS *float64 `json:"required_ns,omitempty"`
	SlackNS    *float64 `json:"slack_ns,omitempty"`
	// Start and End are the registers at the ends of the path, left out
	// for an end that is a pin of the device.
	Start *Register `json:"start,omitempty"`
	End   *Register `json:"end,omitempty"`
	Hops  []Hop     `json:"hops"`
}

// Fails reports whether p is slower than its clock allows.
func (p Path) Fails() bool { return p.SlackNS != nil && *p.SlackNS < 0 }

// Register is one bit of a register of the mapped netlist.
type Register struct {
	Cell string `json:"cell"`
	// Net is the netlist's name of the output, with the bit.
	Net string `json:"net"`
	// Signal is the hierarchical path below the top of the VHDL signal
	// it is a bit of, or "".
	Signal string `json:"signal"`
	// Spans are the VHDL places it comes from; see Hop.Spans.
	Spans       []Span `json:"spans"`
	Approximate bool   `json:"approximate,omitempty"`
}

// LateRegister is a register some bit of which gets its data too late.
type LateRegister struct {
	Register
	Clock string `json:"clock"`
	// Bits counts the late bits, SlackNS is the worst of them. The
	// time the register itself needs is not in it, so the real slack is
	// a little worse.
	Bits    int     `json:"bits"`
	SlackNS float64 `json:"slack_ns"`
}

// InstanceUse is what one instance and everything below it uses.
type InstanceUse struct {
	// Path is the instance path from the top entity,
	// "top.lanes_g(1).u_lane"; Entity is "library.name".
	Path   string `json:"path"`
	Entity string `json:"entity"`
	// Cells are its mapped cells. Partial says that some cells of the
	// netlist do not say which instance they belong to, so that there
	// may be more; it is never set for the top.
	Cells   []CellCount `json:"cells"`
	Partial bool        `json:"partial,omitempty"`
}

// SignalUse is a signal that is still a net of the mapped netlist.
type SignalUse struct {
	// Signal is its hierarchical path below the top, Span its
	// declaration.
	Signal string `json:"signal"`
	Span   Span   `json:"span"`
	// Fanout is the number of cell pins and output ports that the bit
	// with the most of them drives.
	Fanout int `json:"fanout"`
	// SlackNS, for a register, is the least slack at its data inputs,
	// without the time the register itself needs (LateRegister).
	SlackNS *float64 `json:"slack_ns,omitempty"`
}

// Hop is one step of a critical path. Type is nextpnr's: "clk-to-q",
// "source", "routing", "logic" or "setup".
type Hop struct {
	Type    string  `json:"type"`
	DelayNS float64 `json:"delay_ns"`
	From    Pin     `json:"from"`
	To      Pin     `json:"to"`
	// Net is the routed net of a routing hop.
	Net string `json:"net,omitempty"`
	// Object is the signal or process of the VHDL that the net or cell
	// was made for, by its path below the top ("u1.count"), when the
	// netlist says so (gohard.path).
	Object string `json:"object,omitempty"`
	// Signal is the path below the top of the VHDL signal that the net
	// of the hop, or its cell if it has none, is named after, or "".
	Signal string `json:"signal,omitempty"`
	// Spans are the VHDL places the hop comes from: those of the net,
	// else those of the driving cell. Approximate is set when they were
	// found by matching the net's name to a signal, not from the
	// netlist's source locations.
	Spans       []Span `json:"spans"`
	Approximate bool   `json:"approximate,omitempty"`
}

// Note is a diagnostic of the build that did not stop it.
type Note struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	// Span is the place in the VHDL, if there is one.
	Span *Span `json:"span,omitempty"`
}

// Pin is a cell port and the cell's place on the device grid.
type Pin struct {
	Cell string `json:"cell"`
	Port string `json:"port"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
}

// Span is a place in an input file, one-based, columns in bytes. The
// end is exclusive and zero when the tool gives only the start.
type Span struct {
	Path      string `json:"path"`
	Line      int    `json:"line"`
	Column    int    `json:"column"`
	EndLine   int    `json:"end_line,omitempty"`
	EndColumn int    `json:"end_column,omitempty"`
}

// Marshal is the canonical text of r.
func Marshal(r *Record) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(r); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Unmarshal reads a record and refuses one of another schema.
func Unmarshal(data []byte) (*Record, error) {
	var r Record
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.Schema != Schema {
		return nil, fmt.Errorf("record schema %d, want %d", r.Schema,
			Schema)
	}
	return &r, nil
}

func hash(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
