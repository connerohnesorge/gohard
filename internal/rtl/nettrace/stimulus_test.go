package nettrace

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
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
