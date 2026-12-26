// Package tracemap relates the signals of one trace to those of another
// trace or of a design: the name map of `gohard trace diff` (#76) and of
// `check --sim --replay` (#100), and the conversion of values between
// the types the two sides give a signal.
//
// # Map files
//
// A map file is UTF-8 text, one record per line, with the tokens of the
// trace format (package trace): separated by one space, and Go-quoted
// when they hold a space. Empty lines and lines that start with # are
// skipped.
//
//	map    = "gohard-map 1" NL {record NL}
//	record = "scope" SP path SP path          (FROM TO)
//	       | "name" SP path SP path [SP "slice" SP int SP dir SP int]
//	         [SP "approx"] {SP "code" SP value SP value}
//	       | "init" ...                       (as name; replay only)
//	       | "clock" SP path SP path [SP "falling"]
//	                                          (STREAM NET; replay only)
//	       | "edge" SP path                   (replay only)
//	       | "only"                           (replay only)
//
// "scope" moves every signal at or below FROM to TO; the longest FROM
// wins. "name" is the record of the trace format: the first signal is
// the renamed one (of a netlist, a probe or a recorded test bench), the
// second the signal it stands for, or with "slice" those elements of it.
// "code" gives the value of the second for a value of the first, as an
// FSM encoding needs. A "name" wins over a "scope".
package tracemap

import (
	"errors"
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Magic is the first line of a map file.
const Magic = "gohard-map 1"

// Map is a parsed map file.
type Map struct {
	Scopes []Scope
	Names  []Name
	// Clocks says which net of the design the sample clock of a stream
	// drives, when the stream does not have the net's name.
	Clocks []Clock
	// Edges are signals that change at the start of a step, before the
	// other inputs: the clocks, and the resets that go with them, of a
	// stream that is not itself a clock of the design.
	Edges []string
	// Only drops the default of a replay, every input port of the top.
	Only bool
}

// Scope renames the hierarchy level From, and all below it, to To.
type Scope struct{ From, To string }

// Name maps one signal.
type Name struct {
	trace.NameMap
	// Init makes a replay set the first value only: the net keeps it
	// until the design drives it.
	Init bool
}

// Clock makes the sample clock Stream drive Net.
type Clock struct {
	Stream, Net string
	Falling     bool // the samples are taken at falling edges
}

// Parse parses a map file.
func Parse(data []byte) (*Map, error) {
	m := &Map{}
	n := 0
	for l := range strings.Lines(string(data)) {
		n++
		l = strings.TrimRight(l, "\r\n")
		if n == 1 {
			if l != Magic {
				return nil, fmt.Errorf("the first line is not %q", Magic)
			}
			continue
		}
		if l == "" || l[0] == '#' {
			continue
		}
		if err := m.record(l); err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
	}
	if n == 0 {
		return nil, fmt.Errorf("the first line is not %q", Magic)
	}
	return m, nil
}

func (m *Map) record(l string) error {
	f, err := trace.SplitLine(l)
	if err != nil {
		return err
	}
	head, f := f[0], f[1:]
	paths := func(n int) error {
		if len(f) != n {
			return fmt.Errorf("%s needs %d paths", head, n)
		}
		for i := range f {
			if f[i] = Canon(f[i]); f[i] == "" {
				return errors.New("an empty path")
			}
		}
		return nil
	}
	switch head {
	case "scope":
		if err := paths(2); err != nil {
			return err
		}
		for _, s := range m.Scopes {
			if s.From == f[0] {
				return fmt.Errorf("scope %s is mapped twice", f[0])
			}
		}
		m.Scopes = append(m.Scopes, Scope{f[0], f[1]})
	case "name", "init":
		x, err := trace.ParseNameMap(f)
		if err != nil {
			return err
		}
		x.Signal, x.RTL = Canon(x.Signal), Canon(x.RTL)
		if x.Signal == "" || x.RTL == "" {
			return errors.New("an empty path")
		}
		seen := map[string]bool{}
		for _, c := range x.Codes {
			if seen[c.Value] {
				return fmt.Errorf("two codes for %s", c.Value)
			}
			seen[c.Value] = true
		}
		m.Names = append(m.Names, Name{x, head == "init"})
	case "clock":
		falling := len(f) == 3 && f[2] == "falling"
		if falling {
			f = f[:2]
		}
		if err := paths(2); err != nil {
			return err
		}
		m.Clocks = append(m.Clocks, Clock{f[0], f[1], falling})
	case "edge":
		if err := paths(1); err != nil {
			return err
		}
		m.Edges = append(m.Edges, f[0])
	case "only":
		if len(f) > 0 {
			return errors.New("only takes no arguments")
		}
		m.Only = true
	default:
		return fmt.Errorf("unknown record %q", head)
	}
	return nil
}

// Encode returns the map file of m.
func (m *Map) Encode() []byte {
	var b strings.Builder
	line := func(f ...string) {
		b.WriteString(strings.Join(f, " ") + "\n")
	}
	line(Magic)
	if m.Only {
		line("only")
	}
	for _, s := range m.Scopes {
		line("scope", trace.Token(s.From), trace.Token(s.To))
	}
	for _, c := range m.Clocks {
		f := []string{"clock", trace.Token(c.Stream), trace.Token(c.Net)}
		if c.Falling {
			f = append(f, "falling")
		}
		line(f...)
	}
	for _, e := range m.Edges {
		line("edge", trace.Token(e))
	}
	for i := range m.Names {
		s := m.Names[i].String()
		if m.Names[i].Init {
			s = "init" + strings.TrimPrefix(s, "name")
		}
		line(s)
	}
	return []byte(b.String())
}

// Path applies the scopes of m to the path p. A nil Map changes nothing.
func (m *Map) Path(p string) string {
	if m == nil {
		return p
	}
	best := -1
	for i, s := range m.Scopes {
		if trace.InScope(p, []string{s.From}) &&
			(best < 0 || len(s.From) > len(m.Scopes[best].From)) {
			best = i
		}
	}
	if best < 0 {
		return p
	}
	s := m.Scopes[best]
	return s.To + p[len(s.From):]
}

// Reverse returns m with the sides of its scopes swapped; names have a
// direction and stay.
func (m *Map) Reverse() *Map {
	r := *m
	r.Scopes = make([]Scope, len(m.Scopes))
	for i, s := range m.Scopes {
		r.Scopes[i] = Scope{s.To, s.From}
	}
	return &r
}

// Canon is the path p as traces write it: in lower case, but for
// extended identifiers.
func Canon(p string) string {
	if !strings.Contains(p, `\`) {
		return strings.ToLower(p)
	}
	f := trace.SplitPath(p)
	for i, s := range f {
		if !strings.HasPrefix(s, `\`) {
			f[i] = strings.ToLower(s)
		}
	}
	return strings.Join(f, ".")
}
