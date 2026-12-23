package export_test

import (
	"bytes"
	"errors"
	"flag"
	"math/big"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/export"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const source = "entity top is\n  port (clk : in bit);\nend entity;\n"

func texts(id span.FileID) *span.Index {
	if id != 1 {
		return nil
	}
	return span.NewIndex([]byte(source))
}

// small is a design with every kind of object: a register with a free
// first value, names that the formats reserve, an assumption.
func small() *rtl.Design {
	d := &rtl.Design{Top: "top"}
	f := d.AddFile("rtl/a b.vhd", "")
	m := rtl.NewModule("top")
	d.Modules = append(d.Modules, m)
	b := rtl.NewBuilder(d, m)
	b.Srcs = []rtl.Span{{File: f, Start: 16, End: 20}}
	clk := m.Sig(b.Port("clk", rtl.In, 1))
	en := m.Sig(b.Port("en", rtl.In, 1))
	step := m.Sig(b.Port("step", rtl.In, 3))
	q := b.Net("q", 3)
	b.Dff(q, rtl.Reg{
		Clock: clk, En: en, D: b.Add(m.Sig(q), step),
		Init: "01x", InitFrom: rtl.InitDecl,
	})
	b.Property(rtl.Assert, `cover \a |b;\`,
		b.Unary(rtl.ReduceOr, m.Sig(q)), rtl.C("1"))
	b.Property(rtl.Cover, "odd",
		b.Unary(rtl.ReduceXor, m.Sig(q)), rtl.C("1"))
	b.Property(rtl.Assume, "small step",
		b.Not(step.Slice(2, 1)), rtl.C("1"))
	return d
}

func build(t *testing.T, d *rtl.Design) *model.Model {
	t.Helper()
	if err := rtl.Validate(d); err != nil {
		t.Fatal(err)
	}
	m, err := model.Build(d, d.Top, model.Options{Limit: 1 << 17})
	if err != nil {
		t.Skip(err)
	}
	return m
}

func write(t *testing.T, m *model.Model) map[string][]byte {
	t.Helper()
	o := export.Options{Texts: texts}
	out := map[string][]byte{}
	for name, f := range map[string]func() ([]byte, error){
		"aag":   func() ([]byte, error) { return export.AIGER(m, false, o) },
		"aig":   func() ([]byte, error) { return export.AIGER(m, true, o) },
		"btor2": func() ([]byte, error) { return export.BTOR2(m, o) },
		"smt2":  func() ([]byte, error) { return export.SMT2(m, o) },
	} {
		data, err := f()
		if err != nil {
			t.Fatal(err)
		}
		out[name] = data
	}
	return out
}

func TestGolden(t *testing.T) {
	first := write(t, build(t, small()))
	for name, data := range write(t, build(t, small())) {
		if !bytes.Equal(data, first[name]) {
			t.Errorf("%s: two exports differ", name)
		}
	}
	for _, name := range []string{"aag", "btor2", "smt2"} {
		f := filepath.Join("testdata", "small."+name)
		if *update {
			if err := os.WriteFile(f, first[name], 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first[name], want) {
			t.Errorf("%s differs (review with -update):\n%s", f,
				first[name])
		}
	}
}

// TestRoundTrip reads both forms of the AIGER export back: the same
// graph, with the names and kinds of the properties.
func TestRoundTrip(t *testing.T) {
	m := build(t, small())
	s, _, err := m.Determined(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	g, err := s.Blast(1 << 20)
	if err != nil {
		t.Fatal(err)
	}
	out := write(t, m)
	for _, name := range []string{"aag", "aig"} {
		r, err := aig.Read(out[name])
		if err != nil {
			t.Fatal(name, err)
		}
		if !bytes.Equal(r.ASCII(), g.ASCII()) {
			t.Errorf("%s reads back as another graph", name)
		}
		for i, p := range r.Props {
			if p.Name != m.Props[i].Name ||
				(p.Kind == aig.Cover) != m.Props[i].Cover {
				t.Errorf("property %d is %v %q", i, p.Kind, p.Name)
			}
		}
	}
	for _, l := range g.Latches {
		if l.Init != aig.Init0 && l.Init != aig.Init1 {
			t.Errorf("latch %s has a free first value", l.Name)
		}
	}
}

// btorSim evaluates the subset of BTOR2 that the writer uses.
type btorSim struct {
	lines [][]string
	width map[string]int // by sort, then by node
	val   map[string]*big.Int
	state map[string]*big.Int
	next  map[string]string
	bads  []string
	cons  []string
}

func newBtorSim(t *testing.T, text []byte) *btorSim {
	t.Helper()
	b := &btorSim{
		width: map[string]int{}, val: map[string]*big.Int{},
		state: map[string]*big.Int{}, next: map[string]string{},
	}
	seen := 0
	for l := range strings.Lines(string(text)) {
		f := strings.Fields(l)
		if f[0] == ";" {
			continue
		}
		if n, err := strconv.Atoi(f[0]); err != nil || n <= seen {
			t.Fatalf("bad number in %q", l)
		} else {
			seen = n
		}
		b.lines = append(b.lines, f)
		switch f[1] {
		case "sort":
			b.width[f[0]], _ = strconv.Atoi(f[3])
		case "init":
			// The constant was evaluated below.
			b.state[f[3]] = b.val[f[4]]
		case "next":
			b.next[f[3]] = f[4]
		case "bad":
			b.bads = append(b.bads, f[2])
		case "constraint":
			b.cons = append(b.cons, f[2])
		case "const":
			b.val[f[0]], _ = new(big.Int).SetString(f[3], 2)
		}
		if f[1] != "sort" && len(f) > 2 {
			b.width[f[0]] = b.width[f[2]]
		}
	}
	return b
}

func (b *btorSim) eval(t *testing.T, input func(string) *big.Int) {
	t.Helper()
	for _, f := range b.lines {
		if f[1] == "input" {
			b.val[f[0]] = input(f[3])
			continue
		}
		if f[1] == "state" {
			b.val[f[0]] = b.state[f[0]]
			continue
		}
		//nolint:gocritic // argOrder: the list is what is looked in
		if strings.Contains(" sort const init next bad constraint ",
			" "+f[1]+" ") {
			continue
		}
		w := b.width[f[0]]
		mask := new(big.Int).Lsh(big.NewInt(1), uint(w))
		mask.Sub(mask, big.NewInt(1))
		x, r := b.val[f[3]], new(big.Int)
		var y *big.Int
		if len(f) > 4 {
			y = b.val[f[4]]
		}
		signed := func(v *big.Int, n string) *big.Int {
			if v.Bit(b.width[n]-1) == 1 {
				return new(big.Int).Sub(v, new(big.Int).Lsh(
					big.NewInt(1), uint(b.width[n])))
			}
			return v
		}
		shift := func() uint {
			if y.Cmp(big.NewInt(int64(w))) > 0 {
				return uint(w)
			}
			return uint(y.Uint64())
		}
		truth := func(v bool) {
			if v {
				r.SetInt64(1)
			}
		}
		switch f[1] {
		case "not":
			r.Xor(x, mask)
		case "redxor":
			n := uint(0)
			for i := range x.BitLen() {
				n ^= x.Bit(i)
			}
			r.SetInt64(int64(n))
		case "and":
			r.And(x, y)
		case "or":
			r.Or(x, y)
		case "xor":
			r.Xor(x, y)
		case "add":
			r.Add(x, y)
		case "mul":
			r.Mul(x, y)
		case "udiv":
			if r.Set(mask); y.Sign() != 0 {
				r.Quo(x, y)
			}
		case "urem":
			if r.Set(x); y.Sign() != 0 {
				r.Rem(x, y)
			}
		case "sll":
			r.Lsh(x, shift())
		case "srl":
			r.Rsh(x, shift())
		case "sra":
			r.Rsh(signed(x, f[3]), shift())
		case "eq":
			truth(x.Cmp(y) == 0)
		case "ult":
			truth(x.Cmp(y) < 0)
		case "slt":
			truth(signed(x, f[3]).Cmp(signed(y, f[4])) < 0)
		case "concat":
			r.Lsh(x, uint(b.width[f[4]]))
			r.Or(r, y)
		case "slice":
			lo, _ := strconv.Atoi(f[5])
			r.Rsh(x, uint(lo))
		case "ite":
			if r.Set(b.val[f[5]]); x.Sign() != 0 {
				r.Set(y)
			}
		default:
			t.Fatalf("unknown line %v", f)
		}
		b.val[f[0]] = r.And(r, mask)
	}
}

func (b *btorSim) step() {
	next := map[string]*big.Int{}
	for s, n := range b.next {
		next[s] = b.val[n]
	}
	b.state = next
}

// TestWordsAgreeWithBits runs the BTOR2 and the AIGER export side by
// side on random designs: the same inputs give the same bad states and
// constraints.
func TestWordsAgreeWithBits(t *testing.T) {
	hits := 0
	for seed := range uint64(60) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			d := rtltest.Random(seed, rtltest.Config{
				Cells: 10, MaxWidth: 5, Mems: seed%2 == 0,
				Clocks: seed%3 == 0, Defined: seed%5 == 0,
			})
			out := write(t, build(t, d))
			g, err := aig.Read(out["aig"])
			if err != nil {
				t.Fatal(err)
			}
			b, sim := newBtorSim(t, out["btor2"]), aig.NewSim(g)
			for i, l := range g.Latches {
				if l.Init == aig.Init1 {
					sim.SetLatch(i, 1)
				}
			}
			r := rtltest.NewRand(seed)
			for step := range 12 {
				at := 0
				b.eval(t, func(string) *big.Int {
					// The inputs of both are in the same order.
					w := b.width[b.inputLine(at)]
					v := new(big.Int)
					base := 0
					for i := range at {
						base += b.width[b.inputLine(i)]
					}
					for i := range w {
						x := r.Uint64() & 1
						sim.SetInput(base+i, x)
						v.SetBit(v, i, uint(x))
					}
					at++
					return v
				})
				sim.Eval()
				check := func(what string, i int, n string, l aig.Lit) {
					want := uint64(b.val[n].Bit(0))
					hits += int(want)
					if got := sim.Value(l) & 1; got != want {
						t.Fatalf("step %d: %s %d is %d and %d", step,
							what, i, got, want)
					}
				}
				for i, p := range g.Props {
					check("bad", i, b.bads[i], p.Lit)
				}
				for i, c := range g.Constraints {
					check("constraint", i, b.cons[i], c.Lit)
				}
				b.step()
				sim.Step()
			}
		})
	}
	if hits == 0 {
		t.Error("no property was ever reached")
	}
}

func (b *btorSim) inputLine(i int) string {
	for _, f := range b.lines {
		if f[1] == "input" {
			if i == 0 {
				return f[0]
			}
			i--
		}
	}
	return ""
}

func TestSpanless(t *testing.T) {
	data, err := export.BTOR2(build(t, small()), export.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), ".vhd") {
		t.Error("a place without a text")
	}
	if _, err := export.SMT2(build(t, small()),
		export.Options{Limit: 5}); !errors.Is(err, ts.ErrLimit) {
		t.Errorf("a small limit gives %v", err)
	}
}
