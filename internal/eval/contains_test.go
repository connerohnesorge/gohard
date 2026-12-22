package eval

import "testing"

// TestContains: a subtype contains another exactly when it has each of
// its values.
func TestContains(t *testing.T) {
	sub := func(l, r int64, d Dir) *Type {
		return &Type{Kind: KindInteger, Range: Range{Left: l, Right: r,
			Dir: d}}
	}
	for tl := int64(-2); tl <= 2; tl++ {
		for tr := int64(-2); tr <= 2; tr++ {
			for ul := int64(-2); ul <= 2; ul++ {
				for ur := int64(-2); ur <= 2; ur++ {
					for d := range 4 {
						a := sub(tl, tr, Dir(d&1))
						b := sub(ul, ur, Dir(d>>1))
						want := true
						for v := int64(-3); v <= 3; v++ {
							want = want && (!b.Range.Contains(v) ||
								a.Range.Contains(v))
						}
						if got := a.Contains(b); got != want {
							t.Fatalf("%s contains %s: %v", a.RangeText(),
								b.RangeText(), got)
						}
					}
				}
			}
		}
	}
}

// TestContainsKinds covers reals, composites and what cannot be
// compared.
func TestContainsKinds(t *testing.T) {
	r := func(lo, hi float64) *Type {
		return &Type{Kind: KindFloating, Real: RealRange{Left: lo,
			Right: hi}}
	}
	i := func(hi int64) *Type {
		return &Type{Kind: KindInteger, Range: Range{Right: hi}}
	}
	arr := func(e *Type) *Type { return &Type{Kind: KindArray, Elem: e} }
	rec := func(a, b *Type) *Type {
		return &Type{Kind: KindRecord, Fields: []Field{{Name: "a",
			Type: a}, {Name: "b", Type: b}}}
	}
	for n, c := range []struct {
		t, u *Type
		want bool
	}{
		{r(0, 1), r(0.5, 1), true},
		{r(0, 1), r(0, 1.5), false},
		{r(0, 1), r(3, 2), true}, // null
		{arr(i(7)), arr(i(7)), true},
		{arr(i(7)), arr(i(8)), false},
		{rec(i(7), r(0, 1)), rec(i(3), r(0, 1)), true},
		{rec(i(7), r(0, 1)), rec(i(3), r(0, 2)), false},
		{i(7), r(0, 99), true},
		{nil, i(9), true},
		{i(9), nil, true},
	} {
		if got := c.t.Contains(c.u); got != c.want {
			t.Errorf("case %d: %v", n, got)
		}
	}
}
