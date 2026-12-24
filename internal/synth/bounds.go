package synth

import (
	"errors"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
)

// This file is about arrays whose length is a constant and whose index
// range is not: x(i + 3 downto i) with a signal i, or a function that
// returns one of two arrays with different bounds. Such a range has a
// Sym: its bounds are the numbers in it plus a word of values.floats.

var errBounds = errors.New("a use of the bounds of an array whose " +
	"direction or range depends on a signal")

// noBounds is the Sym of a range of which only the length is known.
const noBounds = -1

// floating reports whether the bounds of the array v depend on signals.
func floating(v eval.Value) bool {
	return slices.ContainsFunc(v.B,
		func(r eval.Range) bool { return r.Sym != 0 })
}

// float returns the n numbers from low on, in the direction dir.
func (vs *values) float(low word, dir eval.Dir, n int) eval.Range {
	r := downto(n)
	if dir == eval.To {
		r = eval.Range{Left: 0, Right: int64(n) - 1}
	}
	if low.base == -1 {
		r.Left, r.Right = r.Left+low.off, r.Right+low.off
		return r
	}
	for i, w := range vs.floats {
		if w.base > 0 && w.base == low.base && w.mul == low.mul &&
			w.off == low.off {
			r.Sym = int32(i + 1)
			return r
		}
	}
	vs.floats = append(vs.floats, low)
	r.Sym = int32(len(vs.floats))
	return r
}

// boundOf returns the bound i of r.
func (vs *values) boundOf(r eval.Range, i int64) (word, error) {
	switch r.Sym {
	case 0:
		return number(i), nil
	case noBounds:
		return word{}, errBounds
	}
	return vs.arith(eval.OpAdd, vs.floats[r.Sym-1], number(i))
}

// Bound implements eval.Bounded.
func (vs *values) Bound(t *eval.Type, r eval.Range, i int64) (eval.Value,
	error,
) {
	if r.Sym == 0 {
		return eval.Value{T: t, I: i}, nil
	}
	w, err := vs.boundOf(r, i)
	if err != nil {
		return eval.Value{}, err
	}
	return vs.word(t, w), nil
}

// Between implements eval.Bounded.
func (vs *values) Between(l, h eval.Value, dir eval.Dir) (eval.Range,
	error,
) {
	x, err := vs.asWord(l)
	if err != nil {
		return eval.Range{}, err
	}
	y, err := vs.asWord(h)
	if err != nil {
		return eval.Range{}, err
	}
	if dir == eval.Downto {
		x, y = y, x
	}
	n := y.off - x.off + 1
	if x.base != y.base || x.base == 0 || x.mul != y.mul || n <= 0 ||
		n > maxBits {
		return eval.Range{}, eval.NotStatic("a range whose bounds are " +
			"signals")
	}
	return vs.float(x, dir, int(n)), nil
}

// sliceBounds is the index range of a slice of n elements from l to r.
func (vs *values) sliceBounds(l, r eval.Value, dir eval.Dir, n int,
) ([]eval.Range, error) {
	if !l.HasSymbolic() && !r.HasSymbolic() {
		return []eval.Range{{Left: l.I, Right: r.I, Dir: dir}}, nil
	}
	if dir == eval.To {
		r = l
	}
	low, err := vs.asWord(r)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return []eval.Range{{Left: -1, Dir: eval.Downto, Sym: noBounds}},
			nil
	}
	return []eval.Range{vs.float(low, dir, n)}, nil
}

// minus is a - b, a constant if both are the same signal plus one.
func (vs *values) minus(a, b word) (word, error) {
	if a.base > 0 && a.base == b.base && a.mul == b.mul {
		return number(a.off - b.off), nil
	}
	return vs.arith(eval.OpSub, a, b)
}

// mergeBounds returns the index ranges of the array that is vals[i] if
// conds[i] holds and else def, nil if they all have those of def.
func (vs *values) mergeBounds(conds []bit, vals []eval.Value,
	def eval.Value,
) ([]eval.Range, error) {
	if def.Kind() != eval.KindArray {
		return nil, nil
	}
	differ := func(v eval.Value) bool {
		return v.T != nil && v.Kind() == eval.KindArray &&
			len(v.E) == len(def.E) && !slices.Equal(v.B, def.B)
	}
	if !slices.ContainsFunc(vals, differ) {
		return nil, nil
	}
	if len(def.B) != 1 {
		out := slices.Clone(def.B)
		for i := range out {
			out[i].Sym = noBounds
		}
		return out, nil
	}
	dir, n := def.B[0].Dir, len(def.E)
	none := def.B[0]
	none.Sym = noBounds
	var cs []bit
	var lows []eval.Value
	low := func(r eval.Range) (eval.Value, error) {
		return vs.Bound(eval.UniversalInteger, r, r.Low())
	}
	if def.B[0].Sym == noBounds {
		return []eval.Range{none}, nil
	}
	d, err := low(def.B[0])
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return []eval.Range{none}, nil
	}
	for i, v := range vals {
		if !differ(v) {
			if v.T == nil {
				continue
			}
			v.B = def.B
		}
		if v.B[0].Sym == noBounds {
			return []eval.Range{none}, nil
		}
		x, err := low(v.B[0])
		if err != nil {
			return nil, err
		}
		if len(v.B) != 1 || v.B[0].Dir != dir {
			return []eval.Range{none}, nil
		}
		cs, lows = append(cs, conds[i]), append(lows, x)
	}
	m, err := vs.merge(cs, lows, d)
	if err != nil {
		return nil, err
	}
	w, err := vs.asWord(m)
	if err != nil {
		return nil, err
	}
	return []eval.Range{vs.float(w, dir, n)}, nil
}
