package synth

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// The kinds of symbolic scalars this package puts into eval.Values
// (eval.SymbolicScalar). An expression only ever sees symBit, symWord
// and symMem; the others mark unassigned parts of a process's state.
const (
	// symBit is a std_ulogic, bit, boolean or other type of one bit;
	// the handle is the bit.
	symBit = iota + 1
	// symWord is an integer or a wider enumeration; the handle is an
	// index into values.words.
	symWord
	// symHold is not assigned by the process.
	symHold
	// symPart is assigned or driven under a condition; the handle is an
	// index into values.parts.
	symPart
	// symMem is a memory; the handle is its object's index.
	symMem
)

// A word is a symbolic number: the two's complement bits (unsigned if
// lo is not negative) and an interval that holds its value.
type word struct {
	bits   []bit
	lo, hi int64
	// The word is word base-1 times mul plus off, for the width of
	// slices such as x(8*i+7 downto 8*i). A word that is no such sum is
	// its own base, and a constant has the base -1.
	base     int
	mul, off int64
}

func (w word) signed() bool { return w.lo < 0 }

// A part is a scalar val that the process assigns if en, and drives
// (is not 'Z') if oe. val is concrete, symBit or symWord.
type part struct {
	en, oe bit
	val    eval.Value
}

// values holds the numbers behind the handles.
type values struct {
	g     *gates
	words []word
	ids   map[string]int
	parts []part
	pidx  map[part2]int
	// floats are what the bounds of a range with a Sym add to (bounds.go).
	floats []word
	key    []byte
	// meta is set when an expression asks whether a signal is U, X, Z,
	// W or -: the answer here is no, whatever a simulation says.
	meta bool
	// oblige is told of each runtime check of VHDL that the interval of
	// a word does not rule out; nil if nobody asks (checks.go).
	oblige func(ok bit, what string)
	// lost is told of each conversion to fewer bits that may change the
	// number: it does not while ok holds.
	lost func(ok bit, name string, from, to int)
}

type part2 struct {
	en, oe bit
	t      *eval.Type
	i      int64
	f      float64
}

func newValues(g *gates) *values {
	return &values{g: g, ids: map[string]int{}, pidx: map[part2]int{}}
}

// The errors of values that are no hardware.
var (
	errReal    = errors.New("a real number that is not a constant")
	errTime    = errors.New("a physical value that is not a constant")
	errPointer = errors.New("an access, file or protected value")
	errWide    = errors.New("the object has too many bits for " +
		"registers and is no memory")
)

func isStd(t *eval.Type) bool {
	l := t.BaseType().Literals
	return len(l) == 9 && l[0] == "'U'" && l[2] == "'0'" && l[8] == "'-'"
}

// leafWidth returns the bits of a scalar of type t.
func leafWidth(t *eval.Type) (int, error) {
	if t == nil {
		return 0, errors.New("a value without a type")
	}
	switch t.Kind {
	case eval.KindEnum:
		if isStd(t) {
			return 1, nil
		}
		return rtl.IntWidth(0, int64(len(t.BaseType().Literals))-1), nil
	case eval.KindInteger:
		r := t.Range
		if r.Sym != 0 {
			return 0, errBounds
		}
		if r.Null() {
			return 1, nil
		}
		return rtl.IntWidth(r.Low(), r.High()), nil
	case eval.KindFloating:
		return 0, errReal
	case eval.KindPhysical:
		return 0, errTime
	}
	return 0, errPointer
}

func composite(v eval.Value) bool {
	k := v.Kind()
	return k == eval.KindArray || k == eval.KindRecord
}

// maxBits bounds the bits of one object that is no memory.
const maxBits = 1 << 18

// widthOf returns the bits of a value shaped like v.
func widthOf(v eval.Value) (int, error) {
	if !composite(v) {
		return leafWidth(v.T)
	}
	if v.Kind() == eval.KindArray {
		if len(v.E) == 0 {
			return 0, nil
		}
		w, err := widthOf(v.E[0]) // all have one subtype
		return w * len(v.E), err
	}
	n := 0
	for i := range v.E {
		w, err := widthOf(v.E[i])
		if err != nil {
			return 0, err
		}
		n += w
	}
	return n, nil
}

// word interns w and returns its value of type t, or a concrete one.
func (vs *values) word(t *eval.Type, w word) eval.Value {
	if w.lo > w.hi {
		w.hi = w.lo
	}
	width := rtl.IntWidth(w.lo, w.hi)
	w.bits = extend(w.bits, width, w.signed())
	if allKnown(w.bits) {
		return eval.Value{T: t, I: signedOf(w.bits, w.signed())}
	}
	if !w.signed() {
		// Leading zeros narrow the interval.
		n := len(w.bits)
		for n > 1 && w.bits[n-1] == b0 {
			n--
		}
		if n < 63 {
			w.hi = min(w.hi, 1<<n-1)
		}
		w.bits = w.bits[:n]
	}
	k := binary.AppendVarint(vs.key[:0], w.lo)
	k = binary.AppendVarint(k, w.hi)
	for _, b := range w.bits {
		k = binary.AppendVarint(k, int64(b))
	}
	vs.key = k
	id, ok := vs.ids[string(k)]
	if !ok {
		id = len(vs.words)
		if w.base == 0 {
			w.base, w.mul = id+1, 1
		}
		vs.words = append(vs.words, w)
		vs.ids[string(k)] = id
	}
	return eval.SymbolicScalar(t, symWord, int64(id))
}

func signedOf(bs []bit, signed bool) int64 {
	return int64(toUint(extend(bs, 64, signed)))
}

// asWord returns a discrete scalar as a word. An enumeration is its
// position; '0' and '1' of std_ulogic are 2 and 3.
func (vs *values) asWord(v eval.Value) (word, error) {
	k, id := v.Symbolic()
	switch k {
	case 0:
		if v.Kind() == eval.KindFloating {
			return word{}, errReal
		}
		w := rtl.IntWidth(v.I, v.I)
		return word{bits: constBits(uint64(v.I), w), lo: v.I, hi: v.I,
			base: -1, off: v.I}, nil
	case symWord:
		return vs.words[id], nil
	case symBit:
		if isStd(v.T) {
			return word{bits: []bit{bit(id), b1}, lo: 2, hi: 3}, nil
		}
		return word{bits: []bit{bit(id)}, lo: 0, hi: 1}, nil
	}
	return word{}, errors.New("a value that is not known here")
}

// leafBits returns a scalar in the w bits of an object's leaf of the
// same type.
func (vs *values) leafBits(v eval.Value, w int) ([]bit, error) {
	k, id := v.Symbolic()
	switch k {
	case 0:
		switch v.Kind() {
		case eval.KindEnum:
			if isStd(v.T) {
				return []bit{stdBits[v.I]}, nil
			}
		case eval.KindInteger:
		case eval.KindFloating:
			return nil, errReal
		case eval.KindPhysical:
			return nil, errTime
		default:
			return nil, errPointer
		}
		return constBits(uint64(v.I), 64)[:min(w, 64)], nil
	case symBit:
		return []bit{bit(id)}, nil
	case symWord:
		x := vs.words[id]
		return extend(x.bits, w, x.signed()), nil
	case symPart:
		return vs.leafBits(vs.parts[id].val, w)
	}
	return fill(bX, w), nil
}

// leaf returns the scalar of type t held in bits.
func (vs *values) leaf(t *eval.Type, bs []bit) eval.Value {
	switch t.Kind {
	case eval.KindEnum:
		if len(bs) == 1 {
			b := bs[0]
			if isStd(t) {
				if b.isConst() {
					return eval.Value{T: t, I: int64(slices.Index(
						stdBits[:], b))}
				}
			} else if b.known() {
				return eval.Value{T: t, I: int64(b)}
			}
			return eval.SymbolicScalar(t, symBit, int64(b))
		}
		return vs.word(t, word{bits: bs, lo: 0,
			hi: int64(len(t.BaseType().Literals)) - 1})
	case eval.KindInteger:
		return vs.word(t, word{bits: bs, lo: t.Range.Low(),
			hi: t.Range.High()})
	}
	return eval.Value{T: t}
}

// flat returns the bits of v, a value shaped like shape: least
// significant first, so the last element comes first.
func (vs *values) flat(v, shape eval.Value) ([]bit, error) {
	w, err := widthOf(shape)
	if err != nil {
		return nil, err
	}
	out := make([]bit, w)
	_, err = vs.flatten(v, shape, out, w)
	return out, err
}

// flatten writes v into out[..end] from the top down and returns the
// new end.
func (vs *values) flatten(v, shape eval.Value, out []bit, end int,
) (int, error) {
	if !composite(shape) {
		w, err := leafWidth(shape.T)
		if err != nil {
			return end, err
		}
		bs, err := vs.leafBits(v, w)
		if err != nil {
			return end, err
		}
		copy(out[end-w:end], extend(bs, w, false))
		return end - w, nil
	}
	if v.F != 0 && v.E == nil {
		return end, errWholeMem(v)
	}
	if len(v.E) != len(shape.E) {
		return end, eval.LengthError(int64(len(shape.E)),
			int64(len(v.E)))
	}
	var err error
	for i := range shape.E {
		if end, err = vs.flatten(v.E[i], shape.E[i], out, end); err != nil {
			return end, err
		}
	}
	return end, nil
}

// build returns the value shaped like shape whose bits are bs.
func (vs *values) build(shape eval.Value, bs []bit) (eval.Value, error) {
	v, _, err := vs.unflatten(shape, bs, len(bs))
	return v, err
}

func (vs *values) unflatten(shape eval.Value, bs []bit, end int,
) (eval.Value, int, error) {
	if !composite(shape) {
		w, err := leafWidth(shape.T)
		if err != nil {
			return eval.Value{}, end, err
		}
		return vs.leaf(shape.T, bs[end-w:end]), end - w, nil
	}
	out := shape
	out.E = make([]eval.Value, len(shape.E))
	var err error
	for i := range shape.E {
		if out.E[i], end, err = vs.unflatten(shape.E[i], bs,
			end); err != nil {
			return eval.Value{}, end, err
		}
	}
	return out, end, nil
}

// vecBits returns a one-dimensional array of one-bit scalars as bits.
func (vs *values) vecBits(v eval.Value) ([]bit, bool) {
	if v.Kind() != eval.KindArray || v.F != 0 {
		return nil, false
	}
	out := make([]bit, len(v.E))
	for i := range v.E {
		b, ok := vs.oneBit(v.E[i])
		if !ok {
			return nil, false
		}
		out[len(v.E)-1-i] = b
	}
	return out, true
}

// oneBit returns a scalar of a one-bit type.
func (vs *values) oneBit(v eval.Value) (bit, bool) {
	k, id := v.Symbolic()
	switch {
	case k == symBit:
		return bit(id), true
	case k == symPart: // a three-state value that is read
		return vs.oneBit(vs.parts[id].val)
	case k != 0 || v.Kind() != eval.KindEnum:
		return 0, false
	case isStd(v.T):
		return stdBits[v.I], true
	case len(v.T.BaseType().Literals) <= 2:
		return bit(v.I), true
	}
	return 0, false
}

// vector returns bits as an array of type t with elements of type el
// and index range r.
func (vs *values) vector(t, el *eval.Type, r eval.Range, bs []bit,
) eval.Value {
	e := make([]eval.Value, len(bs))
	for i := range e {
		e[i] = vs.leaf(el, bs[len(bs)-1-i:len(bs)-i])
	}
	return eval.Value{T: t, B: []eval.Range{r}, E: e}
}

func downto(n int) eval.Range {
	return eval.Range{Left: int64(n) - 1, Right: 0, Dir: eval.Downto}
}

func oneTo(n int) eval.Range {
	return eval.Range{Left: 1, Right: int64(n), Dir: eval.To}
}

// hold is an unassigned scalar like v.
func hold(v eval.Value) eval.Value {
	return eval.Value{T: v.T, F: symHold}
}

// holdAll returns v with every scalar unassigned.
func holdAll(v eval.Value) eval.Value {
	if !composite(v) {
		return hold(v)
	}
	e := make([]eval.Value, len(v.E))
	for i := range e {
		if i > 0 && v.Kind() == eval.KindArray {
			e[i] = e[0]
			if !composite(v.E[i]) {
				e[i].T = v.E[i].T
			}
			continue
		}
		e[i] = holdAll(v.E[i])
	}
	v.E = e
	return v
}

// held reports whether a scalar of v may be unassigned.
func (vs *values) held(v eval.Value) bool {
	if composite(v) {
		return slices.ContainsFunc(v.E, vs.held)
	}
	k, h := v.Symbolic()
	return k == symHold || k == symPart && vs.parts[h].en != b1
}

// over returns v with q's scalars where v is not assigned.
func (vs *values) over(v, q eval.Value) (eval.Value, error) {
	m := &merger{vs: vs}
	out := v
	if err := m.over(v, q, &out); err != nil {
		return v, err
	}
	m.finish()
	return out, nil
}

func (m *merger) over(v, q eval.Value, dst *eval.Value) error {
	if !composite(v) {
		p := m.vs.split(v)
		switch {
		case p.en == b1:
			return nil
		case p.en == b0:
			*dst = q
			return nil
		case sameLeaf(p.val, q):
			*dst = p.val
			return nil
		}
		return m.queue(string(binary.AppendVarint(nil, int64(p.en))),
			[]bit{p.en}, []eval.Value{p.val}, q,
			mleaf{dst: dst, en: b1, oe: b1})
	}
	e := make([]eval.Value, len(v.E))
	dst.E = e
	for i := range e {
		e[i] = v.E[i]
		if err := m.over(v.E[i], q.E[i], &e[i]); err != nil {
			return err
		}
	}
	return nil
}

// split returns what a state leaf says.
func (vs *values) split(v eval.Value) part {
	k, id := v.Symbolic()
	switch {
	case k == symHold:
		return part{en: b0, oe: b1, val: v}
	case k == symPart:
		return vs.parts[id]
	case k == 0 && v.Kind() == eval.KindEnum && isStd(v.T) &&
		stdBits[v.I] == bZ, k == symBit && bit(id) == bZ:
		return part{en: b1, oe: b0, val: v}
	}
	return part{en: b1, oe: b1, val: v}
}

// join is the inverse of split.
func (vs *values) join(p part) eval.Value {
	switch {
	case p.en == b0:
		return hold(p.val)
	case p.oe == b0 && p.en == b1:
		if isStd(p.val.T) {
			return eval.Value{T: p.val.T, I: 4} // 'Z'
		}
		return p.val
	case p.en == b1 && p.oe == b1:
		return p.val
	}
	k := part2{p.en, p.oe, p.val.T, p.val.I, p.val.F}
	id, ok := vs.pidx[k]
	if !ok {
		id = len(vs.parts)
		vs.parts = append(vs.parts, p)
		vs.pidx[k] = id
	}
	return eval.SymbolicScalar(p.val.T, symPart, int64(id))
}

func sameLeaf(a, b eval.Value) bool { return a.I == b.I && a.F == b.F }

// merge is the state after a decision: vals[i] if conds[i] holds, else
// def. The conditions exclude each other. All values have one shape,
// except that a value of no type is not there at all.
func (vs *values) merge(conds []bit, vals []eval.Value, def eval.Value,
) (eval.Value, error) {
	// A value that does not exist on a path (a function's result before
	// its return) does not matter there.
	if def.T == nil {
		i := len(vals) - 1
		for i >= 0 && vals[i].T == nil {
			i--
		}
		if i < 0 {
			return def, nil
		}
		def = vals[i]
	}
	bounds, err := vs.mergeBounds(conds, vals, def)
	if err != nil {
		return def, err
	}
	if bounds != nil {
		def.B = bounds
	}
	var cs []bit
	var xs []eval.Value
	for i, v := range vals {
		if v.T == nil || same(v, def) {
			continue
		}
		if v.Kind() != def.Kind() || len(v.E) != len(def.E) {
			return def, eval.LengthError(int64(len(def.E)),
				int64(len(v.E)))
		}
		cs, xs = append(cs, conds[i]), append(xs, v)
	}
	if len(xs) == 0 {
		return def, nil
	}
	m := &merger{vs: vs, conds: cs}
	if !composite(def) {
		err := m.leaf(xs, &def)
		m.finish()
		return def, err
	}
	out, err := m.walk(xs, def)
	if err != nil {
		return def, err
	}
	m.finish()
	return out, nil
}

// same reports whether two values are trivially the same.
func same(a, b eval.Value) bool {
	if len(a.E) != len(b.E) {
		return false
	}
	if len(a.E) > 0 {
		return &a.E[0] == &b.E[0]
	}
	return sameLeaf(a, b)
}

// A merger collects the leaves that differ, so that all bits chosen by
// the same conditions share one multiplexer.
type merger struct {
	vs     *values
	conds  []bit
	groups []mgroup
	ens    map[string]bit
}

type mgroup struct {
	key    string
	conds  []bit
	leaves []mleaf
}

type mleaf struct {
	dst    *eval.Value
	en, oe bit
	word   bool
	lo, hi int64
	w      int
	cases  [][]bit // per condition of the group, then the default
}

func (m *merger) walk(xs []eval.Value, def eval.Value) (eval.Value,
	error,
) {
	if def.F != 0 && def.Kind() == eval.KindArray {
		return def, errWholeMem(def)
	}
	out := def
	out.E = make([]eval.Value, len(def.E))
	copy(out.E, def.E)
	sub := make([]eval.Value, len(xs))
	for i := range def.E {
		diff := false
		for j := range xs {
			if len(xs[j].E) != len(def.E) {
				return def, eval.LengthError(int64(len(def.E)),
					int64(len(xs[j].E)))
			}
			sub[j] = xs[j].E[i]
			diff = diff || !same(sub[j], def.E[i])
		}
		if !diff {
			continue
		}
		if !composite(def.E[i]) {
			if err := m.leaf(sub, &out.E[i]); err != nil {
				return def, err
			}
			continue
		}
		v, err := m.walk(sub, def.E[i])
		if err != nil {
			return def, err
		}
		out.E[i] = v
	}
	return out, nil
}

// leaf queues the choice between the scalars xs and *dst, which
// receives the result.
func (m *merger) leaf(xs []eval.Value, dst *eval.Value) error {
	vs := m.vs
	d := vs.split(*dst)
	ps := make([]part, len(xs))
	ens := make([]bit, len(xs))
	for i, x := range xs {
		ps[i] = vs.split(x)
		ens[i] = ps[i].en
	}
	en := m.control(d.en, ens)
	// Values matter only where they are assigned, and driven.
	var conds []bit
	var vals []eval.Value
	key := make([]byte, 0, len(xs)+1)
	oes := make([]bit, 0, len(xs))
	oconds := make([]bit, 0, len(xs))
	def, odef := d.val, d.oe
	have, ohave := d.en != b0 && d.oe != b0, d.en != b0
	for i, p := range ps {
		if p.en == b0 {
			continue
		}
		if !ohave {
			odef, ohave = p.oe, true
		} else {
			oes, oconds = append(oes, p.oe), append(oconds, m.conds[i])
		}
	}
	for i, p := range ps {
		use := p.en != b0 && p.oe != b0
		switch {
		case !use:
		case !have:
			def, have = p.val, true
		default:
			conds, vals = append(conds, m.conds[i]), append(vals, p.val)
			key = binary.AppendVarint(key, int64(i))
		}
	}
	oe := odef
	if len(oes) > 0 {
		oe = vs.g.pmux(odef, oconds, oes)
	}
	// Only the differing values need a multiplexer.
	diff := false
	for _, v := range vals {
		diff = diff || !sameLeaf(v, def)
	}
	if !diff {
		*dst = vs.join(part{en, oe, def})
		return nil
	}
	return m.queue(string(key), conds, vals, def,
		mleaf{dst: dst, en: en, oe: oe})
}

// queue adds the choice between vals and def to the group key.
func (m *merger) queue(key string, conds []bit, vals []eval.Value,
	def eval.Value, l mleaf,
) error {
	vs := m.vs
	l.w = 1
	if b, ok := vs.oneBit(def); ok {
		for _, v := range vals {
			c, _ := vs.oneBit(v)
			l.cases = append(l.cases, []bit{c})
		}
		l.cases = append(l.cases, []bit{b})
	} else {
		if k := def.Kind(); k != eval.KindInteger && k != eval.KindEnum {
			_, err := leafWidth(def.T)
			return err
		}
		l.word = true
		l.lo, l.hi = math.MaxInt64, math.MinInt64
		ws := make([]word, 0, len(vals)+1)
		for _, v := range append(vals, def) {
			w, err := vs.asWord(v)
			if err != nil {
				return err
			}
			l.lo, l.hi = min(l.lo, w.lo), max(l.hi, w.hi)
			ws = append(ws, w)
		}
		l.w = rtl.IntWidth(l.lo, l.hi)
		for _, w := range ws {
			l.cases = append(l.cases, extend(w.bits, l.w, w.signed()))
		}
	}
	for i := range m.groups {
		if g := &m.groups[i]; g.key == key {
			g.leaves = append(g.leaves, l)
			return nil
		}
	}
	m.groups = append(m.groups, mgroup{key, conds, []mleaf{l}})
	return nil
}

func (m *merger) control(def bit, cases []bit) bit {
	k := binary.AppendVarint(nil, int64(def))
	for _, c := range cases {
		k = binary.AppendVarint(k, int64(c))
	}
	if b, ok := m.ens[string(k)]; ok {
		return b
	}
	b := m.vs.g.pmux(def, m.conds, cases)
	if m.ens == nil {
		m.ens = map[string]bit{}
	}
	m.ens[string(k)] = b
	return b
}

func (m *merger) finish() {
	vs := m.vs
	for _, g := range m.groups {
		n := 0
		for _, l := range g.leaves {
			n += l.w
		}
		// The first leaf is the leftmost: the most significant.
		cat := func(c int) []bit {
			out := make([]bit, 0, n)
			for i := len(g.leaves) - 1; i >= 0; i-- {
				out = append(out, g.leaves[i].cases[c]...)
			}
			return out
		}
		cases := make([][]bit, len(g.conds))
		for i := range cases {
			cases[i] = cat(i)
		}
		out := vs.g.pmuxv(cat(len(g.conds)), g.conds, cases)
		at := n
		for _, l := range g.leaves {
			bs := out[at-l.w : at]
			at -= l.w
			t := l.dst.T
			var v eval.Value
			if l.word {
				v = vs.word(t, word{bits: slices.Clone(bs), lo: l.lo,
					hi: l.hi})
			} else {
				v = vs.leaf(t, bs)
			}
			*l.dst = vs.join(part{l.en, l.oe, v})
		}
	}
}
