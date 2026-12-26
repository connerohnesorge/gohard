package rtl_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

func TestNamesReset(t *testing.T) {
	for name, want := range map[string]bool{
		"rst": true, "RST_N": true, "nrst": true, "sysrst": true,
		"arstn": true, "presetn": true, "Reset": true, "u1.i_rst": true,
		"burst_rst": true, "wb_rst": true,
		"first": false, "is_first_i": false, "burst": false,
		"BurstLen": false, "worst": false, "clear": false, "": false,
	} {
		if got := rtl.NamesReset(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

func TestBitName(t *testing.T) {
	d := &rtl.Design{Types: []rtl.Type{
		{Name: "l", Kind: rtl.LogicType, Width: 1},
		{Name: "v", Kind: rtl.ArrayType, Width: 2, Left: 1, Downto: true,
			Elem: "l"},
		{Name: "r", Kind: rtl.RecordType, Width: 4, Fields: []rtl.Field{
			{Name: "rst", Type: "l"}, {Name: "v", Type: "v"},
			{Name: "a", Type: "l"}}},
		{Name: "up", Kind: rtl.ArrayType, Width: 8, Left: 3, Right: 4,
			Elem: "r"},
		{Name: "down", Kind: rtl.ArrayType, Width: 8, Left: 4, Right: 3,
			Downto: true, Elem: "r"},
		{Name: "bad", Kind: rtl.RecordType, Width: 2, Fields: []rtl.Field{
			{Name: "x", Type: "none"}, {Name: "y", Type: "l"}}},
		{Name: "deep", Kind: rtl.RecordType, Width: 2, Fields: []rtl.Field{
			{Name: "x", Type: "self"}, {Name: "y", Type: "l"}}},
		{Name: "self", Kind: rtl.ArrayType, Width: 1, Elem: "self"},
	}}
	for _, c := range []struct {
		typ         string
		width, bit  int
		path, field string
		ok          bool
	}{
		{"l", 1, 0, "n", "n", true},
		{"", 1, 0, "n", "n", true},
		{"", 2, 1, "n", "n", false},
		{"v", 2, 1, "n", "n", true},
		{"r", 4, 3, "n.rst", "rst", true},
		{"r", 4, 2, "n.v(1)", "v", true},
		{"r", 4, 0, "n.a", "a", true},
		{"r", 5, 0, "n", "n", false},
		{"up", 8, 3, "n(4).rst", "rst", true},
		{"up", 8, 7, "n(3).rst", "rst", true},
		{"down", 8, 3, "n(3).rst", "rst", true},
		{"down", 8, 5, "n(4).v(0)", "v", true},
		{"deep", 2, 1, "n", "n", false},
		{"bad", 2, 0, "n", "n", false},
		{"self", 1, 0, "n", "n", true},
	} {
		path, field, ok := d.BitName(&rtl.Net{Name: "n", Width: c.width,
			Type: c.typ}, c.bit)
		if path != c.path || field != c.field || ok != c.ok {
			t.Errorf("%s bit %d: %s %s %v", c.typ, c.bit, path, field, ok)
		}
	}
}
