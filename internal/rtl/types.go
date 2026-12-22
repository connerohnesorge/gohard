package rtl

import "math/bits"

// TypeKind is the kind of a Type.
type TypeKind uint8

// The type kinds.
const (
	LogicType TypeKind = iota // std_ulogic, 1 bit, nine values
	BitType                   // bit or boolean, 1 bit, two values
	EnumType
	IntType
	ArrayType
	RecordType
)

// A Type says how a VHDL value is laid out in the bits of a net, so
// that traces, counterexamples and the editor can show it as VHDL.
// Types never change what a net means. The leftmost array element and
// the first record field are in the most significant bits.
type Type struct {
	Name  string // "work.pkg.state_t"; element subtypes may add detail
	Kind  TypeKind
	Width int
	// Literals of an EnumType, in position order. The codes may be any
	// distinct constants of Width bits: binary, one-hot or the user's.
	Literals []Literal
	// Low and High bound an IntType. The value is stored unsigned if
	// Low >= 0 and else in two's complement, in IntWidth bits.
	Low, High int64
	// Left, Right and Elem describe an ArrayType.
	Left, Right int64
	Downto      bool
	Elem        string
	// Fields of a RecordType.
	Fields []Field
}

// A Literal is one enumeration value and its code.
type Literal struct {
	Name string
	Code Const
}

// A Field is one record field.
type Field struct{ Name, Type string }

// Type returns the type called name, or nil.
func (d *Design) Type(name string) *Type {
	for i := range d.Types {
		if d.Types[i].Name == name {
			return &d.Types[i]
		}
	}
	return nil
}

// Elems returns the number of elements of an array type.
func (t *Type) Elems() int64 {
	// Compared first: the difference of far bounds overflows.
	if t.Downto && t.Left < t.Right || !t.Downto && t.Right < t.Left {
		return 0
	}
	if t.Downto {
		return max(0, t.Left-t.Right+1)
	}
	return max(0, t.Right-t.Left+1)
}

// IntWidth returns the bits an integer of the range low to high takes,
// at least 1: "0 to 1000" takes 10 and "-1 to 4" takes 4.
func IntWidth(low, high int64) int {
	if low >= 0 {
		return max(1, bits.Len64(uint64(max(high, 0))))
	}
	n := bits.Len64(uint64(^low))
	if high > 0 {
		n = max(n, bits.Len64(uint64(high)))
	}
	return n + 1
}

// BinaryCodes returns the default encoding of an enumeration of n
// literals: position numbers in IntWidth(0, n-1) bits.
func BinaryCodes(n int) []Const {
	out := make([]Const, n)
	w := IntWidth(0, int64(n-1))
	for i := range out {
		out[i] = Uint(w, uint64(i))
	}
	return out
}
