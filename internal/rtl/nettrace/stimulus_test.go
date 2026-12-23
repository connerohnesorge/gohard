package nettrace

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// TestEncodeInteger: a value the net is too narrow for is an error. Cut
// to the width, it would agree with hardware that lost the same bits.
func TestEncodeInteger(t *testing.T) {
	natural := &rtl.Type{Kind: rtl.IntType, Low: 0, High: 15}
	signed := &rtl.Type{Kind: rtl.IntType, Low: -8, High: 7}
	for _, x := range []struct {
		v    int64
		as   *rtl.Type
		want rtl.Const // "" for an error
	}{
		{15, natural, "1111"}, {16, natural, ""}, {-1, natural, ""},
		{7, signed, "0111"}, {-8, signed, "1000"}, {8, signed, ""},
		{-9, signed, ""}, {15, nil, "1111"}, {-8, nil, "1000"},
		{16, nil, ""}, {-9, nil, ""},
	} {
		got, err := encode(nil, nil, &trace.Type{Kind: trace.Integer},
			trace.Value{Int: x.v}, x.as, 4)
		if got != x.want || (err != nil) != (x.want == "") {
			t.Errorf("%d: got %q, %v; want %q", x.v, got, err, x.want)
		}
	}
}

// TestEncodeEnum: a literal is taken by its name, as the trace may be of
// an older text of the design with the literals in another order.
func TestEncodeEnum(t *testing.T) {
	d := &rtl.Design{}
	as := &rtl.Type{Name: "cmd_t", Kind: rtl.EnumType, Width: 2,
		Literals: []rtl.Literal{{Name: "nop", Code: "00"},
			{Name: "dec", Code: "01"}, {Name: "'a'", Code: "10"},
			{Name: "'A'", Code: "11"}}}
	ty := &trace.Type{Kind: trace.Enum,
		Literals: []string{"NOP", "inc", "dec", "'A'"}}
	for i, want := range []rtl.Const{"00", "", "01", "11"} {
		got, err := encode(nil, d, ty, trace.Value{Int: int64(i)}, as, 2)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%s: got %q, %v; want %q", ty.Literals[i], got, err,
				want)
		}
	}
}
