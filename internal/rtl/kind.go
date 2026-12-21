package rtl

// Kind is the kind of a cell. The set is closed: adding a kind changes
// the version in Magic and docs/rtl-ir.md.
type Kind uint8

// The cell kinds. Operands named below are fields of Cell; "w" is the
// width of the output Y.
const (
	NoKind Kind = iota // a removed cell

	// Unary: A.
	Not       // w = |A|
	Neg       // two's complement, w = |A|
	ReduceAnd // w = 1
	ReduceOr  // w = 1
	ReduceXor // w = 1

	// Bitwise and additive: A, B, all of width w.
	And
	Or
	Xor
	Xnor
	Add
	Sub

	// Multiplicative.
	Mul      // A, B any width, extended to w by Signed
	Div      // truncating, VHDL "/"; |A| = |B| = w
	Mod      // remainder with the sign of A, VHDL "rem"
	ModFloor // remainder with the sign of B, VHDL "mod"
	Macc     // A*B + C, or C - A*B if Sub; operands extended to w

	// Shifts: |A| = w, B an unsigned amount of any width.
	Shl  // fills with 0
	Shr  // fills with 0
	Sshr // fills with the sign bit of A
	// Shiftx selects Y = A[B+w-1:B]; bits outside A are x.
	Shiftx

	// Comparisons: |A| = |B|, w = 1, Signed selects the number format.
	Eq
	Ne
	Lt
	Le
	Gt
	Ge

	// Selection.
	Mux   // S ? B : A, |S| = 1
	Pmux  // A if S = 0, slice i of B if only S[i] is 1, else x
	Bmux  // slice number S of A, |A| = w << |S|
	Demux // A in slice number S of Y, 0 elsewhere, w = |A| << |S|

	// Tribuf drives A onto Bus while S is 1. The only driver of tri
	// nets besides inout ports.
	Tribuf

	// State.
	Dff   // Reg, output Y
	Latch // Reg without Clock, output Y
	Mem   // Mem

	// Inst instantiates another module, a black box or a primitive.
	Inst

	// Properties: A (1 bit) must hold, is assumed, or can hold,
	// whenever S (1 bit) is 1 in a settled state.
	Assert
	Assume
	Cover

	kindEnd
)

type kindInfo struct {
	name  string // text form
	yosys string // the cell type of the RTLIL library
}

var kinds = [kindEnd]kindInfo{
	NoKind:    {"none", ""},
	Not:       {"not", "$not"},
	Neg:       {"neg", "$neg"},
	ReduceAnd: {"reduce_and", "$reduce_and"},
	ReduceOr:  {"reduce_or", "$reduce_or"},
	ReduceXor: {"reduce_xor", "$reduce_xor"},
	And:       {"and", "$and"},
	Or:        {"or", "$or"},
	Xor:       {"xor", "$xor"},
	Xnor:      {"xnor", "$xnor"},
	Add:       {"add", "$add"},
	Sub:       {"sub", "$sub"},
	Mul:       {"mul", "$mul"},
	Div:       {"div", "$div"},
	Mod:       {"mod", "$mod"},
	ModFloor:  {"modfloor", "$modfloor"},
	Macc:      {"macc", "$macc_v2"},
	Shl:       {"shl", "$shl"},
	Shr:       {"shr", "$shr"},
	Sshr:      {"sshr", "$sshr"},
	Shiftx:    {"shiftx", "$shiftx"},
	Eq:        {"eq", "$eq"},
	Ne:        {"ne", "$ne"},
	Lt:        {"lt", "$lt"},
	Le:        {"le", "$le"},
	Gt:        {"gt", "$gt"},
	Ge:        {"ge", "$ge"},
	Mux:       {"mux", "$mux"},
	Pmux:      {"pmux", "$pmux"},
	Bmux:      {"bmux", "$bmux"},
	Demux:     {"demux", "$demux"},
	Tribuf:    {"tribuf", "$tribuf"},
	Dff:       {"dff", "$dff"},
	Latch:     {"latch", "$dlatch"},
	Mem:       {"mem", "$mem_v2"},
	Inst:      {"inst", ""},
	Assert:    {"assert", "$assert"},
	Assume:    {"assume", "$assume"},
	Cover:     {"cover", "$cover"},
}

// String returns the name of k in the text form.
func (k Kind) String() string {
	if k >= kindEnd {
		return "none"
	}
	return kinds[k].name
}

// Yosys returns the Yosys cell type of k, "" for Inst. Registers and
// latches: see Cell.Yosys.
func (k Kind) Yosys() string {
	if k >= kindEnd {
		return ""
	}
	return kinds[k].yosys
}

// Kinds returns every cell kind in declaration order.
func Kinds() []Kind {
	out := make([]Kind, 0, kindEnd-1)
	for k := NoKind + 1; k < kindEnd; k++ {
		out = append(out, k)
	}
	return out
}

func kindOf(name string) (Kind, bool) {
	for k := NoKind + 1; k < kindEnd; k++ {
		if kinds[k].name == name {
			return k, true
		}
	}
	return NoKind, false
}

// TakesSigned reports whether Cell.Signed may be set on k. Elsewhere
// signedness makes no difference and the validator rejects it.
func (k Kind) TakesSigned() bool {
	switch k {
	case Mul, Div, Mod, ModFloor, Macc, Lt, Le, Gt, Ge:
		return true
	}
	return false
}

// Comb reports whether k is a combinational operator with output Y.
func (k Kind) Comb() bool { return k > NoKind && k < Tribuf }

// Property reports whether k is Assert, Assume or Cover.
func (k Kind) Property() bool { return k >= Assert && k <= Cover }

// Yosys returns the cell type c is exported as. For registers it is
// chosen by the reset and enable, for latches by the reset.
func (c *Cell) Yosys() string {
	if c.Reg == nil {
		return c.Kind.Yosys()
	}
	if c.Kind == Latch {
		if c.Reg.Reset == ResetNone {
			return "$dlatch"
		}
		return "$adlatch"
	}
	name := "dff"
	switch c.Reg.Reset {
	case ResetAsync:
		name = "adff"
	case ResetSync:
		name = "sdff"
	case ResetLoad:
		name = "aldff"
	}
	if len(c.Reg.En) > 0 {
		if c.Reg.EnGatesReset {
			name += "c"
		}
		name += "e"
	}
	return "$" + name
}
