package trace

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Source is what recorded a trace (#73).
type Source uint8

// Trace sources.
const (
	// Sim is RTL simulation, the default; v1 traces have no other.
	Sim Source = iota
	// NetlistSim is a run of the synthesized or mapped design.
	NetlistSim
	// TimingSim is a run of the netlist with annotated delays.
	TimingSim
	// Formal is a counterexample or a cover witness.
	Formal
	// Hardware is an on-chip capture.
	Hardware
	// Replay is a simulation driven from a recorded trace (#100).
	Replay
)

var sourceNames = [...]string{
	Sim: "sim", NetlistSim: "netlist-sim", TimingSim: "timing-sim",
	Formal: "formal", Hardware: "hardware", Replay: "replay",
}

func (s Source) String() string {
	if int(s) < len(sourceNames) {
		return sourceNames[s]
	}
	return fmt.Sprintf("source(%d)", uint8(s))
}

// Input kinds.
const (
	InputSource  = "source"     // a VHDL source file
	InputIR      = "ir"         // the RTL IR of synthesis (#72)
	InputNetlist = "netlist"    // a mapped netlist
	InputCapture = "capture"    // a raw hardware capture
	InputJob     = "formal-job" // the job of a formal run (#85)
	InputTrace   = "trace"      // the replayed trace (#100)
	InputMap     = "map"        // the map of a replay (#100)
)

var inputKinds = []string{
	InputSource, InputIR, InputNetlist, InputCapture, InputJob,
	InputTrace, InputMap,
}

// Input is the hash of something a trace depends on.
type Input struct {
	Kind string // one of the Input constants
	Name string // a file or job name
	// SHA256 is the lower-case hex hash of its bytes (for a trace, its
	// Root).
	SHA256 string
}

// Stream is the sample clock of a sampled trace. Sample k is at time
// Offset + k*Period. A design with several clocks has one stream per
// clock, or one stream for a global tick clock; Signal.Stream says
// which stream a signal is sampled on.
type Stream struct {
	// Name is the path of the sample clock, or a name such as "tick".
	Name string
	// Period and Offset are in femtoseconds. A source without a
	// physical time (a formal engine) picks any Period: step k is
	// sample k whatever it is.
	Period, Offset Time
	// Trigger is the sample the capture triggered on, if Triggered.
	Trigger   uint64
	Triggered bool
}

// At returns the time of sample k.
func (s *Stream) At(k uint64) Time { return s.Offset + Time(k)*s.Period }

// Index returns the sample at time at; ok is false between samples.
func (s *Stream) Index(at Time) (k uint64, ok bool) {
	if at < s.Offset || s.Period == 0 ||
		(at-s.Offset)%s.Period != 0 {
		return 0, false
	}
	return uint64((at - s.Offset) / s.Period), true
}

// Verdict is what a formal trace shows about its property.
type Verdict uint8

// Verdicts.
const (
	Refuted Verdict = iota + 1 // a counterexample
	Covered                    // a cover witness
)

var verdictNames = [...]string{Refuted: "refuted", Covered: "covered"}

func (v Verdict) String() string {
	if int(v) < len(verdictNames) && verdictNames[v] != "" {
		return verdictNames[v]
	}
	return fmt.Sprintf("verdict(%d)", uint8(v))
}

// Property names the property a formal trace refutes or covers.
type Property struct {
	Verdict Verdict
	Name    string // hierarchical path of the directive
	Src     string // see Process.Src; "" when unknown
}

// NameMap relates a signal of the trace to the RTL signal it came from
// when synthesis renamed, split or re-encoded it (#75, #77).
type NameMap struct {
	Signal string // path of a signal of the trace
	RTL    string // path of the RTL signal
	// Left, Right and Downto are the elements of the RTL signal that
	// Signal holds, when Sliced.
	Left, Right int64
	Downto      bool
	Sliced      bool
	// Approx marks a map that is a best effort (a netlist mapped by
	// another tool).
	Approx bool
	// Codes give the RTL value of each encoded value of Signal, both
	// as FormatValue writes them; none when the encoding is the same.
	Codes []Code
}

// Code is one value of a re-encoded signal.
type Code struct{ Value, RTL string }

// Decode returns the RTL value text of the value text v.
func (m *NameMap) Decode(v string) (string, bool) {
	if len(m.Codes) == 0 {
		return v, true
	}
	i, ok := slices.BinarySearchFunc(m.Codes, v,
		func(c Code, v string) int { return cmp.Compare(c.Value, v) })
	if !ok {
		return "", false
	}
	return m.Codes[i].RTL, true
}

// Src is one source span of Process.Src or Property.Src.
type Src struct {
	File                       string
	Line, Col, EndLine, EndCol int // one-based, the end exclusive
}

func (s Src) String() string {
	return fmt.Sprintf("%s:%d.%d-%d.%d", s.File, s.Line, s.Col,
		s.EndLine, s.EndCol)
}

// ParseSrc parses a source reference: one or more spans in the form
// file:line.col-line.col, joined by '|' (the src attribute of Yosys,
// #72).
func ParseSrc(s string) ([]Src, error) {
	var out []Src
	var err error
	// A file name may hold a '|': only one after a whole span splits.
	for start, i := 0, 0; i <= len(s); i++ {
		if i < len(s) && s[i] != '|' {
			continue
		}
		var x Src
		if x, err = parseSpan(s[start:i]); err == nil {
			out = append(out, x)
			start = i + 1
		}
	}
	if err != nil {
		return nil, fmt.Errorf("source reference %q: %w", s, err)
	}
	return out, nil
}

func parseSpan(s string) (Src, error) {
	bad := errors.New("want file:line.col-line.col")
	c := strings.LastIndexByte(s, ':')
	if c <= 0 {
		return Src{}, bad
	}
	x := Src{File: s[:c]}
	from, to, ok := strings.Cut(s[c+1:], "-")
	if !ok || !point(from, &x.Line, &x.Col) ||
		!point(to, &x.EndLine, &x.EndCol) || x.String() != s {
		return Src{}, bad
	}
	return x, nil
}

func point(s string, line, col *int) bool {
	l, c, ok := strings.Cut(s, ".")
	var e1, e2 error
	*line, e1 = strconv.Atoi(l)
	*col, e2 = strconv.Atoi(c)
	return ok && e1 == nil && e2 == nil && *line > 0 && *col > 0
}

// Sampled reports whether h uses the sampled time model: every change
// is at a sample of its signal's stream, in delta 0. The other model
// is event time, femtoseconds and deltas.
func (h *Header) Sampled() bool { return len(h.Streams) > 0 }

func validSrc(s string) error {
	if s == "" {
		return nil
	}
	_, err := ParseSrc(s)
	return err
}

// needs lists the input kinds a source must name one of.
var needs = [...][]string{
	Sim: nil, NetlistSim: {InputIR, InputNetlist},
	TimingSim: {InputNetlist}, Formal: {InputJob},
	Hardware: {InputCapture}, Replay: {InputTrace, InputCapture},
}

// validate checks the #73 records of the header.
func (h *Header) validate() error {
	if int(h.Source) >= len(sourceNames) {
		return fmt.Errorf("bad source %d", h.Source)
	}
	for i, in := range h.Inputs {
		if !slices.Contains(inputKinds, in.Kind) {
			return fmt.Errorf("input %s: unknown kind %q", in.Name,
				in.Kind)
		}
		if err := validName("input", in.Name); err != nil {
			return err
		}
		b, err := hex.DecodeString(in.SHA256)
		if err != nil || len(b) != 32 ||
			strings.ToLower(in.SHA256) != in.SHA256 {
			return fmt.Errorf("input %s: bad sha256 %q", in.Name,
				in.SHA256)
		}
		if i > 0 && compareInputs(h.Inputs[i-1], in) >= 0 {
			return fmt.Errorf("input %s: inputs not sorted by kind "+
				"and name", in.Name)
		}
	}
	if want := needs[h.Source]; want != nil &&
		!slices.ContainsFunc(h.Inputs, func(in Input) bool {
			return slices.Contains(want, in.Kind)
		}) {
		return fmt.Errorf("a %s trace needs an input of kind %s",
			h.Source, strings.Join(want, " or "))
	}
	seen := map[string]bool{}
	for i := range h.Streams {
		s := &h.Streams[i]
		if err := validName("stream", s.Name); err != nil {
			return err
		}
		if seen[s.Name] {
			return fmt.Errorf("duplicate stream %s", s.Name)
		}
		seen[s.Name] = true
		if s.Period == 0 {
			return fmt.Errorf("stream %s: period 0", s.Name)
		}
		if s.Trigger != 0 && !s.Triggered {
			return fmt.Errorf("stream %s: a trigger sample without "+
				"a trigger", s.Name)
		}
	}
	switch h.Source {
	case Formal, Hardware:
		if !h.Sampled() {
			return fmt.Errorf("a %s trace needs a sample stream",
				h.Source)
		}
	}
	p := h.Property
	if (p != nil) != (h.Source == Formal) {
		return errors.New("a formal trace, and no other, names its " +
			"property")
	}
	if p == nil {
		return nil
	}
	if p.Verdict != Refuted && p.Verdict != Covered {
		return fmt.Errorf("bad verdict %d", p.Verdict)
	}
	if err := validName("property", p.Name); err != nil {
		return err
	}
	return validSrc(p.Src)
}

func compareInputs(a, b Input) int {
	return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
}

// validateNames checks the name map.
func (t *Trace) validateNames() error {
	for i := range t.Names {
		m := &t.Names[i]
		if i > 0 && compareNames(t.Names[i-1], *m) >= 0 {
			return fmt.Errorf("name %s: name maps not sorted by path",
				m.Signal)
		}
		if err := t.validateName(m); err != nil {
			return fmt.Errorf("name %s: %w", m.Signal, err)
		}
	}
	return nil
}

func compareNames(a, b NameMap) int {
	return cmp.Or(cmp.Compare(a.Signal, b.Signal),
		cmp.Compare(a.RTL, b.RTL))
}

func (t *Trace) validateName(m *NameMap) error {
	i, ok := slices.BinarySearchFunc(t.Signals, m.Signal,
		func(s Signal, p string) int { return cmp.Compare(s.Path, p) })
	if !ok {
		return errors.New("no such signal")
	}
	if err := validName("RTL signal", m.RTL); err != nil {
		return err
	}
	s := &t.Signals[i]
	ty := findType(t.Types, s.Type)
	if !m.Sliced {
		if m.Left != 0 || m.Right != 0 || m.Downto {
			return errors.New("a range without a slice")
		}
	} else if len(m.Codes) == 0 {
		n := 1
		if ty.Kind == Array {
			n = s.Len()
		}
		sl := Signal{Left: m.Left, Right: m.Right, Downto: m.Downto}
		if sl.Len() != n {
			return fmt.Errorf("a slice of %d elements for a signal "+
				"of %d", sl.Len(), n)
		}
	}
	for k, c := range m.Codes {
		if k > 0 && m.Codes[k-1].Value >= c.Value {
			return errors.New("codes not sorted by value")
		}
		if err := validName("RTL value", c.RTL); err != nil {
			return err
		}
		v, err := parseValue(ty, findType(t.Types, ty.Elem), c.Value)
		if err == nil {
			err = t.checkValue(s, v)
		}
		if err != nil {
			return fmt.Errorf("code %q: %w", c.Value, err)
		}
	}
	return nil
}
