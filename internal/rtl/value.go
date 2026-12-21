package rtl

import "strings"

// Bit is one constant bit of the IR. The five values are those of a
// Yosys RTLIL constant.
type Bit uint8

// The IR's bit values.
const (
	Zero Bit = iota // 0
	One             // 1
	X               // unknown
	Z               // high impedance: only meaningful on a tri net
	Dash            // don't care: X, but chosen by the designer
)

const bitChars = "01xz-"

// String returns the character of b: one of 0 1 x z -.
func (b Bit) String() string {
	if int(b) >= len(bitChars) {
		return "x"
	}
	return bitChars[b : b+1]
}

// Defined reports whether b is 0 or 1.
func (b Bit) Defined() bool { return b <= One }

// BitOf returns the bit written as c (0 1 x z -).
func BitOf(c byte) (Bit, bool) {
	i := strings.IndexByte(bitChars, c)
	if i < 0 {
		return X, false
	}
	return Bit(i), true
}

// Const is a constant bit vector: one of the characters 0 1 x z - per
// bit, most significant first, as VHDL and RTLIL write it. Bit indices
// count from the least significant bit (the last character).
type Const string

// Width returns the number of bits.
func (c Const) Width() int { return len(c) }

// Bit returns bit i, counted from the least significant; X outside c.
func (c Const) Bit(i int) Bit {
	if i < 0 || i >= len(c) {
		return X
	}
	b, _ := BitOf(c[len(c)-1-i])
	return b
}

// Slice returns bits lo to lo+width-1.
func (c Const) Slice(lo, width int) Const {
	return c[len(c)-lo-width : len(c)-lo]
}

// Valid reports whether every character is a bit.
func (c Const) Valid() bool {
	for i := range len(c) {
		if _, ok := BitOf(c[i]); !ok {
			return false
		}
	}
	return true
}

// Defined reports whether every bit is 0 or 1.
func (c Const) Defined() bool {
	for i := range len(c) {
		if c[i] != '0' && c[i] != '1' {
			return false
		}
	}
	return true
}

// Uint64 returns c as an unsigned number. ok is false when a bit is not
// 0 or 1 or the number needs more than 64 bits.
func (c Const) Uint64() (v uint64, ok bool) {
	for i := range len(c) {
		if v>>63 != 0 || c[i] != '0' && c[i] != '1' {
			return 0, false
		}
		v = v<<1 | uint64(c[i]-'0')
	}
	return v, true
}

// Uint returns the low width bits of v.
func Uint(width int, v uint64) Const {
	s := make([]byte, width)
	for i := range s {
		s[width-1-i] = '0'
		if i < 64 && v>>i&1 != 0 {
			s[width-1-i] = '1'
		}
	}
	return Const(s)
}

// Int returns the two's complement form of v in width bits.
func Int(width int, v int64) Const {
	s := make([]byte, width)
	for i := range s {
		s[width-1-i] = '0'
		if v>>min(i, 63)&1 != 0 {
			s[width-1-i] = '1'
		}
	}
	return Const(s)
}

// Fill returns width copies of b.
func Fill(width int, b Bit) Const {
	return Const(strings.Repeat(b.String(), width))
}

// StdLogic is one row of the value table of docs/semantics.md: what a
// std_ulogic value of the simulator is in the IR.
type StdLogic struct {
	Char byte // the VHDL character literal
	Bit  Bit  // the IR value
	// Defined: the simulator committed to a value, so the hardware must
	// have the same one. For the others any hardware value is allowed.
	Defined bool
	// Weak: a weak driver (W, L, H), which a strong one overrides.
	Weak bool
	// Uninit: never assigned (U), as opposed to a conflict (X, W).
	Uninit bool
}

// StdTable is the single table from the nine std_ulogic values to the
// five IR values, in the order of the VHDL type.
var StdTable = [9]StdLogic{
	{Char: 'U', Bit: X, Uninit: true},
	{Char: 'X', Bit: X},
	{Char: '0', Bit: Zero, Defined: true},
	{Char: '1', Bit: One, Defined: true},
	{Char: 'Z', Bit: Z, Defined: true},
	{Char: 'W', Bit: X, Weak: true},
	{Char: 'L', Bit: Zero, Defined: true, Weak: true},
	{Char: 'H', Bit: One, Defined: true, Weak: true},
	{Char: '-', Bit: Dash},
}

// Std returns the row of a std_ulogic character literal.
func Std(char byte) (StdLogic, bool) {
	for _, r := range StdTable {
		if r.Char == char {
			return r, true
		}
	}
	return StdLogic{Char: char, Bit: X}, false
}

// FromStd maps a string of std_ulogic values, leftmost (most
// significant) first, to a constant. ok is false if a character is not
// one of the nine; that bit is x.
func FromStd(s string) (c Const, ok bool) {
	ok = true
	b := make([]byte, len(s))
	for i := range b {
		r, found := Std(s[i])
		ok = ok && found
		b[i] = r.Bit.String()[0]
	}
	return Const(b), ok
}
