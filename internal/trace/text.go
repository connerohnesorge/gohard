package trace

import (
	"bytes"
	"errors"
	"fmt"
	"iter"
	"strconv"
	"strings"
)

// Magic is the first line of the canonical text form of a trace that
// uses nothing beyond v1 (#36); Magic2 is that of a trace with a record
// or a mark of #73.
const (
	Magic  = "gohard-trace 1"
	Magic2 = "gohard-trace 2"
)

// unobserved is the text of NotObserved: no std_ulogic character,
// literal or number.
const unobserved = "~"

// declVersion is the text version the header and declarations of t
// need.
func (t *Trace) declVersion() int {
	h := &t.Header
	if h.Source != Sim || len(h.Inputs) > 0 || h.Sampled() ||
		h.Property != nil || len(t.Names) > 0 {
		return 2
	}
	for i := range t.Processes {
		if t.Processes[i].Src != "" {
			return 2
		}
	}
	return 1
}

// version is the text version t needs.
func (t *Trace) version() int {
	if t.declVersion() == 2 {
		return 2
	}
	for i := range t.Changes {
		if c := &t.Changes[i]; c.DontCare || !c.Value.Observed() {
			return 2
		}
	}
	return 1
}

// Encode returns the canonical text form of t (see the package
// documentation for the grammar). t must be valid.
func Encode(t *Trace) []byte {
	b := t.appendDecls(nil, t.version())
	for e := range t.entries() {
		if e.IsEvent {
			b = appendEvent(b, &e.Event)
		} else {
			b = t.appendChange(b, &e.Change)
		}
	}
	return b
}

// Entry is one entry of a trace: a change or an event.
type Entry struct {
	IsEvent bool
	Change  Change
	Event   Event
}

// Pos returns the time and delta of e.
func (e *Entry) Pos() (Time, uint32) {
	if e.IsEvent {
		return e.Event.Time, e.Event.Delta
	}
	return e.Change.Time, e.Change.Delta
}

// entries yields the changes and events of t in canonical order. The
// entry is overwritten by the next one.
func (t *Trace) entries() iter.Seq[*Entry] {
	return func(yield func(*Entry) bool) {
		var e Entry
		ci, ei := 0, 0
		for ci < len(t.Changes) || ei < len(t.Events) {
			if ci < len(t.Changes) && (ei == len(t.Events) ||
				!eventFirst(&t.Events[ei], &t.Changes[ci])) {
				e = Entry{Change: t.Changes[ci]}
				ci++
			} else {
				e = Entry{IsEvent: true, Event: t.Events[ei]}
				ei++
			}
			if !yield(&e) {
				return
			}
		}
	}
}

// eventFirst reports whether e is written before c: entries go by
// (time, delta), changes before events.
func eventFirst(e *Event, c *Change) bool {
	if e.Time != c.Time {
		return e.Time < c.Time
	}
	return e.Delta < c.Delta
}

// appendDecls appends the text of t up to its first entry.
func (t *Trace) appendDecls(b []byte, version int) []byte {
	h := &t.Header
	if version == 1 {
		b = line(b, Magic)
	} else {
		b = line(b, Magic2)
	}
	b = line(b, "testbench", tok(h.Testbench))
	b = line(b, "end", utoa(uint64(h.End)))
	if h.NonReproducible {
		b = line(b, "reproducible", "no")
	}
	if h.Source != Sim {
		b = line(b, "source", h.Source.String())
	}
	if p := h.Property; p != nil {
		f := []string{p.Verdict.String(), tok(p.Name)}
		if p.Src != "" {
			f = append(f, tok(p.Src))
		}
		b = line(b, "property", f...)
	}
	for _, in := range h.Inputs {
		b = line(b, "input", in.Kind, tok(in.Name), in.SHA256)
	}
	for i, s := range h.Streams {
		f := []string{strconv.Itoa(i), tok(s.Name),
			utoa(uint64(s.Period)), utoa(uint64(s.Offset))}
		if s.Triggered {
			f = append(f, "trigger", utoa(s.Trigger))
		}
		b = line(b, "stream", f...)
	}
	b = t.appendTypes(b)
	for _, s := range t.Scopes {
		f := []string{tok(s.Path), s.Kind.String()}
		if s.Unit != "" {
			f = append(f, tok(s.Unit))
		}
		b = line(b, "scope", f...)
	}
	b = t.appendSignals(b)
	for i, p := range t.Processes {
		f := []string{strconv.Itoa(i + 1), tok(p.Path)}
		if p.Modeled {
			f = append(f, "modeled")
		}
		if p.Src != "" {
			f = append(f, "src", tok(p.Src))
		}
		b = line(b, "process", f...)
	}
	for i := range t.Names {
		b = append(append(b, t.Names[i].String()...), '\n')
	}
	return b
}

// String is the "name" record of m.
func (m *NameMap) String() string {
	f := []string{tok(m.Signal), tok(m.RTL)}
	if m.Sliced {
		f = append(append(f, "slice"), rng(m.Left, m.Right,
			m.Downto)...)
	}
	if m.Approx {
		f = append(f, "approx")
	}
	for _, c := range m.Codes {
		f = append(f, "code", tok(c.Value), tok(c.RTL))
	}
	return "name " + strings.Join(f, " ")
}

func rng(left, right int64, downto bool) []string {
	to := "to"
	if downto {
		to = "downto"
	}
	return []string{itoa(left), to, itoa(right)}
}

func (t *Trace) appendTypes(b []byte) []byte {
	for i := range t.Types {
		b = appendType(b, &t.Types[i])
	}
	return b
}

func (t *Trace) appendSignals(b []byte) []byte {
	for i := range t.Signals {
		s := &t.Signals[i]
		f := []string{tok(s.Path), tok(s.Type), s.Dir.String()}
		if t.SignalType(i).Kind == Array {
			f = append(f, rng(s.Left, s.Right, s.Downto)...)
		}
		if s.Stream != 0 {
			f = append(f, "stream", strconv.Itoa(s.Stream))
		}
		b = line(b, "signal", f...)
	}
	return b
}

func line(b []byte, head string, f ...string) []byte {
	b = append(b, head...)
	for _, s := range f {
		b = append(append(b, ' '), s...)
	}
	return append(b, '\n')
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

func utoa(n uint64) string { return strconv.FormatUint(n, 10) }

// tok writes s as one token: as is when it is printable ASCII without
// spaces and does not start with a double quote, else Go-quoted.
func tok(s string) string {
	if s == "" || s[0] == '"' {
		return strconv.Quote(s)
	}
	for i := range len(s) {
		if s[i] <= ' ' || s[i] > '~' {
			return strconv.Quote(s)
		}
	}
	return s
}

func appendType(b []byte, ty *Type) []byte {
	f := []string{tok(ty.Name), ty.Kind.String()}
	switch ty.Kind {
	case Enum:
		for _, l := range ty.Literals {
			f = append(f, tok(l))
		}
	case Integer:
		f = append(f, itoa(ty.Low), itoa(ty.High))
	case Physical:
		f = append(f, itoa(ty.Low), itoa(ty.High))
		for _, u := range ty.Units {
			f = append(f, tok(u.Name), itoa(u.Mult))
		}
	case Array:
		f = append(f, tok(ty.Elem))
	}
	return line(b, "type", f...)
}

func (t *Trace) appendChange(b []byte, c *Change) []byte {
	b = appendPos(b, c.Time, c.Delta)
	b = append(b, tok(t.Signals[c.Signal].Path)...)
	ty := t.SignalType(c.Signal)
	b = appendValue(append(b, ' '), ty, t.ElemType(ty), c.Value)
	return appendMarks(b, c.Process, c.Modeled, c.DontCare)
}

func appendPos(b []byte, at Time, delta uint32) []byte {
	b = append(strconv.AppendUint(b, uint64(at), 10), ' ')
	return append(strconv.AppendUint(b, uint64(delta), 10), ' ')
}

// appendMarks ends a change line after its value.
func appendMarks(b []byte, proc int, modeled, dontCare bool) []byte {
	b = appendProc(append(b, ' '), proc)
	if modeled {
		b = append(b, " modeled"...)
	}
	if dontCare {
		b = append(b, " dont-care"...)
	}
	return append(b, '\n')
}

func appendProc(b []byte, p int) []byte {
	if p == 0 {
		return append(b, '-')
	}
	return strconv.AppendInt(append(b, 'p'), int64(p), 10)
}

// FormatValue returns the canonical text of v as a value of ty (the
// same text the trace file uses), for hovers and messages.
func (t *Trace) FormatValue(ty *Type, v Value) string {
	return string(appendValue(nil, ty, t.ElemType(ty), v))
}

// appendValue appends the text of v, a value of ty with element type
// et (nil for a scalar).
func appendValue(b []byte, ty, et *Type, v Value) []byte {
	if !v.Observed() {
		return append(b, unobserved...)
	}
	switch ty.Kind {
	case Logic:
		return append(b, v.Logic())
	case Enum:
		return append(b, tok(ty.Literals[v.Int])...)
	case Integer, Physical:
		return strconv.AppendInt(b, v.Int, 10)
	case Real:
		return strconv.AppendFloat(b, v.Real, 'g', -1, 64)
	}
	if et.Kind == Logic {
		if len(v.Elems) == 0 {
			return append(b, `""`...)
		}
		for _, e := range v.Elems {
			b = append(b, e.Logic())
		}
		return b
	}
	b = append(b, '[')
	for _, e := range v.Elems {
		b = appendValue(append(b, ' '), et, nil, e)
	}
	return append(b, " ]"...)
}

func appendEvent(b []byte, e *Event) []byte {
	b = append(appendPos(b, e.Time, e.Delta), "! "...)
	b = append(append(b, e.Kind.String()...), ' ')
	b = append(append(b, e.Severity.String()...), ' ')
	b = append(b, tok(e.File+":"+strconv.Itoa(e.Line))...)
	b = appendProc(append(b, ' '), e.Process)
	b = strconv.AppendQuote(append(b, ' '), e.Message)
	return append(b, '\n')
}

// Decode parses the canonical text form. It accepts only canonical
// input: Encode(Decode(data)) is data, byte for byte. Errors name the
// line.
func Decode(data []byte) (*Trace, error) {
	if bytes.HasPrefix(data, []byte(MagicChunked+"\n")) {
		return nil, errors.New("line 1: a chunked trace: its entries " +
			"are in the " + ObjectsDir + " folder next to it")
	}
	t, _, err := decode(data)
	if err != nil {
		return nil, err
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if back := Encode(t); !bytes.Equal(back, data) {
		n := firstDiff(data, back)
		return nil, fmt.Errorf("line %d: not in canonical form", n)
	}
	return t, nil
}

// firstDiff returns the one-based line of the first difference of a and
// b.
func firstDiff(a, b []byte) int {
	n := 1
	for i := 0; i < len(a) && i < len(b) && a[i] == b[i]; i++ {
		if a[i] == '\n' {
			n++
		}
	}
	return n
}

// FirstDiff returns the one-based line number and the two lines where
// canonical traces a and b first differ, for golden mismatches (#36: CI
// shows the first differing line). ok is false when they are equal.
func FirstDiff(a, b []byte) (n int, la, lb string, ok bool) {
	if bytes.Equal(a, b) {
		return 0, "", "", false
	}
	n = firstDiff(a, b)
	return n, nthLine(a, n), nthLine(b, n), true
}

func nthLine(data []byte, n int) string {
	for range n - 1 {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			return ""
		}
		data = data[i+1:]
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		data = data[:i]
	}
	return string(data)
}

type parser struct {
	t    *Trace
	line int
	f    []string // tokens of the current line
	k    int      // next token
}

func (p *parser) errf(format string, args ...any) error {
	return fmt.Errorf("line %d: %s", p.line, fmt.Sprintf(format, args...))
}

// decode parses data and returns the version its first line names.
func decode(data []byte) (*Trace, int, error) {
	if len(data) == 0 || data[len(data)-1] != '\n' {
		return nil, 0, errors.New("line 1: not a gohard trace " +
			"(missing final newline)")
	}
	lines := strings.Split(string(data[:len(data)-1]), "\n")
	p := &parser{t: &Trace{}}
	var version int
	switch n, ok := strings.CutPrefix(lines[0], "gohard-trace "); {
	case lines[0] == Magic:
		version = 1
	case lines[0] == Magic2:
		version = 2
	case ok:
		return nil, 0, fmt.Errorf("line 1: trace format %s is not one "+
			"this gohard reads (1 or 2)", n)
	default:
		return nil, 0, errors.New("line 1: not a gohard trace (want " +
			strconv.Quote(Magic2) + ")")
	}
	const heads = 2 // testbench and end
	if len(lines) < 1+heads {
		return nil, 0, fmt.Errorf("line %d: missing header",
			len(lines)+1)
	}
	section := 0
	for i, l := range lines[1:] {
		if err := p.split(i+2, l); err != nil {
			return nil, 0, err
		}
		if want := []string{"testbench", "end"}; i < heads &&
			p.f[0] != want[i] {
			return nil, 0, p.errf("want %s", want[i])
		}
		want, ok := sections[p.f[0]]
		if !ok {
			want = entrySection
		}
		if want < section || i >= heads && want < heads {
			return nil, 0, p.errf("%s after a later section", p.f[0])
		}
		section = want
		if want == entrySection && p.t.types == nil {
			p.t.index() // the declarations are complete
		}
		if err := p.record(want); err != nil {
			return nil, 0, err
		}
		if p.k != len(p.f) {
			return nil, 0, p.errf("unexpected %s", p.f[p.k])
		}
	}
	return p.t, version, nil
}

// sections orders the records by their first token; any other token
// starts an entry.
var sections = map[string]int{
	"testbench": 0, "end": 1, "reproducible": 2, "source": 3,
	"property": 4, "input": 5, "stream": 6, "type": 7, "scope": 8,
	"signal": 9, "process": 10, "name": 11,
}

const entrySection = 12

// split makes l, line n, the current line.
func (p *parser) split(n int, l string) error {
	p.line = n
	f, err := split(l)
	if err != nil {
		return p.errf("%v", err)
	}
	if len(f) == 0 {
		return p.errf("empty line")
	}
	p.f, p.k = f, 1
	return nil
}

// record parses the current line, of the given section.
func (p *parser) record(section int) error {
	if section >= 2 && section <= 6 {
		return p.headRecord(p.f[0])
	}
	switch section {
	case 0, 1:
		return p.header(section)
	case 11:
		return p.name()
	case entrySection:
		p.k = 0
		return p.entry()
	}
	return p.decl(p.f[0])
}

// headRecord parses an optional header record.
func (p *parser) headRecord(head string) error {
	h := &p.t.Header
	switch head {
	case "reproducible":
		if h.NonReproducible || len(p.f) != 2 || p.f[1] != "no" {
			return p.errf("want reproducible no")
		}
		h.NonReproducible = true
		p.k = 2
	case "source":
		s, err := p.next()
		if err != nil {
			return err
		}
		src, ok := lookupName[Source](sourceNames[:], s)
		if !ok {
			return p.errf("unknown source %s", s)
		}
		h.Source = src
	case "property":
		if h.Property != nil {
			return p.errf("a second property")
		}
		vs, err := p.next()
		if err != nil {
			return err
		}
		v, ok := lookupName[Verdict](verdictNames[:], vs)
		if !ok {
			return p.errf("unknown verdict %s", vs)
		}
		h.Property = &Property{Verdict: v}
		if h.Property.Name, err = p.next(); err != nil {
			return err
		}
		if p.more() {
			h.Property.Src, _ = p.next()
		}
	case "input":
		if len(p.f) != 4 {
			return p.errf("want input KIND NAME SHA256")
		}
		h.Inputs = append(h.Inputs, Input{Kind: p.f[1], Name: p.f[2],
			SHA256: p.f[3]})
		p.k = 4
	case "stream":
		return p.stream()
	}
	return nil
}

func (p *parser) stream() error {
	h := &p.t.Header
	id, err := p.int(64)
	if err != nil {
		return err
	}
	if id != int64(len(h.Streams)) {
		return p.errf("stream %d out of sequence", id)
	}
	var s Stream
	if s.Name, err = p.next(); err != nil {
		return err
	}
	period, err := p.uint(64)
	if err != nil {
		return err
	}
	offset, err := p.uint(64)
	if err != nil {
		return err
	}
	s.Period, s.Offset = Time(period), Time(offset)
	if p.mark("trigger") {
		s.Triggered = true
		if s.Trigger, err = p.uint(64); err != nil {
			return err
		}
	}
	h.Streams = append(h.Streams, s)
	return nil
}

// mark skips the token s if it is next.
func (p *parser) mark(s string) bool {
	if !p.more() || p.f[p.k] != s {
		return false
	}
	p.k++
	return true
}

// ranges parses LEFT to|downto RIGHT.
func (p *parser) ranges(left, right *int64, downto *bool) error {
	var err error
	if *left, err = p.int(64); err != nil {
		return err
	}
	to, err := p.next()
	if err != nil {
		return err
	}
	if to != "to" && to != "downto" {
		return p.errf("want to or downto, not %s", to)
	}
	*downto = to == "downto"
	*right, err = p.int(64)
	return err
}

func (p *parser) name() error {
	m, err := p.nameMap()
	p.t.Names = append(p.t.Names, m)
	return err
}

// ParseNameMap parses the tokens of a "name" record after its first one
// (SplitLine), as a map file has it.
func ParseNameMap(f []string) (NameMap, error) {
	p := parser{f: f}
	m, err := p.nameMap()
	if err == nil && p.more() {
		err = p.errf("unexpected %s", p.f[p.k])
	}
	if err != nil {
		_, msg, _ := strings.Cut(err.Error(), ": ")
		return m, errors.New(msg)
	}
	return m, nil
}

// SplitLine splits a line of the canonical text into its tokens.
func SplitLine(l string) ([]string, error) { return split(l) }

// Token writes s as one token of the canonical text.
func Token(s string) string { return tok(s) }

func (p *parser) nameMap() (NameMap, error) {
	var m NameMap
	var err error
	if m.Signal, err = p.next(); err != nil {
		return m, err
	}
	if m.RTL, err = p.next(); err != nil {
		return m, err
	}
	if p.mark("slice") {
		m.Sliced = true
		if err := p.ranges(&m.Left, &m.Right, &m.Downto); err != nil {
			return m, err
		}
	}
	m.Approx = p.mark("approx")
	for p.mark("code") {
		var c Code
		if c.Value, err = p.next(); err != nil {
			return m, err
		}
		if c.RTL, err = p.next(); err != nil {
			return m, err
		}
		m.Codes = append(m.Codes, c)
	}
	return m, nil
}

func (p *parser) next() (string, error) {
	if p.k >= len(p.f) {
		return "", p.errf("unexpected end of line")
	}
	s := p.f[p.k]
	p.k++
	return s, nil
}

func (p *parser) more() bool { return p.k < len(p.f) }

func (p *parser) int(bits int) (int64, error) {
	s, err := p.next()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseInt(s, 10, bits)
	if err != nil {
		return 0, p.errf("bad integer %s", s)
	}
	return n, nil
}

func (p *parser) uint(bits int) (uint64, error) {
	s, err := p.next()
	if err != nil {
		return 0, err
	}
	n, err := strconv.ParseUint(s, 10, bits)
	if err != nil {
		return 0, p.errf("bad number %s", s)
	}
	return n, nil
}

func (p *parser) header(i int) error {
	var err error
	switch i {
	case 0:
		p.t.Header.Testbench, err = p.next()
	case 1:
		var n uint64
		n, err = p.uint(64)
		p.t.Header.End = Time(n)
	}
	return err
}

func lookupName[T ~uint8](names []string, s string) (T, bool) {
	for i, n := range names {
		if n != "" && n == s {
			return T(i), true
		}
	}
	return 0, false
}

func (p *parser) decl(head string) error {
	switch head {
	case "type":
		return p.typ()
	case "scope":
		path, err := p.next()
		if err != nil {
			return err
		}
		ks, err := p.next()
		if err != nil {
			return err
		}
		k, ok := lookupName[ScopeKind](scopeNames[:], ks)
		if !ok {
			return p.errf("unknown scope kind %s", ks)
		}
		s := Scope{Path: path, Kind: k}
		if p.more() {
			s.Unit, _ = p.next()
		}
		p.t.Scopes = append(p.t.Scopes, s)
	case "signal":
		return p.signal()
	case "process":
		id, err := p.int(64)
		if err != nil {
			return err
		}
		if id != int64(len(p.t.Processes)+1) {
			return p.errf("process %d out of sequence", id)
		}
		path, err := p.next()
		if err != nil {
			return err
		}
		pr := Process{Path: path}
		pr.Modeled = p.mark("modeled")
		if p.mark("src") {
			if pr.Src, err = p.next(); err != nil {
				return err
			}
		}
		p.t.Processes = append(p.t.Processes, pr)
	}
	return nil
}

func (p *parser) typ() error {
	name, err := p.next()
	if err != nil {
		return err
	}
	ks, err := p.next()
	if err != nil {
		return err
	}
	k, ok := lookupName[Kind](kindNames[:], ks)
	if !ok {
		return p.errf("unknown type kind %s", ks)
	}
	ty := Type{Name: name, Kind: k}
	switch k {
	case Enum:
		for p.more() {
			l, _ := p.next()
			ty.Literals = append(ty.Literals, l)
		}
	case Integer, Physical:
		if ty.Low, err = p.int(64); err != nil {
			return err
		}
		if ty.High, err = p.int(64); err != nil {
			return err
		}
		for k == Physical && p.more() {
			u, _ := p.next()
			m, err := p.int(64)
			if err != nil {
				return err
			}
			ty.Units = append(ty.Units, Unit{Name: u, Mult: m})
		}
	case Array:
		if ty.Elem, err = p.next(); err != nil {
			return err
		}
	}
	p.t.Types = append(p.t.Types, ty)
	return nil
}

func (p *parser) signal() error {
	path, err := p.next()
	if err != nil {
		return err
	}
	ty, err := p.next()
	if err != nil {
		return err
	}
	ds, err := p.next()
	if err != nil {
		return err
	}
	d, ok := lookupName[Dir](dirNames[:], ds)
	if !ok {
		return p.errf("unknown mode %s", ds)
	}
	s := Signal{Path: path, Type: ty, Dir: d}
	if p.more() && p.f[p.k] != "stream" {
		if err := p.ranges(&s.Left, &s.Right, &s.Downto); err != nil {
			return err
		}
	}
	if p.mark("stream") {
		n, err := p.int(32)
		if err != nil {
			return err
		}
		s.Stream = int(n)
	}
	p.t.Signals = append(p.t.Signals, s)
	return nil
}

func (p *parser) entry() error {
	at, err := p.uint(64)
	if err != nil {
		return err
	}
	delta, err := p.uint(32)
	if err != nil {
		return err
	}
	what, err := p.next()
	if err != nil {
		return err
	}
	if what == "!" {
		return p.event(Time(at), uint32(delta))
	}
	i, ok := p.t.Lookup(what)
	if !ok {
		return p.errf("unknown signal %s", what)
	}
	c := Change{Time: Time(at), Delta: uint32(delta), Signal: i}
	ty, ok := p.t.Type(p.t.Signals[i].Type)
	if !ok {
		return p.errf("signal %s has unknown type", what)
	}
	if c.Value, err = p.value(ty, p.t.ElemType(ty)); err != nil {
		return err
	}
	if c.Process, err = p.proc(); err != nil {
		return err
	}
	c.Modeled = p.mark("modeled")
	c.DontCare = p.mark("dont-care")
	p.t.Changes = append(p.t.Changes, c)
	return nil
}

func (p *parser) proc() (int, error) {
	s, err := p.next()
	if err != nil {
		return 0, err
	}
	if s == "-" {
		return 0, nil
	}
	n, err := strconv.Atoi(strings.TrimPrefix(s, "p"))
	if err != nil || s[0] != 'p' || n < 1 {
		return 0, p.errf("bad process %s", s)
	}
	return n, nil
}

// ValueText writes v, a value of type ty whose element type is et (nil
// for a scalar), as a native trace does.
func ValueText(ty, et *Type, v Value) string {
	return string(appendValue(nil, ty, et, v))
}

// ParseValue parses a ValueText.
func ParseValue(ty, et *Type, s string) (Value, error) {
	return parseValue(ty, et, s)
}

// ParseValue parses the text FormatValue gives a value of ty.
func (t *Trace) ParseValue(ty *Type, s string) (Value, error) {
	return parseValue(ty, t.ElemType(ty), s)
}

// parseValue parses the text FormatValue writes for a value of ty with
// element type et.
func parseValue(ty, et *Type, s string) (Value, error) {
	p := &parser{line: 1}
	if err := p.split(1, s); err != nil {
		return Value{}, errors.New("bad value")
	}
	p.k = 0
	v, err := p.value(ty, et)
	if err == nil && (p.more() ||
		string(appendValue(nil, ty, et, v)) != s) {
		err = errors.New("bad value")
	}
	return v, err
}

func (p *parser) value(ty, et *Type) (Value, error) {
	if p.mark(unobserved) {
		return NotObserved, nil
	}
	switch ty.Kind {
	case Logic:
		s, err := p.next()
		if err != nil {
			return Value{}, err
		}
		i := strings.Index(LogicChars, s)
		if len(s) != 1 || i < 0 {
			return Value{}, p.errf("bad std_ulogic value %s", s)
		}
		return Value{Int: int64(i)}, nil
	case Enum:
		s, err := p.next()
		if err != nil {
			return Value{}, err
		}
		for i, l := range ty.Literals {
			if l == s {
				return Value{Int: int64(i)}, nil
			}
		}
		return Value{}, p.errf("%s is not a literal of %s", s, ty.Name)
	case Integer, Physical:
		n, err := p.int(64)
		return Value{Int: n}, err
	case Real:
		s, err := p.next()
		if err != nil {
			return Value{}, err
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil && !errors.Is(err, strconv.ErrRange) {
			return Value{}, p.errf("bad real %s", s)
		}
		return Value{Real: f}, nil
	}
	if et == nil || et.Kind == Array {
		return Value{}, p.errf("bad element type %s", ty.Elem)
	}
	if et.Kind == Logic {
		s, err := p.next()
		if err != nil {
			return Value{}, err
		}
		v := Value{Elems: make([]Value, len(s))}
		for i := range len(s) {
			k := strings.IndexByte(LogicChars, s[i])
			if k < 0 {
				return Value{}, p.errf("bad std_ulogic value %q", s[i])
			}
			v.Elems[i] = Value{Int: int64(k)}
		}
		return v, nil
	}
	if s, err := p.next(); err != nil || s != "[" {
		return Value{}, p.errf("want [ to start an array value")
	}
	v := Value{Elems: []Value{}}
	for {
		if !p.more() {
			return Value{}, p.errf("unterminated array value")
		}
		if p.f[p.k] == "]" {
			p.k++
			return v, nil
		}
		e, err := p.value(et, nil)
		if err != nil {
			return Value{}, err
		}
		v.Elems = append(v.Elems, e)
	}
}

func (p *parser) event(at Time, delta uint32) error {
	e := Event{Time: at, Delta: delta}
	ks, err := p.next()
	if err != nil {
		return err
	}
	k, ok := lookupName[EventKind](eventNames[:], ks)
	if !ok {
		return p.errf("unknown event kind %s", ks)
	}
	e.Kind = k
	ss, err := p.next()
	if err != nil {
		return err
	}
	sev, ok := lookupName[Severity](severityNames[:], ss)
	if !ok {
		return p.errf("unknown severity %s", ss)
	}
	e.Severity = sev
	loc, err := p.next()
	if err != nil {
		return err
	}
	before, after, ok := strings.CutLast(loc, ":")
	if !ok {
		return p.errf("want FILE:LINE, not %s", loc)
	}
	e.File = before
	if e.Line, err = strconv.Atoi(after); err != nil {
		return p.errf("bad line in %s", loc)
	}
	if e.Process, err = p.proc(); err != nil {
		return err
	}
	msg, err := p.next()
	if err != nil {
		return err
	}
	e.Message = msg
	p.t.Events = append(p.t.Events, e)
	return nil
}

// split splits a line into tokens: runs of non-space bytes, or
// Go-quoted strings (which are unquoted). Tokens are separated by one
// space.
func split(l string) ([]string, error) {
	var f []string
	for l != "" {
		if l[0] == '"' {
			q, err := strconv.QuotedPrefix(l)
			if err != nil {
				return nil, errors.New("bad quoted string")
			}
			s, _ := strconv.Unquote(q)
			f = append(f, s)
			l = l[len(q):]
		} else {
			i := strings.IndexByte(l, ' ')
			if i < 0 {
				i = len(l)
			}
			f = append(f, l[:i])
			l = l[i:]
		}
		if l == "" {
			break
		}
		if l[0] != ' ' || len(l) == 1 {
			return nil, errors.New("tokens must be separated by " +
				"one space")
		}
		l = l[1:]
	}
	return f, nil
}
