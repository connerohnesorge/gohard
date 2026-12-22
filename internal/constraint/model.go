package constraint

import (
	"slices"
	"sort"
	"strings"
)

// Format is a constraint file format.
type Format uint8

// Formats.
const (
	FormatNone Format = iota
	PCF               // IceStorm, nextpnr-ice40
	LPF               // nextpnr-ecp5, Diamond
	CST               // nextpnr-himbaechel, Gowin EDA
	SDC               // every flow's timing constraints
	QSF               // Quartus settings (pin and I/O assignments)
	XDC               // Vivado, openXC7
	PDC               // Radiant, Libero
)

var formatNames = [...]string{"", "PCF", "LPF", "CST", "SDC", "QSF",
	"XDC", "PDC"}

// String returns the format's name, "PCF" for example.
func (f Format) String() string {
	if int(f) < len(formatNames) {
		return formatNames[f]
	}
	return ""
}

// Tcl reports a format that is a Tcl script.
func (f Format) Tcl() bool { return f >= SDC }

// Extensions are the file extensions FormatOf knows, sorted.
func Extensions() []string {
	return []string{".cst", ".lpf", ".pcf", ".pdc", ".qsf", ".sdc",
		".xdc"}
}

// FormatOf returns the format of a file by its extension, in any
// letter case, or FormatNone.
func FormatOf(path string) Format {
	i := strings.LastIndexByte(path, '.')
	if i < 0 {
		return FormatNone
	}
	ext := strings.ToUpper(path[i+1:])
	for f := PCF; f <= PDC; f++ {
		if formatNames[f] == ext {
			return f
		}
	}
	return FormatNone
}

// Span is a byte range of a file, End exclusive.
type Span struct{ Start, End int }

// Contains reports whether off is in the span or right after it.
func (s Span) Contains(off int) bool {
	return s.Start <= off && off <= s.End
}

// Name is a name in a file: a port, a pin or a value. Span covers the
// text alone, without quotes or braces, so a rename replaces it.
type Name struct {
	Text string
	Span
}

// Attr is one I/O attribute in the format's own spelling
// (IO_TYPE=LVCMOS33, -pullup yes, IOSTANDARD LVCMOS33).
type Attr struct{ Name, Value Name }

// Kind says what a constraint sets.
type Kind uint8

// Constraint kinds.
const (
	// Location puts a port on package pins.
	Location Kind = iota + 1
	// IO sets attributes of a port's buffer.
	IO
	// Clock gives the frequency of a port or net.
	Clock
	// Timing is another timing constraint that names a port.
	Timing
)

// Constraint is one statement about one port or net. A statement that
// names several ports gives one constraint for each.
type Constraint struct {
	Kind Kind
	// Span is the whole statement.
	Span Span
	// Port is the port as the file names it.
	Port Name
	// Net reports a statement about a net (set_frequency, FREQUENCY
	// NET, get_nets), which may be inside the design, so a name that
	// is no port is no mistake.
	Net bool
	// Pattern reports a name with wildcards (Tcl formats).
	Pattern bool
	// Quiet reports that the file asks for no unknown-port warning
	// (PCF -nowarn).
	Quiet bool
	// Dropped reports a statement that GoHard reads but nextpnr skips
	// because of how it is written; a Problem says why.
	Dropped bool
	// Pins are the package pins of a Location, two for a CST
	// differential pair.
	Pins  []Name
	Attrs []Attr
	// MHz is the frequency of a Clock, 0 when it is not written as a
	// number.
	MHz float64
	// ClockName is the -name of a clock, if any.
	ClockName string
}

// Problem is text the parser does not map to the model.
type Problem struct {
	Span
	// Refused reports text the format's tool stops at; otherwise it
	// skips the text.
	Refused bool
	// Tcl reports a Tcl command GoHard does not read, which is only
	// a hint: the tool may well read it.
	Tcl     bool
	Message string
}

// ItemKind classifies an Item.
type ItemKind uint8

// Item kinds.
const (
	// Trivia is white space, comments and separators.
	Trivia ItemKind = iota + 1
	// Statement is a statement in the model.
	Statement
	// Verbatim is a statement passed through untouched: it says
	// nothing about ports, pins or clocks, or GoHard does not know it.
	Verbatim
	// Invalid is text that is not a statement of the format.
	Invalid
)

// Item is one piece of a file's text.
type Item struct {
	Kind ItemKind
	Span
}

// File is a parsed constraint file. It is immutable.
type File struct {
	Path   string
	Format Format
	Text   string
	// Items tile Text: they are in order, do not overlap and leave no
	// gap, so their texts joined are the file.
	Items       []Item
	Constraints []Constraint
	Problems    []Problem

	lines []int  // offsets of line starts
	src   []byte // Text while a Tcl format is parsed
}

// Parse reads src as the given format. It accepts any input.
func Parse(path string, format Format, src []byte) *File {
	f := &File{Path: path, Format: format, Text: string(src),
		lines: []int{0}}
	for i, c := range src {
		if c == '\n' {
			f.lines = append(f.lines, i+1)
		}
	}
	switch format {
	case PCF:
		f.pcf()
	case LPF:
		f.lpf()
	case CST:
		f.cst()
	case SDC, QSF, XDC, PDC:
		f.tcl()
	default:
		f.item(Verbatim, 0, len(src))
	}
	f.item(Trivia, f.end(), len(src))
	for i := range f.Problems {
		p := &f.Problems[i]
		p.Message = f.bom(p.Span, p.Message)
	}
	return f
}

const bom = "\ufeff"

// bom adds the cause to a message about the start of a file that has a
// byte order mark, which nobody sees and no tool here skips.
func (f *File) bom(at Span, msg string) string {
	if !strings.HasPrefix(f.Text, bom) || at.Start > len(bom) {
		return msg
	}
	return strings.ReplaceAll(msg, bom, "") + "; the file starts with " +
		"a UTF-8 byte order mark (BOM), which is read as part of the " +
		"first word"
}

// end is where the next item starts.
func (f *File) end() int {
	if n := len(f.Items); n > 0 {
		return f.Items[n-1].End
	}
	return 0
}

// item appends the item of [start, end) after filling the gap since the
// last one with trivia.
func (f *File) item(k ItemKind, start, end int) {
	if from := f.end(); start > from {
		f.Items = append(f.Items, Item{Trivia, Span{from, start}})
	}
	if start < end {
		f.Items = append(f.Items, Item{k, Span{start, end}})
	}
}

func (f *File) problem(s Span, refused bool, msg string) {
	f.Problems = append(f.Problems, Problem{Span: s, Refused: refused,
		Message: msg})
}

// Position returns the one-based line and byte column of an offset.
func (f *File) Position(off int) (line, col int) {
	off = min(max(off, 0), len(f.Text))
	i := sort.SearchInts(f.lines, off+1) - 1
	return i + 1, off - f.lines[i] + 1
}

// Offset is the inverse of Position; it clamps to the line.
func (f *File) Offset(line, col int) int {
	if line < 1 {
		return 0
	}
	if line > len(f.lines) {
		return len(f.Text)
	}
	end := len(f.Text)
	if line < len(f.lines) {
		end = f.lines[line] - 1
	}
	return min(f.lines[line-1]+max(col, 1)-1, end)
}

// PortAt returns the constraint whose port name is at off.
func (f *File) PortAt(off int) (Constraint, bool) {
	for _, c := range f.Constraints {
		if c.Port.Text != "" && c.Port.Contains(off) {
			return c, true
		}
	}
	return Constraint{}, false
}

// PinAt returns the pin at off and its constraint.
func (f *File) PinAt(off int) (Constraint, Name, bool) {
	for _, c := range f.Constraints {
		for _, p := range c.Pins {
			if p.Contains(off) {
				return c, p, true
			}
		}
	}
	return Constraint{}, Name{}, false
}

// Edit replaces the text of one span.
type Edit struct {
	Span
	New string
}

// Apply returns text with the edits, which must not overlap, applied.
func Apply(text string, edits []Edit) string {
	es := slices.Clone(edits)
	slices.SortStableFunc(es, func(a, b Edit) int {
		return a.Start - b.Start
	})
	var b strings.Builder
	at := 0
	for _, e := range es {
		b.WriteString(text[at:e.Start])
		b.WriteString(e.New)
		at = e.End
	}
	b.WriteString(text[at:])
	return b.String()
}
