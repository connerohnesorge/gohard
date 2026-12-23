package eval

import "testing"

func TestParse(t *testing.T) {
	nat := &Type{Name: "NATURAL", Kind: KindInteger,
		Range: Range{Left: 0, Right: 100, Dir: To}}
	bit := &Type{
		Name:     "BIT",
		Kind:     KindEnum,
		Range:    Range{Left: 0, Right: 1, Dir: To},
		Literals: []string{"'0'", "'1'"},
	}
	color := &Type{
		Name:     "COLOR",
		Kind:     KindEnum,
		Range:    Range{Left: 0, Right: 1, Dir: To},
		Literals: []string{"red", "green"},
	}
	vec := &Type{Name: "BIT_VECTOR", Kind: KindArray, Elem: bit,
		Index: []*Type{nat}}
	four := vec.ArraySubtype(Range{Left: 3, Right: 0, Dir: Downto})
	for _, c := range []struct {
		in   string
		t    *Type
		want string // "" for an error
	}{
		{"12", nat, "12"}, {" 1_0 ", nat, "10"}, {"101", nat, ""},
		{"x", nat, ""}, {"GREEN", color, "green"}, {"blue", color, ""},
		{"1", bit, "'1'"}, {"'1'", bit, "'1'"}, {"2", bit, ""},
		{"true", Boolean, "true"},
		{"101", vec, "101"}, {`"101"`, vec, "101"}, {`x"a"`, four, "1010"},
		{`X"a"`, vec, "1010"}, {`o"7_1"`, vec, "111001"},
		{`b"01"`, vec, "01"}, {`b"02"`, vec, ""}, {"101", four, ""},
		{`"10`, vec, ""}, {`u"1"`, vec, ""}, {"", vec, ""},
		{`a"b`, String, ""}, {`"a""b"`, String, `a"b`}, {"héy", String,
			"h\xc3\xa9y"},
		{"1", &Type{Name: "R", Kind: KindRecord}, ""},
	} {
		v, err := Parse(c.in, c.t)
		if c.in == "" && err == nil && len(v.E) == 0 {
			continue // the empty string
		}
		if err != nil {
			if c.want != "" {
				t.Errorf("%q: %v", c.in, err)
			}
			continue
		}
		got := v.Image()
		if v.T.Kind == KindArray {
			got = v.GoString()
			if v.T != String {
				got = ""
				for _, e := range v.E {
					got += string(rune('0' + e.I))
				}
			}
		}
		if got != c.want {
			t.Errorf("%q: got %q, want %q", c.in, got, c.want)
		}
	}
}
