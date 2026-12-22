package proof

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
)

// LatchLit says that a latch, given by its index, has a value.
type LatchLit struct {
	Latch int
	Value bool
}

// Clause is a disjunction of latch values.
type Clause []LatchLit

// Certificate is a proof that a property is never reached.
type Certificate struct {
	Property string // the property's name, for readers
	Index    int    // its index in Graph.Props
	Model    string // ModelHash of the graph, set by Encode and Parse
	Depth    int    // 0: the clauses exclude it; k: k-induction
	Unique   bool   // induction over paths without repeated states
	Clauses  []Clause
}

// ModelHash names a graph by its content: the SHA-256 of its binary
// AIGER file in hexadecimal.
func ModelHash(g *aig.Graph) string {
	return fmt.Sprintf("%x", sha256.Sum256(g.Binary()))
}

func compareLits(a, b LatchLit) int {
	if a.Latch != b.Latch {
		return cmp.Compare(a.Latch, b.Latch)
	}
	switch {
	case a.Value == b.Value:
		return 0
	case b.Value:
		return -1
	}
	return 1
}

// Canonical sorts the clauses and their literals and drops repetitions.
func (c *Certificate) Canonical() {
	for i, cl := range c.Clauses {
		slices.SortFunc(cl, compareLits)
		c.Clauses[i] = slices.Compact(cl)
	}
	order := func(a, b Clause) int {
		if len(a) != len(b) {
			return cmp.Compare(len(a), len(b))
		}
		return slices.CompareFunc(a, b, compareLits)
	}
	slices.SortFunc(c.Clauses, order)
	c.Clauses = slices.CompactFunc(c.Clauses,
		func(a, b Clause) bool { return order(a, b) == 0 })
}

const magic = "gohard-proof 1"

// Encode returns the text form of c, a certificate about g. It makes c
// canonical and sets c.Model.
func (c *Certificate) Encode(g *aig.Graph) []byte {
	c.Canonical()
	c.Model = ModelHash(g)
	names, _ := latchNames(g)
	var b bytes.Buffer
	fmt.Fprintf(&b, "%s\nmodel %s\nproperty %d %s\ndepth %d\n", magic,
		c.Model, c.Index, strconv.Quote(c.Property), c.Depth)
	if c.Unique {
		b.WriteString("unique\n")
	}
	for _, cl := range c.Clauses {
		b.WriteString("clause")
		for _, l := range cl {
			b.WriteByte(' ')
			if !l.Value {
				b.WriteByte('!')
			}
			b.WriteString(names[l.Latch])
		}
		b.WriteByte('\n')
	}
	b.WriteString("end\n")
	return b.Bytes()
}

// latchNames returns how a certificate writes each latch, and the
// inverse.
func latchNames(g *aig.Graph) ([]string, map[string]int) {
	count := map[string]int{}
	for _, l := range g.Latches {
		count[l.Name]++
	}
	names := make([]string, len(g.Latches))
	index := map[string]int{}
	for i, l := range g.Latches {
		names[i] = "#" + strconv.Itoa(i)
		if l.Name != "" && count[l.Name] == 1 {
			names[i] = strconv.Quote(l.Name)
		}
		index[names[i]] = i
	}
	return names, index
}

// Parse reads the text form of a certificate about g. A latch or a
// property that g does not have is an error. The model may differ from
// g's, which Stale reports: a certificate stays a proof as long as
// Check accepts it.
func Parse(data []byte, g *aig.Graph) (*Certificate, error) {
	c := &Certificate{}
	lines := strings.Split(string(data), "\n")
	at := 0
	fail := func(format string, args ...any) (*Certificate, error) {
		return nil, fmt.Errorf("proof: line %d: %s", at+1,
			fmt.Sprintf(format, args...))
	}
	// field returns the rest of the line at when it starts with key.
	field := func(key string) (string, bool) {
		if at >= len(lines) {
			return "", false
		}
		rest, ok := strings.CutPrefix(lines[at], key)
		if ok {
			at++
		}
		return rest, ok
	}
	if rest, ok := field(magic); !ok || rest != "" {
		return fail("not a proof")
	}
	var ok bool
	if c.Model, ok = field("model "); !ok {
		return fail("expected the model")
	}
	prop, ok := field("property ")
	if !ok {
		return fail("expected the property")
	}
	num, name, _ := strings.Cut(prop, " ")
	var err error
	if c.Index, err = strconv.Atoi(num); err != nil || c.Index < 0 ||
		c.Index >= len(g.Props) {
		return fail("the model has no property %q", num)
	}
	if c.Property, err = strconv.Unquote(name); err != nil {
		return fail("bad property name")
	}
	depth, _ := field("depth ")
	if c.Depth, err = strconv.Atoi(depth); err != nil || c.Depth < 0 {
		return fail("bad depth %q", depth)
	}
	if rest, ok := field("unique"); ok {
		if rest != "" {
			return fail("expected the end of the line")
		}
		c.Unique = true
	}
	_, index := latchNames(g)
	for {
		rest, ok := field("clause")
		if !ok {
			break
		}
		cl := Clause{}
		for rest != "" {
			if rest[0] != ' ' {
				return fail("expected a space")
			}
			rest = rest[1:]
			after, neg := strings.CutPrefix(rest, "!")
			key := after
			if strings.HasPrefix(after, `"`) {
				if key, err = strconv.QuotedPrefix(after); err != nil {
					return fail("bad latch name")
				}
			} else if i := strings.IndexByte(after, ' '); i >= 0 {
				key = after[:i]
			}
			rest = after[len(key):]
			i, ok := index[key]
			if !ok {
				return fail("the model has no latch %s", key)
			}
			cl = append(cl, LatchLit{Latch: i, Value: !neg})
		}
		c.Clauses = append(c.Clauses, cl)
	}
	if rest, ok := field("end"); !ok || rest != "" ||
		strings.Join(lines[at:], "") != "" {
		return fail("expected a clause or the end")
	}
	return c, nil
}

// Stale reports whether the certificate was written for another graph.
func (c *Certificate) Stale(g *aig.Graph) bool {
	return c.Model != ModelHash(g)
}
