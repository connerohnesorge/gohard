package aig

import (
	"fmt"
	"strings"
)

// Read parses an AIGER 1.9 file, ASCII or binary, of at most
// DefaultMaxVars variables. Nodes are kept as the file has them, so
// writing the graph gives the file back up to numbering. An error names
// the byte offset. Comments are dropped.
func Read(data []byte) (*Graph, error) {
	return ReadLimit(data, DefaultMaxVars)
}

// ReadLimit is Read with a limit on the variables: a binary file of a
// few bytes can declare any number of inputs.
func ReadLimit(data []byte, maxVars int) (*Graph, error) {
	r := &reader{data: data, g: New()}
	if err := r.read(min(maxVars, MaxNodes-1)); err != nil {
		return nil, err
	}
	return r.g, nil
}

type reader struct {
	data []byte
	pos  int
	g    *Graph
	vars []Lit // file variable -> literal, unset when undefined
	def  []bool
}

func (r *reader) errf(format string, args ...any) error {
	return fmt.Errorf("aiger: byte %d: %s", r.pos,
		fmt.Sprintf(format, args...))
}

// num reads a decimal number no larger than limit.
func (r *reader) num(limit uint64) (uint64, error) {
	start, v := r.pos, uint64(0)
	for r.pos < len(r.data) {
		c := r.data[r.pos]
		if c < '0' || c > '9' {
			break
		}
		if v = v*10 + uint64(c-'0'); v > limit {
			return 0, r.errf("the number is larger than %d", limit)
		}
		r.pos++
	}
	if r.pos == start {
		return 0, r.errf("expected a number")
	}
	return v, nil
}

func (r *reader) peek(c byte) bool {
	return r.pos < len(r.data) && r.data[r.pos] == c
}

func (r *reader) expect(c byte) error {
	if !r.peek(c) {
		return r.errf("expected %q", c)
	}
	r.pos++
	return nil
}

// header holds the counts M I L O A B C J F.
type header [9]int

func (r *reader) read(maxVars int) error {
	var binary bool
	switch s := string(r.data[:min(4, len(r.data))]); s {
	case "aag ":
	case "aig ":
		binary = true
	default:
		return r.errf("not an AIGER file")
	}
	r.pos = 3
	var h header
	for i := range h {
		if i >= 5 && !r.peek(' ') {
			break
		}
		if err := r.expect(' '); err != nil {
			return err
		}
		limit := uint64(maxVars)
		if i >= 5 || i == 3 {
			limit = MaxNodes
		}
		v, err := r.num(limit)
		if err != nil {
			return err
		}
		h[i] = int(v)
	}
	if err := r.expect('\n'); err != nil {
		return err
	}
	if h[1]+h[2]+h[4] > h[0] || binary && h[1]+h[2]+h[4] != h[0] {
		return r.errf("the variable count does not match the sections")
	}
	r.vars = make([]Lit, h[0]+1)
	r.def = make([]bool, h[0]+1)
	r.def[0] = true
	next, err := r.leaves(h, binary)
	if err != nil {
		return err
	}
	roots, sizes, err := r.roots(h)
	if err != nil {
		return err
	}
	if binary {
		err = r.binaryAnds(h)
	} else {
		err = r.asciiAnds(h)
	}
	if err != nil {
		return err
	}
	if err := r.finish(h, next, roots, sizes); err != nil {
		return err
	}
	return r.symbols()
}

// define gives file variable v the literal l.
func (r *reader) define(v uint64, l Lit) error {
	if v&1 != 0 || r.def[v>>1] {
		return r.errf("literal %d cannot be defined here", v)
	}
	r.def[v>>1] = true
	r.vars[v>>1] = l
	return nil
}

// lit reads a literal.
func (r *reader) lit(h header) (uint64, error) {
	return r.num(uint64(h[0])*2 + 1)
}

// line reads a literal and the end of its line.
func (r *reader) line(h header) (uint64, error) {
	v, err := r.lit(h)
	if err != nil {
		return 0, err
	}
	return v, r.expect('\n')
}

// leaves reads the inputs and latches and returns the next states as
// file literals.
func (r *reader) leaves(h header, binary bool) ([]uint64, error) {
	for i := range h[1] {
		v := uint64(i+1) * 2
		if !binary {
			var err error
			if v, err = r.line(h); err != nil {
				return nil, err
			}
		}
		if err := r.define(v, r.g.AddInput("")); err != nil {
			return nil, err
		}
	}
	var next []uint64
	for i := range h[2] {
		v := uint64(h[1]+i+1) * 2
		var err error
		if !binary {
			if v, err = r.lit(h); err != nil {
				return nil, err
			}
			if err := r.expect(' '); err != nil {
				return nil, err
			}
		}
		n, err := r.lit(h)
		if err != nil {
			return nil, err
		}
		init := Init0
		if r.peek(' ') {
			r.pos++
			reset, err := r.lit(h)
			switch {
			case err != nil:
				return nil, err
			case reset == v:
				init = InitFree
			case reset == 1:
				init = Init1
			case reset != 0:
				return nil, r.errf("%d is not a reset value", reset)
			}
		}
		if err := r.expect('\n'); err != nil {
			return nil, err
		}
		if err := r.define(v, r.g.AddLatch("", init)); err != nil {
			return nil, err
		}
		next = append(next, n)
	}
	return next, nil
}

// roots reads the outputs, bad states, constraints, justice sizes and
// literals, and fairness constraints, all as file literals.
func (r *reader) roots(h header) (lits []uint64, sizes []int, err error) {
	read := func(n int) error {
		for range n {
			v, err := r.line(h)
			if err != nil {
				return err
			}
			lits = append(lits, v)
		}
		return nil
	}
	if err := read(h[3] + h[5] + h[6]); err != nil {
		return nil, nil, err
	}
	total := 0
	for range h[7] {
		n, err := r.num(MaxNodes)
		if err != nil {
			return nil, nil, err
		}
		if err := r.expect('\n'); err != nil {
			return nil, nil, err
		}
		if total += int(n); total > MaxNodes {
			return nil, nil, r.errf("too many justice literals")
		}
		sizes = append(sizes, int(n))
	}
	if err := read(total + h[8]); err != nil {
		return nil, nil, err
	}
	return lits, sizes, nil
}

func (r *reader) get(v uint64) (Lit, error) {
	if !r.def[v>>1] {
		return 0, r.errf("literal %d is not defined", v)
	}
	return r.vars[v>>1].NotIf(v&1 != 0), nil
}

func (r *reader) delta() (uint64, error) {
	var v uint64
	for shift := 0; ; shift += 7 {
		if r.pos >= len(r.data) {
			return 0, r.errf("the AND section is cut short")
		}
		c := r.data[r.pos]
		if shift > 28 || shift == 28 && c > 0xf {
			return 0, r.errf("the delta is too large")
		}
		r.pos++
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, nil
		}
	}
}

func (r *reader) binaryAnds(h header) error {
	for i := range h[4] {
		lhs := uint64(h[1]+h[2]+i+1) * 2
		d0, err := r.delta()
		if err != nil {
			return err
		}
		d1, err := r.delta()
		if err != nil {
			return err
		}
		if d0 == 0 || d0 > lhs || d1 > lhs-d0 {
			return r.errf("AND %d is not above its fanins", lhs)
		}
		a, b := lhs-d0, lhs-d0-d1
		x := r.vars[a>>1].NotIf(a&1 != 0)
		y := r.vars[b>>1].NotIf(b&1 != 0)
		if err := r.define(lhs, r.g.rawAnd(x, y)); err != nil {
			return err
		}
	}
	return nil
}

// asciiAnds reads the AND section, whose lines may come in any order,
// and adds the nodes fanins first.
func (r *reader) asciiAnds(h header) error {
	type gate struct{ lhs, a, b uint64 }
	var gates []gate
	at := make([]int, h[0]+1) // variable -> gate index + 1
	for range h[4] {
		var g gate
		var err error
		if g.lhs, err = r.lit(h); err != nil {
			return err
		}
		if g.lhs&1 != 0 || r.def[g.lhs>>1] || at[g.lhs>>1] != 0 {
			return r.errf("literal %d cannot be defined here", g.lhs)
		}
		for _, p := range []*uint64{&g.a, &g.b} {
			if err := r.expect(' '); err != nil {
				return err
			}
			if *p, err = r.lit(h); err != nil {
				return err
			}
		}
		if err := r.expect('\n'); err != nil {
			return err
		}
		gates = append(gates, g)
		at[g.lhs>>1] = len(gates)
	}
	open := make([]bool, len(gates))
	var stack []int
	for i := range gates {
		stack = append(stack, i)
		for len(stack) > 0 {
			k := stack[len(stack)-1]
			g := gates[k]
			if r.def[g.lhs>>1] {
				stack = stack[:len(stack)-1]
				continue
			}
			ready := true
			for _, f := range []uint64{g.a, g.b} {
				if r.def[f>>1] {
					continue
				}
				j := at[f>>1] - 1
				if j < 0 {
					return r.errf("literal %d is not defined", f)
				}
				if open[j] || j == k {
					return r.errf("AND %d depends on itself", g.lhs)
				}
				ready = false
				stack = append(stack, j)
			}
			if !ready {
				open[k] = true
				continue
			}
			x, _ := r.get(g.a)
			y, _ := r.get(g.b)
			open[k] = false
			if err := r.define(g.lhs, r.g.rawAnd(x, y)); err != nil {
				return err
			}
		}
	}
	return nil
}

// finish resolves the file literals of the latches and roots.
func (r *reader) finish(h header, next, roots []uint64,
	sizes []int) error {
	for i, v := range next {
		l, err := r.get(v)
		if err != nil {
			return err
		}
		r.g.Latches[i].Next = l
	}
	lits := make([]Lit, len(roots))
	for i, v := range roots {
		l, err := r.get(v)
		if err != nil {
			return err
		}
		lits[i] = l
	}
	take := func(n int) []Lit {
		ls := lits[:n:n]
		lits = lits[n:]
		return ls
	}
	for _, l := range take(h[3]) {
		r.g.AddOutput("", l)
	}
	for _, l := range take(h[5]) {
		r.g.AddBad("", l)
	}
	for _, l := range take(h[6]) {
		r.g.AddConstraint("", l)
	}
	for _, n := range sizes {
		r.g.AddJustice("", take(n)...)
	}
	for _, l := range take(h[8]) {
		r.g.AddFairness("", l)
	}
	return nil
}

// symbols reads the symbol table, up to a comment or the end.
func (r *reader) symbols() error {
	g := r.g
	seen := map[string]bool{}
	for r.pos < len(r.data) {
		kind := r.data[r.pos]
		if kind == 'c' && (r.pos+1 == len(r.data) ||
			r.data[r.pos+1] == '\n') {
			return nil
		}
		start := r.pos
		if !strings.ContainsRune("ilobcjf", rune(kind)) {
			return r.errf("expected a symbol or a comment")
		}
		r.pos++
		n, err := r.num(MaxNodes)
		if err != nil {
			return err
		}
		if key := string(r.data[start:r.pos]); seen[key] {
			return r.errf("symbol %s appears twice", key)
		} else {
			seen[key] = true
		}
		if err := r.expect(' '); err != nil {
			return err
		}
		end := r.pos
		for end < len(r.data) && r.data[end] != '\n' {
			end++
		}
		if end == len(r.data) {
			return r.errf("the symbol table is cut short")
		}
		name := string(r.data[r.pos:end])
		if !g.setName(kind, int(n), name) {
			return r.errf("there is no %c%d", kind, n)
		}
		r.pos = end + 1
	}
	return nil
}

func (g *Graph) setName(kind byte, i int, name string) bool {
	set := func(n int, at func() *string) bool {
		if i >= n {
			return false
		}
		*at() = name
		return true
	}
	switch kind {
	case 'i':
		return set(len(g.Inputs),
			func() *string { return &g.Inputs[i].Name })
	case 'l':
		return set(len(g.Latches),
			func() *string { return &g.Latches[i].Name })
	case 'o':
		return set(len(g.Outputs),
			func() *string { return &g.Outputs[i].Name })
	case 'c':
		return set(len(g.Constraints),
			func() *string { return &g.Constraints[i].Name })
	case 'j':
		return set(len(g.Justice),
			func() *string { return &g.Justice[i].Name })
	case 'f':
		return set(len(g.Fairness),
			func() *string { return &g.Fairness[i].Name })
	}
	if i >= len(g.Props) {
		return false
	}
	if rest, ok := strings.CutPrefix(name, coverPrefix); ok {
		g.Props[i].Kind, name = Cover, rest
	} else if rest, ok := strings.CutPrefix(name, badPrefix); ok &&
		marked(rest) {
		name = rest
	}
	g.Props[i].Name = name
	return true
}
