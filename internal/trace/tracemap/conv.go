package tracemap

import (
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// Conv converts the values of a signal of one trace to values of a
// signal of another, or of a slice of it.
type Conv struct {
	from, to *trace.Trace // declarations
	ft, fe   *trace.Type
	tt, te   *trace.Type
	lo, n    int // the elements of the target, all of them by default
	sliced   bool
	codes    map[string]trace.Value
	pairs    [][2]trace.Value // the codes, in order
	fb, tb   string           // BitsOf the types
}

// ErrWidth is in the error of NewConv for two signals that differ in the
// number of their elements only.
var ErrWidth = errors.New("the widths differ")

// Slice returns the first element of signal s that m covers and their
// number; ok is false when m's slice is not in the range of s.
func Slice(s *trace.Signal, m *trace.NameMap) (lo, n int, ok bool) {
	if !m.Sliced {
		return 0, s.Len(), true
	}
	at := func(i int64) int64 {
		if s.Downto {
			return s.Left - i
		}
		return i - s.Left
	}
	a, b := at(m.Left), at(m.Right)
	size := int64(s.Len())
	if m.Downto != s.Downto && a != b || a > b || a < 0 || b >= size {
		return 0, 0, false
	}
	return int(a), int(b-a) + 1, true
}

// NewConv returns the conversion from signal i of from to signal k of
// to, or to its elements m.Left to m.Right if m has a slice. m may be
// nil. It fails when no value of one is a value of the other.
//
// Values of the same kind convert by their meaning: enumerations by the
// literal, numbers by the value. Anything made of bits (std_logic, bit
// and boolean, and arrays of them) converts bit by bit, and to or from
// an integer as a number, unsigned if the integer type has no negative
// value, or an enumeration by position. Codes of m come first.
func NewConv(from *trace.Trace, i int, to *trace.Trace, k int,
	m *trace.NameMap,
) (*Conv, error) {
	fs, ts := &from.Signals[i], &to.Signals[k]
	c := &Conv{from: from, to: to, ft: from.SignalType(i),
		tt: to.SignalType(k)}
	c.fe, c.te = from.ElemType(c.ft), to.ElemType(c.tt)
	c.fb, c.tb = BitsOf(c.ft, c.fe), BitsOf(c.tt, c.te)
	c.n = 1
	if c.tt.Kind == trace.Array {
		c.n = ts.Len()
	}
	if m != nil && m.Sliced {
		if c.tt.Kind != trace.Array {
			return nil, fmt.Errorf("%s has no elements", ts.Path)
		}
		var ok bool
		if c.lo, c.n, ok = Slice(ts, m); !ok {
			return nil, fmt.Errorf("the slice is outside the range of %s",
				ts.Path)
		}
		c.sliced = true
	}
	nf := 1
	if c.ft.Kind == trace.Array {
		nf = fs.Len()
	}
	if m != nil && len(m.Codes) > 0 {
		if err := c.addCodes(m, nf); err != nil {
			return nil, err
		}
		return c, nil
	}
	bad := fmt.Errorf("a %s (%d elements) is no %s (%d elements)",
		c.ft.Name, nf, c.tt.Name, c.n)
	switch {
	case c.fb != "" && c.tb != "":
		if nf != c.n {
			return nil, fmt.Errorf("%w: %w", ErrWidth, bad)
		}
		return c, nil
	case c.fb != "" || c.tb != "":
		// Bits on one side, a number or a position on the other.
		t, w := c.tt, nf
		if c.tb != "" {
			t, w = c.ft, c.n
		}
		if !numeric(t, w) {
			return nil, bad
		}
		return c, nil
	case (c.ft.Kind == trace.Array) != (c.tt.Kind == trace.Array):
		return nil, bad
	}
	a, b := c.ft, c.tt
	if a.Kind == trace.Array {
		a, b = c.fe, c.te
	}
	if a.Kind != b.Kind || a.Kind == trace.Enum && !shares(a, b) {
		return nil, bad
	}
	if nf != c.n {
		return nil, fmt.Errorf("%w: %w", ErrWidth, bad)
	}
	return c, nil
}

func shares(a, b *trace.Type) bool {
	for _, l := range a.Literals {
		for _, k := range b.Literals {
			if l == k {
				return true
			}
		}
	}
	return false
}

// addCodes parses the codes of m, for signals of nf and c.n elements.
func (c *Conv) addCodes(m *trace.NameMap, nf int) error {
	if c.sliced {
		return errors.New("codes for a slice")
	}
	c.codes = map[string]trace.Value{}
	for _, x := range m.Codes {
		u, err := c.from.ParseValue(c.ft, x.Value)
		if err != nil || !fits(c.ft, u, nf) {
			return fmt.Errorf("code %s: not a value of %s", x.Value,
				c.ft.Name)
		}
		v, err := c.to.ParseValue(c.tt, x.RTL)
		if err != nil || !fits(c.tt, v, c.n) {
			return fmt.Errorf("code %s: %s is not a value of %s", x.Value,
				x.RTL, c.tt.Name)
		}
		c.codes[x.Value] = v
		c.pairs = append(c.pairs, [2]trace.Value{u, v})
	}
	return nil
}

// fits reports whether v, of type t, has n elements if t is an array.
func fits(t *trace.Type, v trace.Value, n int) bool {
	return v.Observed() && (t.Kind != trace.Array || len(v.Elems) == n)
}

// TargetBits is BitsOf the type of the target.
func (c *Conv) TargetBits() string { return c.tb }

// Matches reports whether from, a value of the source, is to, a value of
// the target, when an unknown bit of from (IsUnknown) matches any value.
// It is for a value that Value cannot convert because of such a bit: the
// others must still agree.
func (c *Conv) Matches(from, to trace.Value) bool {
	if c.fb == "" || !from.Observed() || !to.Observed() {
		return false
	}
	have := Bits(c.fb, from)
	agree := func(want []byte) bool {
		return slices.EqualFunc(have, want, func(x, y byte) bool {
			return IsUnknown(x) || Strong(x) == Strong(y)
		})
	}
	switch {
	case c.pairs != nil:
		return slices.ContainsFunc(c.pairs, func(p [2]trace.Value) bool {
			return p[1].Equal(to) && agree(Bits(c.fb, p[0]))
		})
	case c.tb != "":
		return agree(Bits(c.tb, to))
	}
	want, ok := position(c.tt, to, len(have))
	return ok && agree(want)
}

// IsUnknown reports whether the std_ulogic character c is a value that
// says nothing: U, X, W or - (docs/semantics.md, Q6).
func IsUnknown(c byte) bool {
	return c == 'U' || c == 'X' || c == 'W' || c == '-'
}

// Value converts v. ok is false when the target has no such value: an X
// in a number, a code the map does not have, or a value out of range.
func (c *Conv) Value(v trace.Value) (trace.Value, bool) {
	if !v.Observed() {
		return v, true
	}
	if c.ft.Kind == trace.Array && v.Elems == nil {
		v.Elems = []trace.Value{}
	}
	if c.codes != nil {
		w, ok := c.codes[c.from.FormatValue(c.ft, v)]
		return w, ok
	}
	switch {
	case c.fb != "" && c.tb != "":
		return c.bits(Bits(c.fb, v))
	case c.fb != "":
		return c.number(Bits(c.fb, v))
	case c.tb != "":
		chars, ok := position(c.ft, v, c.n)
		if !ok {
			return trace.Value{}, false
		}
		return c.bits(chars)
	case c.ft.Kind != trace.Array:
		return scalar(c.ft, c.tt, v)
	}
	out := trace.Value{Elems: make([]trace.Value, len(v.Elems))}
	for i, e := range v.Elems {
		var ok bool
		if out.Elems[i], ok = scalar(c.fe, c.te, e); !ok {
			return trace.Value{}, false
		}
	}
	return out, true
}

// Part returns the elements of v, a value of the target signal, that
// the conversion covers.
func (c *Conv) Part(v trace.Value) trace.Value {
	if !c.sliced || !v.Observed() {
		return v
	}
	return trace.Value{Elems: v.Elems[c.lo : c.lo+c.n]}
}

// Sliced reports whether the conversion covers a slice of the target.
func (c *Conv) Sliced() bool { return c.sliced }

// Range returns the first element of the target the conversion covers
// and their number.
func (c *Conv) Range() (lo, n int) { return c.lo, c.n }

func scalar(f, t *trace.Type, v trace.Value) (trace.Value, bool) {
	switch f.Kind {
	case trace.Enum:
		l := f.Literals[v.Int]
		for i, k := range t.Literals {
			if k == l {
				return trace.Int(int64(i)), true
			}
		}
		return trace.Value{}, false
	case trace.Integer, trace.Physical:
		return v, v.Int >= t.Low && v.Int <= t.High
	}
	return v, true
}

// BitsOf is the LogicChars character of each value of t, or of its
// element type et, if the values are bits: std_ulogic, bit, boolean, and
// character types with no other literals than those of std_ulogic; "" for
// any other type.
func BitsOf(t, et *trace.Type) string {
	if t.Kind == trace.Array {
		t = et
	}
	if t.Kind == trace.Logic {
		return trace.LogicChars
	}
	if t.Kind != trace.Enum {
		return ""
	}
	if len(t.Literals) == 2 && t.Literals[0] == "false" &&
		t.Literals[1] == "true" {
		return "01"
	}
	var b strings.Builder
	for _, l := range t.Literals {
		if len(l) != 3 || l[0] != '\'' || l[2] != '\'' ||
			strings.IndexByte(trace.LogicChars, l[1]) < 0 {
			return ""
		}
		b.WriteByte(l[1])
	}
	return b.String()
}

// numeric reports whether w bits can hold a value of t.
func numeric(t *trace.Type, w int) bool {
	switch t.Kind {
	case trace.Integer:
		return w >= 1 && w <= 64
	case trace.Enum:
		return w >= 1 && w == max(1, bits.Len(uint(len(t.Literals)-1)))
	}
	return false
}

// Bits returns the LogicChars characters of v, a value of a type with
// the non-empty BitsOf m, leftmost first.
func Bits(m string, v trace.Value) []byte {
	if v.Elems == nil {
		return []byte{m[v.Int]}
	}
	chars := make([]byte, len(v.Elems))
	for i, e := range v.Elems {
		chars[i] = m[e.Int]
	}
	return chars
}

// bits is the target value of chars.
func (c *Conv) bits(chars []byte) (trace.Value, bool) {
	out := make([]trace.Value, len(chars))
	for i, x := range chars {
		p := strings.IndexByte(c.tb, x)
		if p < 0 { // a weak bit as a bit
			p = strings.IndexByte(c.tb, Strong(x))
		}
		if p < 0 {
			return trace.Value{}, false
		}
		out[i] = trace.Int(int64(p))
	}
	if c.tt.Kind == trace.Array {
		return trace.Value{Elems: out}, true
	}
	return out[0], true
}

// Strong is the value of the std_ulogic character c without its
// strength: L is 0 and H is 1, and every value that is neither is X but
// for Z.
func Strong(c byte) byte {
	switch c {
	case '0', 'L':
		return '0'
	case '1', 'H':
		return '1'
	case 'Z':
		return 'Z'
	}
	return 'X'
}

// position is the binary code of width n of a number or an enumeration
// value.
func position(t *trace.Type, v trace.Value, n int) ([]byte, bool) {
	if t.Kind == trace.Integer && n < 64 {
		lo, hi := int64(0), int64(1)<<n-1
		if t.Low < 0 {
			lo, hi = -(int64(1) << (n - 1)), int64(1)<<(n-1)-1
		}
		if v.Int < lo || v.Int > hi {
			return nil, false
		}
	}
	out := make([]byte, n)
	for i := range out {
		out[i] = '0' + byte(uint64(v.Int)>>(n-1-i)&1)
	}
	return out, true
}

// number is the inverse of position for the target type.
func (c *Conv) number(chars []byte) (trace.Value, bool) {
	var u uint64
	for _, x := range chars {
		s := Strong(x)
		if s != '0' && s != '1' {
			return trace.Value{}, false
		}
		u = u<<1 | uint64(s-'0')
	}
	n := int64(u)
	t := c.tt
	if t.Kind == trace.Enum {
		return trace.Int(n), u < uint64(len(t.Literals))
	}
	if w := len(chars); t.Low < 0 && w < 64 && u>>(w-1) == 1 {
		n -= int64(1) << w
	} else if t.Low >= 0 && n < 0 {
		return trace.Value{}, false
	}
	return trace.Int(n), n >= t.Low && n <= t.High
}
