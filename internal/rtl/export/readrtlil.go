package export

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// wideBits and textBits bound the bits of all wires and signals of a
// file, with the length of the text: a net can be 1<<20 bits wide, and
// what reads the netlist looks at each bit (P6).
const (
	wideBits = 1 << 24
	textBits = 256
)

// maxText bounds what the constants and names of a file may expand to,
// in bytes (P6): a short line can ask for a constant of any width.
const maxText = 1 << 28

// ReadRTLIL reads RTLIL text as Yosys 0.72 writes it, with or without
// -readable, and as RTLIL returns it. Processes and memory objects are
// errors: run proc and memory_collect first. It never panics, and its
// memory is bounded by the size of src and maxText.
func ReadRTLIL(src []byte) (*Netlist, error) {
	r := rtlilReader{
		left: maxText + len(src), out: &Netlist{},
		bits: wideBits + textBits*len(src),
	}
	err := r.file(string(src))
	if err != nil {
		return nil, fmt.Errorf("rtlil: line %d: %w", r.at, err)
	}
	return r.out, nil
}

type rtlilReader struct {
	out    *Netlist
	at     int      // line number
	lines  []string // the lines left
	tok    []string // the tokens left of this line
	twines map[string]string
	left   int
	bits   int // left of wideBits
	m      *Module
	wires  map[string]rtl.NetID
	attrs  []Prop
}

// spend takes n bytes from the budget.
func (r *rtlilReader) spend(n int) error {
	if n < 0 || n > r.left {
		return errors.New("the text asks for too much memory")
	}
	r.left -= n
	return nil
}

// wide takes n bits of wires or signals from the budget.
func (r *rtlilReader) wide(n int) error {
	if n > r.bits {
		return errors.New("the wires and signals have too many bits")
	}
	r.bits -= n
	return nil
}

// next moves to the next line with a token.
func (r *rtlilReader) next() (bool, error) {
	for len(r.lines) > 0 {
		s := r.lines[0]
		r.lines = r.lines[1:]
		r.at++
		var err error
		if r.tok, err = r.tokens(s); err != nil {
			return false, err
		}
		if len(r.tok) > 0 {
			return true, nil
		}
	}
	return false, nil
}

// tokens splits a line. A string keeps its opening quote, unescaped.
func (r *rtlilReader) tokens(s string) ([]string, error) {
	var out []string
	for i := 0; i < len(s); {
		switch c := s[i]; {
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == '#':
			return out, nil
		case c == '"':
			t, n, err := unquote(s[i:])
			if err != nil {
				return nil, err
			}
			out = append(out, `"`+t)
			i += n
		case strings.IndexByte("{}[]:", c) >= 0:
			out = append(out, s[i:i+1])
			i++
		default:
			j := i
			id := c == '\\' || c == '$'
			for j < len(s) && s[j] > ' ' &&
				(id || strings.IndexByte("{}[]:#", s[j]) < 0) {
				j++
			}
			if j == i {
				return nil, fmt.Errorf("bad character %q", c)
			}
			t := s[i:j]
			if k := strings.IndexByte(t, '@'); k > 0 && r.twines != nil &&
				(t[:k] == "$pub" || t[:k] == "$priv") {
				name, ok := r.twines[t[k+1:]]
				if !ok {
					return nil, fmt.Errorf("no name %s", t)
				}
				if t[:k] == "$pub" {
					name = `\` + name
				}
				if name == "" || name[0] != '\\' && name[0] != '$' {
					return nil, fmt.Errorf("bad private name %q", name)
				}
				if err := r.spend(len(name)); err != nil {
					return nil, err
				}
				t = name
			}
			out = append(out, t)
			i = j
		}
	}
	return out, nil
}

func unquote(s string) (text string, n int, err error) {
	var b []byte
	for i := 1; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			return string(b), i + 1, nil
		case '\\':
			i++
			if i == len(s) {
				return "", 0, errors.New("unfinished string")
			}
			switch c := s[i]; {
			case c == 'n':
				b = append(b, '\n')
			case c == 't':
				b = append(b, '\t')
			case c >= '0' && c <= '7':
				v, j := 0, i
				for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
					v = v*8 + int(s[j]-'0')
					j++
				}
				b = append(b, byte(v))
				i = j - 1
			default:
				b = append(b, c)
			}
		default:
			b = append(b, c)
		}
	}
	return "", 0, errors.New("unfinished string")
}

// take returns the next token of the line, "" at its end.
func (r *rtlilReader) take() string {
	if len(r.tok) == 0 {
		return ""
	}
	t := r.tok[0]
	r.tok = r.tok[1:]
	return t
}

func (r *rtlilReader) id() (string, error) {
	t := r.take()
	if len(t) < 2 || t[0] != '\\' && t[0] != '$' {
		return "", fmt.Errorf("want an identifier, not %q", t)
	}
	return t, nil
}

func (r *rtlilReader) end() error {
	if len(r.tok) > 0 {
		return fmt.Errorf("unexpected %q", r.tok[0])
	}
	return nil
}

func (r *rtlilReader) file(src string) error {
	r.lines = strings.Split(src, "\n")
	seen := map[string]bool{}
	for {
		ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			if len(r.attrs) > 0 {
				return errors.New("attribute of nothing")
			}
			return nil
		}
		switch t := r.take(); t {
		case "autoidx":
			r.take()
		case "metadata":
			err = r.metadata()
		case "attribute":
			err = r.attribute()
		case "module":
			m := &Module{Wires: make([]Wire, 1), Attrs: r.attrs}
			r.attrs = nil
			if m.ID, err = r.id(); err != nil {
				return err
			}
			if seen[m.ID] {
				return fmt.Errorf("two modules %s", m.ID)
			}
			seen[m.ID] = true
			r.out.Modules = append(r.out.Modules, m)
			r.m, r.wires = m, map[string]rtl.NetID{}
			if err = r.end(); err == nil {
				err = r.module()
			}
		default:
			err = fmt.Errorf("unexpected %q", t)
		}
		if err == nil {
			err = r.end()
		}
		if err != nil {
			return err
		}
	}
}

// A twine is a name of the table that ends in text and starts with the
// name of, "" for none.
type twine struct{ of, text string }

// metadata reads the name table: root N "text" and suffix N OF "text",
// where OF may come later.
func (r *rtlilReader) metadata() error {
	table := map[string]twine{}
	var order []string
	for depth := 1; ; {
		if err := r.end(); err != nil {
			return err
		}
		ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("metadata without end")
		}
		switch t := r.take(); t {
		case "end":
			if depth--; depth == 0 {
				return r.names(order, table)
			}
		case "twines":
			depth++
		case "root", "suffix":
			n, x := r.take(), twine{}
			if t == "suffix" {
				if x.of = r.take(); x.of == "" {
					return errors.New("bad name")
				}
			}
			s, ok := strings.CutPrefix(r.take(), `"`)
			if n == "" || !ok {
				return errors.New("bad name")
			}
			x.text = s
			if _, ok := r.twines[n]; ok || table[n] != (twine{}) {
				return fmt.Errorf("two names %s", n)
			}
			table[n], order = x, append(order, n)
		default:
			return fmt.Errorf("unknown metadata %q", t)
		}
	}
}

// names puts the names of the table together.
func (r *rtlilReader) names(order []string, table map[string]twine) error {
	if r.twines == nil {
		r.twines = map[string]string{}
	}
	var up []string // each starts with the next
	for _, n := range order {
		up = up[:0]
		name := ""
		for at := n; at != ""; at = table[at].of {
			if s, ok := r.twines[at]; ok {
				name = s
				break
			}
			if _, ok := table[at]; !ok {
				return fmt.Errorf("no name %s", at)
			}
			if up = append(up, at); len(up) > len(table) {
				return fmt.Errorf("the name %s starts with itself", n)
			}
		}
		for _, at := range slices.Backward(up) {
			name += table[at].text
			if err := r.spend(len(name)); err != nil {
				return err
			}
			r.twines[at] = name
		}
	}
	return nil
}

func (r *rtlilReader) attribute() error {
	p, err := r.prop()
	r.attrs = append(r.attrs, p)
	return err
}

func (r *rtlilReader) prop() (Prop, error) {
	id, err := r.id()
	if err != nil {
		return Prop{}, err
	}
	v, err := r.value()
	return Prop{id, v}, err
}

func (r *rtlilReader) value() (Value, error) {
	t := r.take()
	if s, ok := strings.CutPrefix(t, `"`); ok {
		return text(s), nil
	}
	return r.constant(t)
}

// constant reads 4'01xz, 32's0101 or a decimal number of 32 bits.
func (r *rtlilReader) constant(t string) (Value, error) {
	size, digits, ok := strings.Cut(t, "'")
	n, err := strconv.ParseInt(size, 10, 64)
	if err != nil {
		return Value{}, fmt.Errorf("want a constant, not %q", t)
	}
	if !ok {
		if n < -1<<31 || n >= 1<<32 {
			return Value{}, fmt.Errorf("%s has more than 32 bits", t)
		}
		return Value{Bits: rtl.Int(32, n)}, nil
	}
	var v Value
	digits, v.Signed = strings.CutPrefix(digits, "s")
	c := rtl.Const(strings.ReplaceAll(digits, "m", "x"))
	if n < 0 || !c.Valid() || int64(len(c)) > n {
		return Value{}, fmt.Errorf("bad constant %q", t)
	}
	if fill := int(min(n, maxText*2)) - len(c); fill > 0 {
		if err := r.spend(fill); err != nil {
			return Value{}, err
		}
		b := rtl.Zero
		//nolint:unconvert // recorded proofs
		if len(c) > 0 && !rtl.Const(c[:1]).Defined() {
			b = c.Bit(len(c) - 1)
		}
		c = rtl.Fill(fill, b) + c
	}
	v.Bits = c
	return v, nil
}

func (r *rtlilReader) module() error {
	for {
		ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("module without end")
		}
		switch t := r.take(); t {
		case "end":
			if len(r.attrs) > 0 {
				return errors.New("attribute of nothing")
			}
			return r.end()
		case "attribute":
			err = r.attribute()
		case "parameter":
			// Its default does not matter: instances have their own.
			var id string
			id, err = r.id()
			r.m.Params = append(r.m.Params, id)
			r.tok = nil
		case "wire":
			err = r.wireLine()
		case "cell":
			err = r.cell()
		case "connect":
			var c Connect
			if c.L, err = r.sig(); err == nil {
				c.R, err = r.sig()
			}
			if err == nil && c.L.Width() != c.R.Width() {
				err = errors.New("connect of different widths")
			}
			r.m.Conns = append(r.m.Conns, c)
		case "process":
			err = errors.New("a process: run proc first")
		case "memory":
			err = errors.New("a memory object: run memory_collect first")
		default:
			err = fmt.Errorf("unexpected %q", t)
		}
		if err == nil {
			err = r.end()
		}
		if err != nil {
			return err
		}
	}
}

func (r *rtlilReader) number() (int, error) {
	t := r.take()
	n, err := strconv.ParseInt(t, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("want a number, not %q", t)
	}
	return int(n), nil
}

func (r *rtlilReader) wireLine() (err error) {
	w := Wire{Width: 1, Attrs: r.attrs}
	r.attrs = nil
	for w.ID == "" {
		if len(r.tok) == 0 {
			return errors.New("a wire without a name")
		}
		if c := r.tok[0][0]; c == '\\' || c == '$' {
			w.ID, err = r.id()
			if err != nil {
				return err
			}
			break
		}
		switch t := r.take(); t {
		case "width":
			w.Width, err = r.number()
			if err == nil && (w.Width < 0 || w.Width > rtl.MaxWidth) {
				err = fmt.Errorf("bad width %d", w.Width)
			}
		case "offset":
			w.Offset, err = r.number()
		case "upto":
			w.Upto = true
		case "signed":
			w.Signed = true
		case "input", "output", "inout":
			w.Dir = rtl.In
			//nolint:staticcheck // recorded proofs
			if t == "output" {
				w.Dir = rtl.Out
			} else if t == "inout" {
				w.Dir = rtl.InOut
			}
			w.Port, err = r.number()
			if err == nil && w.Port < 1 {
				err = fmt.Errorf("bad port number %d", w.Port)
			}
		default:
			err = fmt.Errorf("unexpected %q", t)
		}
		if err != nil {
			return err
		}
	}
	if r.wires[w.ID] != 0 {
		return fmt.Errorf("two wires %s", w.ID)
	}
	if err := r.wide(w.Width); err != nil {
		return err
	}
	r.wires[w.ID] = rtl.NetID(len(r.m.Wires))
	r.m.Wires = append(r.m.Wires, w)
	return nil
}

func (r *rtlilReader) cell() (err error) {
	c := Cell{Attrs: r.attrs}
	r.attrs = nil
	if c.Type, err = r.id(); err != nil {
		return err
	}
	if c.ID, err = r.id(); err != nil {
		return err
	}
	for {
		if err := r.end(); err != nil {
			return err
		}
		ok, err := r.next()
		if err != nil {
			return err
		}
		if !ok {
			return errors.New("cell without end")
		}
		switch t := r.take(); t {
		case "end":
			r.m.Cells = append(r.m.Cells, c)
			return nil
		case "parameter":
			signed := len(r.tok) > 0 && r.tok[0] == "signed"
			if signed || len(r.tok) > 0 && r.tok[0] == "real" {
				r.take()
			}
			p, err := r.prop()
			if err != nil {
				return err
			}
			p.Value.Signed = signed && !p.Value.IsText
			c.Params = append(c.Params, p)
		case "connect":
			p := PortConn{}
			if p.ID, err = r.id(); err != nil {
				return err
			}
			if p.Sig, err = r.sig(); err != nil {
				return err
			}
			if c.Type[0] == '$' {
				p.Dir, p.HasDir = internalDir(c.Type, p.ID), true
			}
			c.Ports = append(c.Ports, p)
		default:
			return fmt.Errorf("unexpected %q", t)
		}
	}
}

// sig reads a signal: a constant, a wire, a slice of it or, in braces,
// any number of signals, the most significant first.
func (r *rtlilReader) sig() (rtl.Sig, error) {
	if len(r.tok) == 0 {
		return nil, errors.New("want a signal")
	}
	if r.tok[0] != "{" {
		c, err := r.chunk()
		if err != nil || c.Width == 0 {
			return nil, err
		}
		return rtl.Sig{c}, r.wide(c.Width)
	}
	r.take()
	var parts []rtl.Chunk
	for len(r.tok) > 0 && r.tok[0] != "}" {
		c, err := r.chunk()
		if err != nil {
			return nil, err
		}
		if err := r.wide(c.Width); err != nil {
			return nil, err
		}
		if c.Width > 0 {
			parts = append(parts, c)
		}
	}
	if r.take() != "}" {
		return nil, errors.New("{ without }")
	}
	s := make(rtl.Sig, len(parts))
	for i, c := range parts {
		s[len(s)-1-i] = c
	}
	return s.Norm(), nil
}

func (r *rtlilReader) chunk() (rtl.Chunk, error) {
	t := r.take()
	if t[0] != '\\' && t[0] != '$' {
		v, err := r.constant(t)
		return rtl.Chunk{Width: len(v.Bits), Const: v.Bits}, err
	}
	id := r.wires[t]
	if id == 0 {
		return rtl.Chunk{}, fmt.Errorf("no wire %s", t)
	}
	c := rtl.Chunk{Net: id, Width: r.m.Wires[id].Width}
	if len(r.tok) == 0 || r.tok[0] != "[" {
		return c, nil
	}
	r.take()
	hi, err := r.number()
	if err != nil {
		return c, err
	}
	lo := hi
	if len(r.tok) > 0 && r.tok[0] == ":" {
		r.take()
		if lo, err = r.number(); err != nil {
			return c, err
		}
	}
	if r.take() != "]" || lo < 0 || hi < lo || hi >= c.Width {
		return c, fmt.Errorf("bad slice of %s", t)
	}
	c.Lo, c.Width = lo, hi-lo+1
	return c, nil
}
