package rtl

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
)

// Magic is the first line of the canonical text form.
const Magic = "gohard-rtl 1"

// Encode returns the canonical text form of d (grammar in
// docs/rtl-ir.md). It sorts everything that has no order of its own by
// name and writes no IDs, so two designs that differ only in the order
// they were built in have the same text. d must be valid.
func Encode(d *Design) []byte {
	e := encoder{files: make([]int, len(d.Files)+1)}
	e.line(Magic)
	order := sorted(len(d.Files), func(i, j int) int {
		return strings.Compare(d.Files[i].Path, d.Files[j].Path)
	})
	for n, i := range order {
		e.files[i+1] = n + 1
		f := []string{"file", tok(d.Files[i].Path)}
		if d.Files[i].Hash != "" {
			f = append(f, tok(d.Files[i].Hash))
		}
		e.line(f...)
	}
	for _, i := range sorted(len(d.Types), func(i, j int) int {
		return strings.Compare(d.Types[i].Name, d.Types[j].Name)
	}) {
		e.typ(&d.Types[i])
	}
	if d.Top != "" {
		e.line("top", tok(d.Top))
	}
	for _, i := range sorted(len(d.Modules), func(i, j int) int {
		return strings.Compare(d.Modules[i].Name, d.Modules[j].Name)
	}) {
		e.module(d.Modules[i])
	}
	return e.b.Bytes()
}

// sorted returns 0..n-1 stably sorted by compare on indices.
func sorted(n int, compare func(i, j int) int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	slices.SortStableFunc(out, compare)
	return out
}

// records writes n records sorted by name and, if names are equal, by
// their text, so that the order they were added in does not show.
func (e *encoder) records(n int, name func(i int) string, write func(i int)) {
	text := make([]string, n)
	start := e.b.Len()
	for i := range text {
		write(i)
		text[i] = string(e.b.Bytes()[start:])
		e.b.Truncate(start)
	}
	for _, i := range sorted(n, func(i, j int) int {
		return cmp.Or(strings.Compare(name(i), name(j)),
			strings.Compare(text[i], text[j]))
	}) {
		e.b.WriteString(text[i])
	}
}

func shortHash(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:4])
}

type encoder struct {
	b     bytes.Buffer
	files []int // canonical number per FileID
	m     *Module
}

func (e *encoder) line(f ...string) {
	for i, s := range f {
		if i > 0 {
			e.b.WriteByte(' ')
		}
		e.b.WriteString(s)
	}
	e.b.WriteByte('\n')
}

// bare reports whether s can be written without quotes. A name starting
// with a digit would read as a constant or number.
func bare(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c <= ' ' || c > '~' || strings.IndexByte("\"',{}[]=@|`", c) >= 0 {
			return false
		}
	}
	return true
}

func tok(s string) string {
	if bare(s) {
		return s
	}
	return strconv.QuoteToASCII(s)
}

func (c Const) text() string {
	return itoa(len(c)) + "'" + string(c)
}

func (e *encoder) sig(s Sig) string {
	s = s.Norm()
	part := func(c Chunk) string {
		if c.Net == 0 {
			return c.Const.text()
		}
		n := &e.m.Nets[c.Net]
		switch {
		case c.Lo == 0 && c.Width == n.Width:
			return tok(n.Name)
		case c.Width == 1:
			return tok(n.Name) + "[" + itoa(c.Lo) + "]"
		}
		return tok(n.Name) + "[" + itoa(c.Lo+c.Width-1) + ":" +
			itoa(c.Lo) + "]"
	}
	if len(s) == 1 {
		return part(s[0])
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, v := range slices.Backward(s) {
		b.WriteString(part(v))
		if i > 0 {
			b.WriteByte(',')
		}
	}
	b.WriteByte('}')
	return b.String()
}

// srcs appends the origins to f.
func (e *encoder) srcs(f []string, srcs []Span) []string {
	if len(srcs) == 0 {
		return f
	}
	p := make([]string, len(srcs))
	for i, s := range srcs {
		id := 0
		if int(s.File) < len(e.files) {
			id = e.files[s.File]
		}
		p[i] = itoa(id) + ":" + itoa(s.Start) + "-" + itoa(s.End)
	}
	return append(f, "@"+strings.Join(p, "|"))
}

func (e *encoder) attrs(attrs []Attr) {
	for _, a := range attrs {
		e.line("  attr", tok(a.Key), strconv.QuoteToASCII(a.Value))
	}
}

func (e *encoder) param(head string, p Param) {
	v := itoa64(p.Int)
	switch p.Kind {
	case ParamBits:
		v = p.Bits.text()
	case ParamText:
		v = strconv.QuoteToASCII(p.Text)
	}
	e.line(head, tok(p.Name), v)
}

func itoa64(v int64) string { return strconv.FormatInt(v, 10) }

func (e *encoder) typ(t *Type) {
	f := []string{"type", tok(t.Name), t.Kind.String(), itoa(t.Width)}
	switch t.Kind {
	case EnumType:
		for _, l := range t.Literals {
			f = append(f, tok(l.Name)+"="+l.Code.text())
		}
	case IntType:
		f = append(f, itoa64(t.Low), itoa64(t.High))
	case ArrayType:
		dir := "to"
		if t.Downto {
			dir = "downto"
		}
		f = append(f, itoa64(t.Left), dir, itoa64(t.Right), tok(t.Elem))
	case RecordType:
		for _, x := range t.Fields {
			f = append(f, tok(x.Name)+"="+tok(x.Type))
		}
	}
	e.line(f...)
}

var typeNames = [...]string{"logic", "bit", "enum", "int", "array", "record"}

func (k TypeKind) String() string {
	if int(k) >= len(typeNames) {
		return "?"
	}
	return typeNames[k]
}

var moduleNames = [...]string{"logic", "blackbox", "primitive"}

func (k ModuleKind) String() string {
	if int(k) >= len(moduleNames) {
		return "?"
	}
	return moduleNames[k]
}

func (e *encoder) module(m *Module) {
	e.m = m
	e.line(e.srcs([]string{
		"module", tok(m.Name), m.Kind.String(), tok(m.Library),
		tok(m.Entity), tok(m.Arch),
	}, m.Srcs)...)
	e.attrs(m.Attrs)
	for _, p := range m.Generics {
		e.param("generic", p)
	}
	nets := sorted(len(m.Nets), func(i, j int) int {
		return strings.Compare(m.Nets[i].Name, m.Nets[j].Name)
	})
	for _, i := range nets {
		n := &m.Nets[i]
		if n.Name == "" {
			continue
		}
		f := []string{"net", tok(n.Name), itoa(n.Width)}
		if n.Tri {
			f = append(f, "tri")
		}
		if n.Type != "" {
			f = append(f, "type="+tok(n.Type))
		}
		e.line(e.srcs(f, n.Srcs)...)
		e.attrs(n.Attrs)
	}
	for _, p := range m.Ports {
		e.line("port", p.Dir.String(), tok(m.Nets[p.Net].Name))
	}
	for _, i := range nets {
		if n := &m.Nets[i]; n.Name != "" && len(n.Assign) > 0 {
			e.line("assign", tok(n.Name), e.sig(n.Assign))
		}
	}
	e.records(len(m.Aliases), func(i int) string {
		return m.Aliases[i].Path
	}, func(i int) {
		a := &m.Aliases[i]
		f := []string{"alias", tok(a.Path), e.sig(a.Sig)}
		if a.Type != "" {
			f = append(f, "type="+tok(a.Type))
		}
		e.line(e.srcs(f, a.Srcs)...)
		e.attrs(a.Attrs)
	})
	for _, i := range sorted(len(m.Cells), func(i, j int) int {
		return strings.Compare(m.Cells[i].Name, m.Cells[j].Name)
	}) {
		if c := &m.Cells[i]; c.Name != "" {
			e.cell(c)
		}
	}
	// No kind contains the separator.
	e.records(len(m.Notes), func(i int) string {
		return m.Notes[i].Kind + "\x00" + m.Notes[i].Subject
	}, func(i int) {
		n := &m.Notes[i]
		e.line(e.srcs(
			[]string{"note", tok(n.Kind), tok(n.Subject)}, n.Srcs)...)
		e.attrs(n.Attrs)
	})
	e.line("end")
}

// fields collects the key=value fields of one line.
type fields struct {
	e *encoder
	f []string
}

func (f *fields) sig(key string, s Sig) {
	if len(s) > 0 {
		f.f = append(f.f, key+"="+f.e.sig(s))
	}
}

func (f *fields) edge(key string, neg bool, s Sig) {
	if neg {
		key += "n"
	}
	f.sig(key, s)
}

func (f *fields) konst(key string, c Const) {
	if c != "" {
		f.f = append(f.f, key+"="+c.text())
	}
}

func (f *fields) net(key string, id NetID) {
	if id != 0 {
		f.f = append(f.f, key+"="+tok(f.e.m.Nets[id].Name))
	}
}

func (f *fields) flag(name string, on bool) {
	if on {
		f.f = append(f.f, name)
	}
}

func (f *fields) end(srcs []Span) { f.e.line(f.e.srcs(f.f, srcs)...) }

func (e *encoder) cell(c *Cell) {
	f := fields{e, []string{"cell", c.Kind.String(), tok(c.Name)}}
	f.flag("signed", c.Signed)
	f.flag("sub", c.Sub)
	f.sig("a", c.A)
	f.sig("b", c.B)
	f.sig("c", c.C)
	f.sig("s", c.S)
	f.sig("bus", c.Bus)
	if r := c.Reg; r != nil {
		f.edge("clk", r.ClockNeg, r.Clock)
		f.sig("d", r.D)
		f.sig("en", r.En)
		switch r.Reset {
		case ResetAsync:
			f.edge("arst", r.RstLow, r.Rst)
		case ResetSync:
			f.edge("srst", r.RstLow, r.Rst)
		case ResetLoad:
			f.edge("aload", r.RstLow, r.Rst)
		}
		f.konst("value", r.Value)
		f.sig("load", r.Load)
		f.flag("gated", r.EnGatesReset)
		f.konst("init", r.Init)
		if r.InitFrom != InitNone {
			f.f = append(f.f, "from="+r.InitFrom.String())
		}
	}
	if m := c.Mem; m != nil {
		f.f = append(f.f,
			"depth="+itoa(m.Depth), "width="+itoa(m.Width))
		if m.InitFrom != InitNone {
			f.f = append(f.f, "from="+m.InitFrom.String())
		}
	}
	if c.Inst != nil {
		f.f = append(f.f, "of="+tok(c.Inst.Of))
	}
	f.net("y", c.Y)
	if c.Scope != "" {
		f.f = append(f.f, "scope="+tok(c.Scope))
	}
	f.end(c.Srcs)
	e.attrs(c.Attrs)
	if m := c.Mem; m != nil {
		e.memory(m)
	}
	if n := c.Inst; n != nil {
		for _, p := range n.Params {
			e.param("  param", p)
		}
		for _, p := range n.Conns {
			e.line("  "+p.Dir.String(), tok(p.Port), e.sig(p.Sig))
		}
	}
}

func (e *encoder) memory(m *Memory) {
	for i := range m.Reads {
		r := &m.Reads[i]
		f := fields{e, []string{"  read"}}
		f.sig("addr", r.Addr)
		f.net("data", r.Data)
		f.edge("clk", r.ClockNeg, r.Clock)
		f.sig("en", r.En)
		f.sig("srst", r.Rst)
		f.konst("value", r.Value)
		f.konst("init", r.Init)
		if len(r.Collide) > 0 {
			var s []string
			for _, c := range r.Collide {
				s = append(s, c.String())
			}
			f.f = append(f.f, "rdw="+strings.Join(s, ","))
		}
		f.end(r.Srcs)
	}
	for i := range m.Writes {
		w := &m.Writes[i]
		f := fields{e, []string{"  write"}}
		f.sig("addr", w.Addr)
		f.sig("data", w.Data)
		f.sig("en", w.En)
		f.edge("clk", w.ClockNeg, w.Clock)
		f.end(w.Srcs)
	}
	for _, w := range m.Init {
		e.line("  word", itoa(w.Addr), w.Data.text())
	}
}
