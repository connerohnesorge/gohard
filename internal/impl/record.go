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
}

// Input is one input file. A record is stale when an input no longer
// has this hash.
type Input struct {
	Path    string `json:"path"`
	Role    string `json:"role"`
	Library string `json:"library,omitempty"`
	SHA256  string `json:"sha256"`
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
}

// Path is the critical path between two clock events, such as
// "posedge clk" and "async".
type Path struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	DelayNS float64 `json:"delay_ns"`
	Hops    []Hop   `json:"hops"`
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
