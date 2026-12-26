package rtl

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/span"
)

// Decode parses the canonical text form. It accepts only canonical
// input, so Encode(Decode(b)) is b, byte for byte. It does not check
// what the design means: call Validate. Errors name the line.
func Decode(data []byte) (*Design, error) {
	p := parser{d: &Design{}, modules: map[string]bool{}}
	for i, l := range strings.Split(string(data), "\n") {
		p.n = i + 1
		p.record(l)
		if p.err != nil {
			return nil, fmt.Errorf("line %d: %w", p.n, p.err)
		}
	}
	if p.n < 3 || p.m != nil || !p.last {
		return nil, fmt.Errorf("line %d: unexpected end of text", p.n)
	}
	if back := Encode(p.d); !bytes.Equal(back, data) {
		n := 1
		for i := range min(len(back), len(data)) {
			if back[i] != data[i] {
				break
			}
			if data[i] == '\n' {
				n++
			}
		}
		return nil, fmt.Errorf("line %d: not in canonical form", n)
	}
	return p.d, nil
}

type parser struct {
	d       *Design
	m       *Module
	n       int
	err     error
	last    bool // the previous record was the empty last line
	modules map[string]bool
	nets    map[string]NetID
	cells   map[string]bool
	meta    *Meta    // what "  attr" applies to
	cell    *Cell    // what the other indented records apply to
	t       []string // fields left on the line
}

func (p *parser) failf(format string, args ...any) {
	if p.err == nil {
		p.err = fmt.Errorf(format, args...)
	}
}

// split cuts a record at the single spaces outside quoted strings.
func split(l string) ([]string, error) {
	var out []string
	start := 0
	for i := 0; i < len(l); i++ {
		switch l[i] {
		case ' ':
			out = append(out, l[start:i])
			start = i + 1
		case '"':
			q, err := strconv.QuotedPrefix(l[i:])
			if err != nil {
				return nil, errors.New("bad quoted string")
			}
			i += len(q) - 1
		}
	}
	return append(out, l[start:]), nil
}

func (p *parser) next(what string) string {
	if len(p.t) == 0 {
		p.failf("missing %s", what)
		return ""
	}
	s := p.t[0]
	p.t = p.t[1:]
	return s
}

// name reads a bare or quoted name at the start of s.
func (p *parser) nameAt(s string) (name, rest string) {
	if strings.HasPrefix(s, `"`) {
		q, err := strconv.QuotedPrefix(s)
		if err != nil {
			p.failf("bad quoted string")
			return "", ""
		}
		name, _ = strconv.Unquote(q)
		return name, s[len(q):]
	}
	i := strings.IndexAny(s, "\"',{}[]=@|`")
	if i < 0 {
		i = len(s)
	}
	if !bare(s[:i]) {
		p.failf("bad name %.40q", s)
	}
	return s[:i], s[i:]
}

func (p *parser) unquote(s string) string {
	name, rest := p.nameAt(s)
	if rest != "" {
		p.failf("bad name %.40q", s)
	}
	return name
}

func (p *parser) nextName(what string) string {
	return p.unquote(p.next(what))
}

func (p *parser) integer(s string) int {
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		p.failf("bad number %.40q", s)
	}
	return int(v)
}

func (p *parser) integer64(s string) int64 {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		p.failf("bad number %.40q", s)
	}
	return v
}

// constAt reads a constant at the start of s.
func (p *parser) constAt(s string) (Const, string) {
	w, r, ok := strings.Cut(s, "'")
	if !ok {
		p.failf("bad constant %.40q", s)
		return "", ""
	}
	n := p.integer(w)
	if n < 1 || n > len(r) || !Const(r[:max(0, min(n, len(r)))]).Valid() {
		p.failf("bad constant %.40q", s)
		return "", ""
	}
	return Const(r[:n]), r[n:]
}

func (p *parser) konst(s string) Const {
	c, rest := p.constAt(s)
	if rest != "" {
		p.failf("bad constant %.40q", s)
	}
	return c
}

func (p *parser) net(name string) NetID {
	id := p.nets[name]
	if id == 0 {
		p.failf("no net %.80q", name)
	}
	return id
}

// chunkAt reads one chunk at the start of s.
func (p *parser) chunkAt(s string) (Chunk, string) {
	if s != "" && s[0] >= '0' && s[0] <= '9' {
		c, rest := p.constAt(s)
		return Chunk{Width: len(c), Const: c}, rest
	}
	name, rest := p.nameAt(s)
	c := Chunk{Net: p.net(name)}
	if p.err != nil {
		return c, ""
	}
	c.Width = p.m.Nets[c.Net].Width
	if strings.HasPrefix(rest, "[") {
		in, after, ok := strings.Cut(rest[1:], "]")
		if !ok {
			p.failf("missing ]")
			return c, ""
		}
		hi, lo, slice := strings.Cut(in, ":")
		c.Lo = p.integer(hi)
		c.Width = 1
		if slice {
			c.Width = c.Lo + 1
			c.Lo = p.integer(lo)
			c.Width -= c.Lo
		}
		if c.Lo < 0 || c.Width < 1 ||
			c.Lo+c.Width > p.m.Nets[c.Net].Width {
			p.failf("slice [%.40s] outside net %.80q", in, name)
		}
		rest = after
	}
	return c, rest
}

func (p *parser) sig(s string) Sig {
	in, multi := strings.CutPrefix(s, "{")
	var rev []Chunk // most significant first
	for p.err == nil {
		var c Chunk
		c, in = p.chunkAt(in)
		rev = append(rev, c)
		if !multi {
			break
		}
		if after, ok := strings.CutPrefix(in, ","); ok {
			in = after
			continue
		}
		after, ok := strings.CutPrefix(in, "}")
		if !ok {
			p.failf("bad signal %.40q", s)
		}
		in = after
		break
	}
	if in != "" {
		p.failf("bad signal %.40q", s)
	}
	out := make(Sig, len(rev))
	for i, c := range rev {
		out[len(rev)-1-i] = c
	}
	return out
}

// srcs reads the origins, which are the last field if present.
func (p *parser) srcs() []Span {
	if len(p.t) == 0 || !strings.HasPrefix(p.t[len(p.t)-1], "@") {
		return nil
	}
	var out []Span
	for s := range strings.SplitSeq(p.t[len(p.t)-1][1:], "|") {
		id, r, _ := strings.Cut(s, ":")
		a, b, _ := strings.Cut(r, "-")
		x := Span{Start: p.integer(a), End: p.integer(b)}
		f := p.integer(id)
		if f < 0 || f > len(p.d.Files) {
			p.failf("no file %d", f)
			return nil
		}
		x.File = span.FileID(f)
		out = append(out, x)
	}
	p.t = p.t[:len(p.t)-1]
	return out
}

// key reads "k=v" and returns both, or the field and "" for a flag.
func (p *parser) key() (k, v string) {
	k, v, _ = strings.Cut(p.next("field"), "=")
	return k, v
}

func (p *parser) param() Param {
	x := Param{Name: p.nextName("name")}
	v := p.next("value")
	switch {
	case strings.HasPrefix(v, `"`):
		x.Kind, x.Text = ParamText, p.unquote(v)
	case strings.Contains(v, "'"):
		x.Kind, x.Bits = ParamBits, p.konst(v)
	default:
		x.Int = p.integer64(v)
	}
	return x
}

func enum[T ~uint8](p *parser, names []string, s string) T {
	for i, n := range names {
		if n == s {
			return T(i)
		}
	}
	p.failf("bad value %.40q", s)
	return 0
}

func (p *parser) record(l string) {
	if p.last {
		p.failf("text after an empty line")
		return
	}
	if p.n == 1 {
		if l != Magic {
			p.failf("want %q", Magic)
		}
		return
	}
	if l == "" {
		p.last = true
		return
	}
	in, indented := strings.CutPrefix(l, "  ")
	var err error
	if p.t, err = split(in); err != nil {
		p.failf("%v", err)
		return
	}
	head := p.next("record")
	switch {
	case indented && head == "attr":
		if p.meta == nil {
			p.failf("attr of nothing")
			return
		}
		k := p.nextName("key")
		p.meta.Attrs = append(p.meta.Attrs,
			Attr{k, p.unquote(p.next("value"))})
	case indented:
		p.sub(head)
	default:
		p.meta, p.cell = nil, nil
		if p.m == nil {
			p.global(head)
		} else {
			p.inModule(head)
		}
	}
	if len(p.t) > 0 {
		p.failf("unexpected %.40q", p.t[0])
	}
}

func (p *parser) global(head string) {
	switch head {
	case "file":
		f := File{Path: p.nextName("path")}
		if len(p.t) > 0 {
			f.Hash = p.nextName("hash")
		}
		p.d.Files = append(p.d.Files, f)
	case "type":
		p.typ()
	case "top":
		p.d.Top = p.nextName("name")
	case "module":
		srcs := p.srcs()
		p.m = NewModule(p.nextName("name"))
		p.m.Kind = enum[ModuleKind](p, moduleNames[:], p.next("kind"))
		p.m.Library = p.nextName("library")
		p.m.Entity = p.nextName("entity")
		p.m.Arch = p.nextName("architecture")
		p.m.Srcs = srcs
		if p.modules[p.m.Name] {
			p.failf("duplicate module %.80q", p.m.Name)
		}
		p.modules[p.m.Name] = true
		p.d.Modules = append(p.d.Modules, p.m)
		p.nets, p.cells = map[string]NetID{}, map[string]bool{}
		p.meta = &p.m.Meta
	default:
		p.failf("unknown record %.40q", head)
	}
}

func (p *parser) typ() {
	t := Type{Name: p.nextName("name")}
	t.Kind = enum[TypeKind](p, typeNames[:], p.next("kind"))
	t.Width = p.integer(p.next("width"))
	switch t.Kind {
	case EnumType:
		for len(p.t) > 0 && p.err == nil {
			n, rest := p.nameAt(p.next("literal"))
			t.Literals = append(t.Literals, Literal{
				n, p.konst(strings.TrimPrefix(rest, "=")),
			})
		}
	case IntType:
		t.Low = p.integer64(p.next("low bound"))
		t.High = p.integer64(p.next("high bound"))
	case ArrayType:
		t.Left = p.integer64(p.next("left bound"))
		t.Downto = p.next("direction") == "downto"
		t.Right = p.integer64(p.next("right bound"))
		t.Elem = p.nextName("element type")
	case RecordType:
		for len(p.t) > 0 && p.err == nil {
			n, rest := p.nameAt(p.next("field"))
			t.Fields = append(t.Fields, Field{
				n, p.unquote(strings.TrimPrefix(rest, "=")),
			})
		}
	}
	p.d.Types = append(p.d.Types, t)
}

func (p *parser) inModule(head string) {
	m := p.m
	srcs := p.srcs()
	switch head {
	case "generic":
		m.Generics = append(m.Generics, p.param())
	case "net":
		n := Net{Name: p.nextName("name")}
		n.Width = p.integer(p.next("width"))
		n.Srcs = srcs
		for len(p.t) > 0 && p.err == nil {
			switch k, v := p.key(); {
			case k == "tri" && v == "":
				n.Tri = true
			case k == "type":
				n.Type = p.unquote(v)
			default:
				p.failf("unknown field %.40q", k)
			}
		}
		if n.Name == "" || p.nets[n.Name] != 0 {
			p.failf("empty or duplicate net name %.80q", n.Name)
			return
		}
		id := m.AddNet(n)
		p.nets[n.Name] = id
		p.meta = &m.Nets[id].Meta
	case "port":
		dir := enum[Dir](p, dirNames[:], p.next("direction"))
		m.Ports = append(m.Ports,
			Port{Dir: dir, Net: p.net(p.nextName("name"))})
	case "assign":
		id := p.net(p.nextName("name"))
		m.Nets[id].Assign = p.sig(p.next("signal"))
	case "alias":
		a := Alias{Path: p.nextName("path")}
		a.Sig, a.Srcs = p.sig(p.next("signal")), srcs
		if len(p.t) > 0 {
			_, v := p.key()
			a.Type = p.unquote(v)
		}
		m.Aliases = append(m.Aliases, a)
		p.meta = &m.Aliases[len(m.Aliases)-1].Meta
	case "note":
		n := Note{Kind: p.nextName("kind"), Subject: p.nextName("subject")}
		n.Srcs = srcs
		m.Notes = append(m.Notes, n)
		p.meta = &m.Notes[len(m.Notes)-1].Meta
	case "cell":
		p.parseCell(srcs)
	case "end":
		p.m = nil
	default:
		p.failf("unknown record %.40q", head)
	}
}

func (p *parser) parseCell(srcs []Span) {
	kind := p.next("kind")
	k, ok := kindOf(kind)
	if !ok {
		p.failf("unknown cell kind %.40q", kind)
		return
	}
	c := Cell{Kind: k, Name: p.nextName("name")}
	c.Srcs = srcs
	if c.Name == "" || p.cells[c.Name] {
		p.failf("empty or duplicate cell name %.80q", c.Name)
		return
	}
	p.cells[c.Name] = true
	switch k {
	case Dff, Latch:
		c.Reg = &Reg{}
	case Mem:
		c.Mem = &Memory{}
	case Inst:
		c.Inst = &Instance{}
	}
	for len(p.t) > 0 && p.err == nil {
		k, v := p.key()
		if !p.common(&c, k, v) && !p.reg(c.Reg, k, v) &&
			!p.memField(c.Mem, k, v) {
			if k != "of" || c.Inst == nil {
				p.failf("unknown field %.40q", k)
				return
			}
			c.Inst.Of = p.unquote(v)
		}
	}
	id := p.m.AddCell(c)
	p.cell = &p.m.Cells[id]
	p.meta = &p.cell.Meta
}

func (p *parser) common(c *Cell, k, v string) bool {
	switch k {
	case "signed":
		c.Signed = true
	case "sub":
		c.Sub = true
	case "a":
		c.A = p.sig(v)
	case "b":
		c.B = p.sig(v)
	case "c":
		c.C = p.sig(v)
	case "s":
		c.S = p.sig(v)
	case "bus":
		c.Bus = p.sig(v)
	case "y":
		c.Y = p.net(p.unquote(v))
	case "scope":
		c.Scope = p.unquote(v)
	default:
		return false
	}
	return true
}

func (p *parser) reg(r *Reg, k, v string) bool {
	if r == nil {
		return false
	}
	reset := func(kind ResetKind, low bool) {
		r.Reset, r.RstLow, r.Rst = kind, low, p.sig(v)
	}
	switch k {
	case "clk", "clkn":
		r.Clock, r.ClockNeg = p.sig(v), k == "clkn"
	case "d":
		r.D = p.sig(v)
	case "en":
		r.En = p.sig(v)
	case "arst", "arstn":
		reset(ResetAsync, k == "arstn")
	case "srst", "srstn":
		reset(ResetSync, k == "srstn")
	case "aload", "aloadn":
		reset(ResetLoad, k == "aloadn")
	case "value":
		r.Value = p.konst(v)
	case "load":
		r.Load = p.sig(v)
	case "gated":
		r.EnGatesReset = true
	case "init":
		r.Init = p.konst(v)
	case "from":
		r.InitFrom = enum[InitFrom](p, initNames[:], v)
	default:
		return false
	}
	return true
}

func (p *parser) memField(m *Memory, k, v string) bool {
	if m == nil {
		return false
	}
	switch k {
	case "depth":
		m.Depth = p.integer(v)
	case "width":
		m.Width = p.integer(v)
	case "from":
		m.InitFrom = enum[InitFrom](p, initNames[:], v)
	default:
		return false
	}
	return true
}

// sub reads the indented records of a memory or an instance.
func (p *parser) sub(head string) {
	if p.cell == nil {
		p.failf("%.40q outside a cell", head)
		return
	}
	srcs := p.srcs()
	if n := p.cell.Inst; n != nil {
		if head == "param" {
			n.Params = append(n.Params, p.param())
			return
		}
		c := Conn{Dir: enum[Dir](p, dirNames[:], head)}
		c.Port = p.nextName("port")
		c.Sig = p.sig(p.next("signal"))
		n.Conns = append(n.Conns, c)
		return
	}
	m := p.cell.Mem
	if m == nil {
		p.failf("unexpected %.40q", head)
		return
	}
	switch head {
	case "read":
		r := ReadPort{Srcs: srcs}
		p.readPort(&r)
		m.Reads = append(m.Reads, r)
	case "write":
		w := WritePort{Srcs: srcs}
		p.writePort(&w)
		m.Writes = append(m.Writes, w)
	case "word":
		a := p.integer(p.next("address"))
		m.Init = append(m.Init, Word{a, p.konst(p.next("data"))})
	default:
		p.failf("unknown record %.40q", head)
	}
}

func (p *parser) readPort(r *ReadPort) {
	for len(p.t) > 0 && p.err == nil {
		switch k, v := p.key(); k {
		case "addr":
			r.Addr = p.sig(v)
		case "data":
			r.Data = p.net(p.unquote(v))
		case "clk", "clkn":
			r.Clock, r.ClockNeg = p.sig(v), k == "clkn"
		case "en":
			r.En = p.sig(v)
		case "srst":
			r.Rst = p.sig(v)
		case "value":
			r.Value = p.konst(v)
		case "init":
			r.Init = p.konst(v)
		case "rdw":
			for s := range strings.SplitSeq(v, ",") {
				r.Collide = append(r.Collide,
					enum[Collision](p, collisionNames[:], s))
			}
		default:
			p.failf("unknown field %.40q", k)
		}
	}
}

func (p *parser) writePort(w *WritePort) {
	for len(p.t) > 0 && p.err == nil {
		switch k, v := p.key(); k {
		case "addr":
			w.Addr = p.sig(v)
		case "data":
			w.Data = p.sig(v)
		case "en":
			w.En = p.sig(v)
		case "clk", "clkn":
			w.Clock, w.ClockNeg = p.sig(v), k == "clkn"
		default:
			p.failf("unknown field %.40q", k)
		}
	}
}
