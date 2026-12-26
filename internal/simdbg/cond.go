package simdbg

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// cond.go is the condition language of data breakpoints (#74): a small
// part of VHDL's expressions over the values of signals at the end of
// a delta cycle.
//
//	expr    = and {"or" and}
//	and     = not {"and" not}
//	not     = ["not"] primary
//	primary = "(" expr ")" | "is_x" "(" name ")"
//	        | "has" "(" name "," string ")"
//	        | operand [relop operand]
//	relop   = "=" | "/=" | "<" | "<=" | ">" | ">="
//	operand = name ["'event"] | literal
//	name    = a signal's path, whole or from the end ("dut.q"),
//	          with an index for one element ("q(3)")
//	literal = '1' | "0101" | x"0A" | 12 | 10 ns | an enumeration
//	          literal
//
// is_x is true when an element is U, X, Z, W or -; has when an
// element is one of the characters of the string. A vector compared
// with a number is read as unsigned, as numeric_std compares, false
// (true for /=) when an element is not 0 or 1.

// maxCond bounds the length of a condition and so the depth of its
// tree.
const maxCond = 1 << 10

// cond is a parsed condition.
type cond struct {
	root node
	sigs []int // the signals it reads
	ev   bool  // it reads a 'event
}

// node evaluates to a boolean at the end of cycle c.
type node func(h *history, c int64) bool

// operand is one side of a comparison.
type operand struct {
	sig, elem int // sig -1: a literal; elem -1: the whole signal
	lit       string
	unit      string
	kind      byte // literal: ' " x(bit string) 0(number) a(name)
	ty, et    *trace.Type
	n         int // elements of a whole array signal
	event     bool
	v         trace.Value // a literal converted for the other side
	num       *big.Int    // a number compared with a vector
	err       error       // why a name is no signal
}

type condParser struct {
	h     *history
	names func(string) (sig, elem int, err error)
	self  *operand // what a condition starting with a relop compares
	toks  []string
	i     int
	c     *cond
}

// parseCond parses text; names finds the signals it names. self, when
// not nil, is the left side of a condition that starts with a relop.
func parseCond(h *history, text string, self *operand,
	names func(string) (int, int, error),
) (*cond, error) {
	if len(text) > maxCond {
		return nil, errors.New("the condition is too long")
	}
	toks, err := condTokens(text)
	if err != nil {
		return nil, err
	}
	p := &condParser{h: h, names: names, self: self, toks: toks,
		c: &cond{}}
	if self != nil && isRelop(p.peek()) {
		p.read(self.sig)
		p.c.root, err = p.relation(*self)
		if err == nil && p.i < len(p.toks) {
			// "= '1' and b": go on after the first comparison.
			first := p.c.root
			err = p.rest(&first)
			p.c.root = first
		}
	} else {
		p.c.root, err = p.or()
	}
	if err == nil && p.i < len(p.toks) {
		err = fmt.Errorf("unexpected %s", p.toks[p.i])
	}
	if err != nil {
		return nil, fmt.Errorf("condition %q: %w", text, err)
	}
	return p.c, nil
}

// condTokens splits text. A character or string literal, a name with
// its dots, and a bit string are one token; 'event is one.
func condTokens(s string) ([]string, error) {
	var out []string
	isName := func(c byte) bool {
		return c == '_' || c == '.' || c >= '0' && c <= '9' ||
			c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
	}
	for i := 0; i < len(s); {
		c := s[i]
		j := i + 1
		switch {
		case c == ' ' || c == '\t':
			i++
			continue
		case c == '\'':
			if i+2 < len(s) && s[i+2] == '\'' {
				j = i + 3
				break
			}
			for j < len(s) && isName(s[j]) {
				j++
			}
		case c == '"':
			for j < len(s) && s[j] != '"' {
				j++
			}
			if j == len(s) {
				return nil, errors.New("unterminated string")
			}
			j++
		case (c == '/' || c == '<' || c == '>') && j < len(s) &&
			s[j] == '=':
			j++
		case isName(c) || c == '\\':
			j = i
			for j < len(s) && (isName(s[j]) || s[j] == '\\') {
				if s[j] != '\\' {
					j++
					continue
				}
				k := strings.IndexByte(s[j+1:], '\\')
				if k < 0 {
					return nil, errors.New("unterminated " +
						"extended identifier")
				}
				j += k + 2
			}
			if j < len(s) && s[j] == '"' && j == i+1 &&
				strings.IndexByte("xXbBoO", c) >= 0 {
				k := strings.IndexByte(s[j+1:], '"')
				if k < 0 {
					return nil, errors.New("unterminated string")
				}
				j += k + 2
			}
		case strings.IndexByte("()=<>,-", c) < 0:
			return nil, fmt.Errorf("unexpected %q", c)
		}
		out = append(out, s[i:j])
		i = j
	}
	return out, nil
}

func isRelop(t string) bool {
	return slices.Contains([]string{"=", "/=", "<", "<=", ">", ">="}, t)
}

func (p *condParser) peek() string {
	if p.i < len(p.toks) {
		return p.toks[p.i]
	}
	return ""
}

func (p *condParser) word(w string) bool {
	if strings.EqualFold(p.peek(), w) {
		p.i++
		return true
	}
	return false
}

func (p *condParser) want(t string) error {
	if p.peek() != t {
		return fmt.Errorf("want %q", t)
	}
	p.i++
	return nil
}

func (p *condParser) read(sig int) {
	if !slices.Contains(p.c.sigs, sig) {
		p.c.sigs = append(p.c.sigs, sig)
	}
}

func (p *condParser) or() (node, error) {
	l, err := p.and()
	if err != nil {
		return nil, err
	}
	err = p.rest(&l)
	return l, err
}

// rest parses what follows the first term *l.
func (p *condParser) rest(l *node) error {
	for {
		or := p.word("or")
		if !or && !p.word("and") {
			return nil
		}
		// "or" binds weaker: its right side is a whole "and" chain.
		next := p.not
		if or {
			next = p.and
		}
		r, err := next()
		if err != nil {
			return err
		}
		a := *l
		if or {
			*l = func(h *history, c int64) bool {
				return a(h, c) || r(h, c)
			}
		} else {
			*l = func(h *history, c int64) bool {
				return a(h, c) && r(h, c)
			}
		}
	}
}

func (p *condParser) and() (node, error) {
	l, err := p.not()
	for err == nil && p.word("and") {
		var r node
		if r, err = p.not(); err != nil {
			break
		}
		a := l
		l = func(h *history, c int64) bool { return a(h, c) && r(h, c) }
	}
	return l, err
}

func (p *condParser) not() (node, error) {
	if !p.word("not") {
		return p.primary()
	}
	n, err := p.not()
	if err != nil {
		return nil, err
	}
	return func(h *history, c int64) bool { return !n(h, c) }, nil
}

func (p *condParser) primary() (node, error) {
	call := p.i+1 < len(p.toks) && p.toks[p.i+1] == "("
	switch {
	case p.peek() == "(":
		p.i++
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		return n, p.want(")")
	case call && p.word("is_x"):
		return p.has("UXZW-", false)
	case call && p.word("has"):
		return p.has("", true)
	}
	o, err := p.operand()
	if err != nil {
		return nil, err
	}
	if isRelop(p.peek()) {
		return p.relation(o)
	}
	return truth(o)
}

// has parses (name) or (name, chars): whether an element of the signal
// is one of chars.
func (p *condParser) has(chars string, arg bool) (node, error) {
	p.i++ // "("
	o, err := p.operand()
	if err != nil {
		return nil, err
	}
	ty := o.elemType()
	if o.sig < 0 || o.event || ty == nil || ty.Kind != trace.Logic {
		return nil, errors.New("want a std_logic signal or vector")
	}
	if arg {
		if err := p.want(","); err != nil {
			return nil, err
		}
		t := p.peek()
		if len(t) < 2 || t[0] != '"' {
			return nil, errors.New("want a string of the values")
		}
		chars = strings.ToUpper(t[1 : len(t)-1])
		p.i++
	}
	return func(h *history, c int64) bool {
		v, ok := o.value(h, c)
		if !ok {
			return false
		}
		if o.et == nil {
			return strings.IndexByte(chars, v.Logic()) >= 0
		}
		return slices.ContainsFunc(v.Elems, func(e trace.Value) bool {
			return strings.IndexByte(chars, e.Logic()) >= 0
		})
	}, p.want(")")
}

// elemType is the type of o, or of its elements when o is an array.
func (o *operand) elemType() *trace.Type {
	if o.et != nil {
		return o.et
	}
	return o.ty
}

// value is the value of the signal o at the end of cycle c.
func (o *operand) value(h *history, c int64) (trace.Value, bool) {
	if o.sig < 0 {
		return o.v, true
	}
	x := h.at(o.sig, c)
	if x == nil || !x.v.Observed() {
		return trace.Value{}, false
	}
	if o.elem >= 0 {
		return x.v.Elems[o.elem], true
	}
	return x.v, true
}

// signalOperand is the operand of signal sig, or its element elem.
func signalOperand(h *history, sig, elem int) operand {
	ty, et := h.typeOf(sig)
	o := operand{sig: sig, elem: elem, ty: ty, et: et,
		n: h.design.Signals[sig].Len()}
	if elem >= 0 {
		o.ty, o.et = et, nil
	}
	return o
}

func (p *condParser) operand() (operand, error) {
	t := p.peek()
	if t == "" {
		return operand{}, errors.New("unexpected end")
	}
	p.i++
	switch {
	case t[0] == '\'' && len(t) == 3:
		return operand{sig: -1, kind: '\'', lit: t}, nil
	case t[0] == '"':
		return operand{sig: -1, kind: '"', lit: t[1 : len(t)-1]}, nil
	case len(t) > 2 && t[1] == '"':
		s, err := bitString(t)
		return operand{sig: -1, kind: 'x', lit: s}, err
	case t == "-" || t[0] >= '0' && t[0] <= '9':
		if t == "-" {
			t += p.peek()
			p.i++
		}
		o := operand{sig: -1, kind: '0',
			lit: strings.ReplaceAll(t, "_", "")}
		if u := strings.ToLower(p.peek()); u != "" && u[0] >= 'a' &&
			u[0] <= 'z' && u != "and" && u != "or" {
			o.unit = u
			p.i++
		}
		return o, nil
	case strings.IndexByte("()=<>,/'", t[0]) >= 0:
		return operand{}, fmt.Errorf("unexpected %s", t)
	}
	name := t
	if p.peek() == "(" {
		for p.i < len(p.toks) {
			name += p.toks[p.i]
			p.i++
			if strings.HasSuffix(name, ")") {
				break
			}
		}
	}
	sig, elem, err := p.names(name)
	if err != nil {
		return nameOperand(t, err), nil
	}
	p.read(sig)
	o := signalOperand(p.h, sig, elem)
	if strings.HasPrefix(p.peek(), "'") {
		if !strings.EqualFold(p.peek(), "'event") {
			return operand{}, fmt.Errorf("unexpected %s", p.peek())
		}
		p.i++
		o.event, p.c.ev = true, true
	}
	return o, nil
}

// nameOperand is the operand of a name that is no signal, for the reason
// err: perhaps an enumeration literal of the other side, which the
// comparison checks.
func nameOperand(name string, err error) operand {
	return operand{sig: -1, kind: 'a', lit: name, err: err}
}

// bitString expands x"0A", b"01" and o"17".
func bitString(t string) (string, error) {
	digits := strings.ReplaceAll(t[2:len(t)-1], "_", "")
	n := map[byte]int{'x': 4, 'o': 3, 'b': 1}[t[0]|0x20]
	var b strings.Builder
	for i := range len(digits) {
		c := digits[i]
		v, err := strconv.ParseUint(string(c), 16, 8)
		switch {
		case err == nil && v < 1<<n:
			for k := n - 1; k >= 0; k-- {
				b.WriteByte(byte('0' + v>>k&1))
			}
		case strings.IndexByte(trace.LogicChars, c&^0x20) >= 0 ||
			c == '-':
			c = strings.ToUpper(string(c))[0]
			b.WriteString(strings.Repeat(string(c), n))
		default:
			return "", fmt.Errorf("bad digit %q in %s", c, t)
		}
	}
	return b.String(), nil
}

// truth is a bare operand as a condition: 'event, or a boolean.
func truth(o operand) (node, error) {
	if o.sig < 0 {
		if o.kind == 'a' {
			return nil, o.err
		}
		return nil, errors.New("a literal is no condition")
	}
	if o.event {
		return func(h *history, c int64) bool {
			return changed(h, o.sig, o.elem, c)
		}, nil
	}
	if !isBoolean(o.ty) {
		return nil, errors.New("the signal is no boolean: compare it " +
			"with a value, as in q = '1'")
	}
	return func(h *history, c int64) bool {
		v, ok := o.value(h, c)
		return ok && v.Int == 1
	}, nil
}

func isBoolean(t *trace.Type) bool {
	return t != nil && t.Kind == trace.Enum && len(t.Literals) == 2 &&
		t.Literals[0] == "false" && t.Literals[1] == "true"
}

// changed reports an event on signal sig, or on its element elem, in
// cycle c.
func changed(h *history, sig, elem int, c int64) bool {
	x := h.event(sig, c)
	if x == nil {
		return false
	}
	if elem < 0 {
		return true
	}
	old := h.changes[x.prev].v
	return elem >= len(old.Elems) || elem >= len(x.v.Elems) ||
		!old.Elems[elem].Equal(x.v.Elems[elem])
}

// relation parses the relop and the right side of l.
func (p *condParser) relation(l operand) (node, error) {
	op := p.peek()
	p.i++
	r, err := p.operand()
	if err != nil {
		return nil, err
	}
	for _, o := range []*operand{&l, &r} {
		if o.sig < 0 && o.kind == 'a' && l.sig < 0 && r.sig < 0 {
			return nil, o.err
		}
	}
	switch {
	case l.sig < 0 && r.sig < 0:
		return nil, errors.New("a comparison needs a signal")
	case l.event || r.event:
		return nil, errors.New("'event is not compared")
	case r.sig < 0:
		err = r.convert(&l)
	case l.sig < 0:
		err = l.convert(&r)
	case l.ty == nil || r.ty == nil || l.ty.Kind != r.ty.Kind ||
		l.elemType().Kind != r.elemType().Kind:
		err = errors.New("the signals have different types")
	}
	if err != nil {
		return nil, err
	}
	test := func(n int) bool {
		switch op {
		case "=":
			return n == 0
		case "/=":
			return n != 0
		case "<":
			return n < 0
		case "<=":
			return n <= 0
		case ">":
			return n > 0
		}
		return n >= 0
	}
	order := op != "=" && op != "/="
	if l.ty == nil {
		l.ty, l.et = r.ty, r.et
	}
	if order && l.ty.Kind == trace.Array && (l.et == nil ||
		l.et.Kind != trace.Logic) {
		return nil, errors.New("only = and /= compare these arrays")
	}
	return func(h *history, c int64) bool {
		a, ok1 := l.value(h, c)
		b, ok2 := r.value(h, c)
		if !ok1 || !ok2 {
			return false
		}
		if order && l.ty.Kind == trace.Array || l.num != nil ||
			r.num != nil {
			x, y := l.num, r.num
			if x == nil {
				x = unsigned(a)
			}
			if y == nil {
				y = unsigned(b)
			}
			if x == nil || y == nil {
				return op == "/="
			}
			return test(x.Cmp(y))
		}
		return test(compare(l.ty, a, b))
	}, nil
}

// compare orders two values of type ty; arrays are only equal (0) or
// not.
func compare(ty *trace.Type, a, b trace.Value) int {
	switch {
	case ty.Kind == trace.Array:
		if a.Equal(b) {
			return 0
		}
		return 1
	case ty.Kind == trace.Real:
		switch {
		case a.Real < b.Real:
			return -1
		case a.Real > b.Real:
			return 1
		}
		return 0
	case a.Int < b.Int:
		return -1
	case a.Int > b.Int:
		return 1
	}
	return 0
}

// unsigned is the number a logic vector holds, nil when an element is
// not 0 or 1 (or L or H).
func unsigned(v trace.Value) *big.Int {
	n := new(big.Int)
	for _, e := range v.Elems {
		n.Lsh(n, 1)
		switch e.Logic() {
		case '1', 'H':
			n.SetBit(n, 0, 1)
		case '0', 'L':
		default:
			return nil
		}
	}
	return n
}

// convert gives the literal o the type of the signal s it is compared
// with.
func (o *operand) convert(s *operand) error {
	ty := s.ty
	bad := func(want string) error {
		return fmt.Errorf("%s is no value of the signal: want %s",
			strings.TrimSpace(o.lit+" "+o.unit), want)
	}
	if ty == nil {
		return errors.New("the signal has no type")
	}
	o.ty, o.et = s.ty, s.et
	switch ty.Kind {
	case trace.Array:
		return o.convertArray(s, bad)
	case trace.Logic:
		i := -1
		if o.kind == '\'' {
			i = strings.IndexByte(trace.LogicChars,
				strings.ToUpper(o.lit)[1])
		}
		if i < 0 {
			return bad("one of '" + trace.LogicChars + "', quoted")
		}
		o.v = trace.Int(int64(i))
	case trace.Enum:
		i := slices.IndexFunc(ty.Literals, func(l string) bool {
			return l == o.lit || o.kind == 'a' &&
				strings.EqualFold(l, o.lit)
		})
		if i < 0 {
			return bad("one of " + strings.Join(ty.Literals[:min(16,
				len(ty.Literals))], ", "))
		}
		o.v = trace.Int(int64(i))
	case trace.Integer, trace.Physical:
		n, err := strconv.ParseInt(o.lit, 10, 64)
		mult := int64(1)
		if o.unit != "" {
			i := slices.IndexFunc(ty.Units, func(u trace.Unit) bool {
				return strings.EqualFold(u.Name, o.unit)
			})
			if i < 0 {
				return bad("an integer or one with a unit")
			}
			mult = ty.Units[i].Mult
		}
		r := new(big.Int).Mul(big.NewInt(n), big.NewInt(mult))
		if o.kind != '0' || err != nil || !r.IsInt64() {
			return bad("an integer")
		}
		o.v = trace.Int(r.Int64())
	case trace.Real:
		f, err := strconv.ParseFloat(o.lit, 64)
		if o.kind != '0' || err != nil || o.unit != "" {
			return bad("a number")
		}
		o.v = trace.Float(f)
	}
	return nil
}

func (o *operand) convertArray(s *operand, bad func(string) error,
) error {
	if s.et == nil {
		return errors.New("the signal has no type")
	}
	if s.et.Kind == trace.Logic && o.kind == '0' && o.unit == "" {
		n, ok := new(big.Int).SetString(o.lit, 10)
		if !ok || n.Sign() < 0 {
			return bad("a string or a natural number")
		}
		o.num = n
		return nil
	}
	if o.kind != '"' && o.kind != 'x' {
		return bad("a string")
	}
	text := o.lit
	if o.kind == 'x' && len(text) > s.n &&
		strings.Trim(text[:len(text)-s.n], "0") == "" {
		text = text[len(text)-s.n:] // x"0A" for a 6-bit vector
	}
	if len(text) != s.n {
		return bad(strconv.Itoa(s.n) + " elements")
	}
	for i := range len(text) {
		c := text[i]
		k := -1
		switch s.et.Kind {
		case trace.Logic:
			k = strings.IndexByte(trace.LogicChars,
				strings.ToUpper(string(rune(c)))[0])
		case trace.Enum:
			k = slices.Index(s.et.Literals, "'"+string(rune(c))+"'")
		}
		if k < 0 {
			return bad("elements of its type")
		}
		o.v.Elems = append(o.v.Elems, trace.Int(int64(k)))
	}
	return nil
}
