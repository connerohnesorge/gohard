package diff

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/fst"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracetest"
)

func decode(t testing.TB, s string) *trace.Trace {
	t.Helper()
	x, err := trace.Decode([]byte(s))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

const head = `gohard-trace 1
testbench tb
end 40
type std_logic logic
type std_logic_vector array std_logic
signal tb.clk std_logic signal
signal tb.q std_logic_vector signal 1 downto 0
process 1 tb.a
process 2 tb.b
0 0 tb.clk 0 -
`

func clocked(q string) string {
	return head + q
}

func show(r *Report) string {
	var b strings.Builder
	for _, d := range r.Divergences {
		fmt.Fprintf(&b, "%s %d/%d #%d %s=%s %s=%s\n", d.Kind, d.Time,
			d.Delta, d.Sample, d.A.Signal, d.A.Value, d.B.Signal,
			d.B.Value)
	}
	return b.String()
}

// TestModes: what each mode sees in the same two runs.
func TestModes(t *testing.T) {
	a := clocked(`0 0 tb.q 00 -
10 0 tb.clk 1 p1
10 1 tb.q 01 p2
20 0 tb.clk 0 p1
30 0 tb.clk 1 p1
30 1 tb.q 10 p2
`)
	for _, c := range []struct {
		name, b              string
		exact, settled, edge string
	}{
		{"same", a, "", "", ""},
		{"delta", strings.Replace(a, "10 1 tb.q", "10 2 tb.q", 1),
			"value 10/1 #0 tb.q=01 tb.q=\nvalue 10/2 #0 tb.q= tb.q=01\n",
			"", ""},
		{"driver", strings.Replace(a, "01 p2", "01 p1", 1),
			"driver 10/1 #0 tb.q=01 tb.q=01\n", "", ""},
		{"glitch", strings.Replace(a, "10 1 tb.q 01 p2\n",
			"10 1 tb.q 11 p2\n10 2 tb.q 01 p2\n", 1),
			"value 10/1 #0 tb.q=01 tb.q=11\n" +
				"value 10/2 #0 tb.q= tb.q=01\n", "", ""},
		// Between the edges, so no register sees it.
		{"between", strings.Replace(a, "10 1 tb.q 01 p2\n",
			"10 1 tb.q 11 p2\n15 0 tb.q 01 p2\n", 1),
			"", "value 10/0 #0 tb.q=01 tb.q=11\n", ""},
		{"loaded", strings.Replace(a, "q 01", "q 11", 1),
			"value 10/1 #0 tb.q=01 tb.q=11\n",
			"value 10/0 #0 tb.q=01 tb.q=11\n",
			"value 30/0 #1 tb.q=01 tb.q=11\n"},
	} {
		x, y := decode(t, a), decode(t, c.b)
		for _, m := range []struct {
			o    Options
			want string
		}{
			{Options{Mode: Exact}, c.exact},
			{Options{Mode: Settled}, c.settled},
			{Options{Mode: Sampled, Clock: "TB.CLK"}, c.edge},
		} {
			if c.name == "between" && m.o.Mode == Exact {
				continue
			}
			m.o.Max = -1
			r, err := Traces(x, y, m.o)
			if err != nil {
				t.Fatal(err)
			}
			if got := show(r); got != m.want {
				t.Errorf("%s, %s:\n%swant\n%s", c.name, m.o.Mode, got,
					m.want)
			}
			if r.Same() != (m.want == "") || r.Signals != 2 {
				t.Errorf("%s: %+v", c.name, r)
			}
		}
	}
}

// TestUnknown: the X-tolerant modes, as -sim-gold and -sim-gate of the
// Yosys pass sim define them: an x of the simulation (gold, trace A) or
// of the reference (gate, trace B) matches any value.
func TestUnknown(t *testing.T) {
	q := func(v string) string { return clocked("0 0 tb.q " + v + " -\n") }
	for _, c := range []struct {
		a, b                string
		settled, gold, gate bool // same
	}{
		{"0X", "01", false, true, false},
		{"0X", "00", false, true, false},
		{"0X", "11", false, false, false},
		{"01", "0X", false, false, true},
		{"01", "XX", false, false, true},
		{"UW", "10", false, true, false},
		{"-0", "Z0", false, true, false},
		{"0Z", "01", false, false, false},
		{"LH", "01", false, true, true},
		{"XX", "XX", true, true, true},
		{"0X", "X0", false, false, false},
	} {
		x, y := decode(t, q(c.a)), decode(t, q(c.b))
		for m, want := range map[Mode]bool{Settled: c.settled,
			Gold: c.gold, Gate: c.gate} {
			r, err := Traces(x, y, Options{Mode: m})
			if err != nil {
				t.Fatal(err)
			}
			if r.Same() != want {
				t.Errorf("%s %s %s: same is %v", c.a, m, c.b, r.Same())
			}
		}
	}
}

// TestEnds: the end times count in exact and settled comparisons.
func TestEnds(t *testing.T) {
	a := clocked("0 0 tb.q 00 -\n")
	b := strings.Replace(a, "end 40", "end 50", 1)
	for _, m := range []Mode{Exact, Settled, Gold, Gate} {
		r, err := Traces(decode(t, a), decode(t, b), Options{Mode: m})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Divergences) != 1 || r.Divergences[0].Kind != End ||
			r.Divergences[0].Time != 40 {
			t.Errorf("%s: %+v", m, r.Divergences)
		}
	}
}

const netlist = `gohard-trace 2
testbench top
end 40
source netlist-sim
input ir top.ir ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
type std_logic logic
type std_logic_vector array std_logic
signal top.clk std_logic in
signal top.q_0 std_logic signal
signal top.q_1 std_logic signal
signal top.st std_logic_vector signal 2 downto 0
0 0 top.clk 0 -
0 0 top.q_0 0 -
0 0 top.q_1 1 -
0 0 top.st 001 -
10 0 top.clk 1 -
10 1 top.st 010 -
20 0 top.clk 0 -
30 0 top.clk 1 -
30 1 top.st 100 -
`

const rtl = `gohard-trace 1
testbench tb
end 40
type state enum idle run done
type std_logic logic
type std_logic_vector array std_logic
signal tb.dut.clk std_logic in
signal tb.dut.q std_logic_vector signal 1 downto 0
signal tb.dut.st state signal
0 0 tb.dut.clk 0 -
0 0 tb.dut.q 10 -
0 0 tb.dut.st idle -
10 0 tb.dut.clk 1 -
10 1 tb.dut.st run -
20 0 tb.dut.clk 0 -
30 0 tb.dut.clk 1 -
30 1 tb.dut.st done -
`

const netMap = `gohard-map 1
scope top tb.dut
name top.q_0 tb.dut.q slice 0 downto 0 approx
name top.q_1 tb.dut.q slice 1 downto 1
name top.st tb.dut.st code 001 idle code 010 run code 100 done
`

// TestMap: a map relates split registers and an FSM encoding, in either
// order of the traces.
func TestMap(t *testing.T) {
	m, err := tracemap.Parse([]byte(netMap))
	if err != nil {
		t.Fatal(err)
	}
	x, y := decode(t, rtl), decode(t, netlist)
	for _, o := range []Options{{Mode: Settled}, {Mode: Gold},
		{Mode: Sampled, Clock: "tb.dut.clk"},
		{Mode: Gate, Clock: "top.clk", Falling: true}} {
		o.Map = m
		for _, p := range [][2]*trace.Trace{{x, y}, {y, x}} {
			r, err := Traces(p[0], p[1], o)
			if err != nil {
				t.Fatal(err)
			}
			if !r.Same() || r.Signals != 4 || len(r.OnlyA)+
				len(r.OnlyB)+len(r.Skipped) > 0 {
				t.Errorf("%s: %+v", o.Mode, r)
			}
		}
	}
	bad := decode(t, strings.Replace(strings.Replace(netlist, "q_0 0",
		"q_0 1", 1), "30 1 top.st 100", "30 1 top.st 011", 1))
	r, err := Traces(x, bad, Options{Mode: Settled, Map: m, Max: -1})
	if err != nil {
		t.Fatal(err)
	}
	want := "value 0/0 #0 tb.dut.q=0 top.q_0=1\n" +
		"value 30/0 #0 tb.dut.st=done top.st=011\n"
	if got := show(r); got != want {
		t.Errorf("got\n%swant\n%s", got, want)
	}
	if !r.Divergences[0].Approx || r.Divergences[1].Approx {
		t.Error("only q_0 has an approximate map")
	}
}

// TestEmbeddedNames: the name maps in a trace apply without a file.
func TestEmbeddedNames(t *testing.T) {
	names := "name top.clk tb.dut.clk\n" +
		"name top.q_0 tb.dut.q slice 0 downto 0\n0 0 top.clk"
	b := decode(t, strings.Replace(netlist, "0 0 top.clk", names, 1))
	for _, swap := range []bool{false, true} {
		x, y := decode(t, rtl), b
		if swap {
			x, y = y, x
		}
		r, err := Traces(x, y, Options{Mode: Settled})
		if err != nil {
			t.Fatal(err)
		}
		if !r.Same() || r.Signals != 2 ||
			len(r.OnlyA)+len(r.OnlyB) != 4 { // q(1 downto 1) too
			t.Errorf("%+v", r)
		}
	}
}

// TestCapture: a capture lines up with a run by sample number, and what
// it did not observe is not compared.
func TestCapture(t *testing.T) {
	capt := `gohard-trace 2
testbench soc
end 200
source hardware
input capture a.cap ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
stream 0 tb.clk 100 100
type std_logic logic
type std_logic_vector array std_logic
signal tb.q std_logic_vector signal 1 downto 0
100 0 tb.q ~ -
200 0 tb.q 01 -
`
	run := clocked(`0 0 tb.q 00 -
10 0 tb.clk 1 p1
10 1 tb.q 01 p2
20 0 tb.clk 0 p1
30 0 tb.clk 1 p1
30 1 tb.q 10 p2
`)
	o := Options{Mode: Sampled, Clock: "tb.clk"}
	r, err := Traces(decode(t, run), decode(t, capt), o)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Same() || r.SamplesA != 2 || r.SamplesB != 2 {
		t.Errorf("%+v", r)
	}
	r, err = Traces(decode(t, run), decode(t, strings.Replace(capt,
		"q 01", "q 11", 1)), o)
	if err != nil {
		t.Fatal(err)
	}
	if got := show(r); got != "value 30/0 #1 tb.q=01 tb.q=11\n" {
		t.Error(got)
	}
}

// TestErrors: a comparison that would compare nothing is an error, not
// a pass.
func TestErrors(t *testing.T) {
	a := decode(t, clocked("0 0 tb.q 00 -\n"))
	b := decode(t, rtl)
	mp := func(s string) *tracemap.Map {
		m, err := tracemap.Parse([]byte("gohard-map 1\n" + s))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	for _, c := range []struct {
		x, y *trace.Trace
		o    Options
		want string
	}{
		{a, b, Options{Mode: Settled}, "no signal in common"},
		{a, a, Options{Mode: Sampled}, "needs a clock"},
		{a, a, Options{Mode: Exact, Clock: "tb.clk"}, "takes no clock"},
		{a, a, Options{Mode: Sampled, Clock: "tb.no"}, "no clock tb.no"},
		{a, a, Options{Mode: Sampled, Clock: "tb.q"}, "is no clock"},
		{a, a, Options{Mode: Sampled, Clock: "tb.clk"}, "0 edges"},
		{a, a, Options{Mode: 99}, "unknown mode"},
		{a, b, Options{Mode: Settled, Map: mp("scope x y\n")},
			"no record of the map fits"},
		{a, b, Options{Mode: Settled,
			Map: mp("name tb.clk tb.dut.st\n")}, "no state"},
	} {
		_, err := Traces(c.x, c.y, c.o)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: err = %v, want %q", c.o, err, c.want)
		}
	}
}

// TestProperties: over random traces, a trace equals itself in every
// mode without a clock, and the first divergence is the same with the
// sides swapped.
func TestProperties(t *testing.T) {
	flip := map[Mode]Mode{Exact: Exact, Settled: Settled, Gold: Gate,
		Gate: Gold}
	for seed := range uint64(40) {
		s := tracetest.Random(seed, 6, 40)
		a := tracetest.MustRecord(nil, s.Feed)
		b := decode(t, string(trace.Encode(a)))
		if n := len(b.Changes); seed%4 > 0 && n > len(b.Signals) {
			// Drop a change that is no initial value.
			i := len(b.Signals) + int(seed)%(n-len(b.Signals))
			b.Changes = append(b.Changes[:i:i], b.Changes[i+1:]...)
		}
		for m, back := range flip {
			for _, x := range []*trace.Trace{a, b} {
				r, err := Traces(x, x, Options{Mode: m, Max: -1})
				if err != nil || !r.Same() {
					t.Fatalf("seed %d, %s: %v %v", seed, m, r, err)
				}
			}
			r, err := Traces(a, b, Options{Mode: m})
			if err != nil {
				t.Fatal(err)
			}
			q, err := Traces(b, a, Options{Mode: back})
			if err != nil {
				t.Fatal(err)
			}
			if len(r.Divergences) != len(q.Divergences) {
				t.Fatalf("seed %d, %s: not symmetric", seed, m)
			}
			for i, d := range r.Divergences {
				d.A, d.B = d.B, d.A
				if d != q.Divergences[i] {
					t.Fatalf("seed %d, %s:\n%+v\n%+v", seed, m, d,
						q.Divergences[i])
				}
			}
		}
	}
}

// TestCombine: the combined trace has both runs, each as it was, and
// exports as FST.
func TestCombine(t *testing.T) {
	x, y := tracetest.Sample(), decode(t, rtl)
	rx, err := trace.TraceReader(x)
	if err != nil {
		t.Fatal(err)
	}
	ry, err := trace.TraceReader(y)
	if err != nil {
		t.Fatal(err)
	}
	c, steps, err := Combine(rx, ry)
	if err != nil {
		t.Fatal(err)
	}
	var got [2][]string
	for s, err := range steps {
		if err != nil {
			t.Fatal(err)
		}
		for _, h := range s.Changes {
			p := c.Signals[h.Signal].Path
			k := int(p[0] - 'a')
			got[k] = append(got[k], fmt.Sprint(s.Time, p[2:],
				c.FormatValue(c.SignalType(h.Signal), h.Value)))
		}
	}
	for k, r := range []*trace.Reader{rx, ry} {
		var want []string
		for s, err := range r.Steps() {
			if err != nil {
				t.Fatal(err)
			}
			d := r.Decls()
			for _, h := range s.Changes {
				want = append(want, fmt.Sprint(s.Time,
					d.Signals[h.Signal].Path, d.FormatValue(
						d.SignalType(h.Signal), h.Value)))
			}
		}
		if strings.Join(got[k], "\n") != strings.Join(want, "\n") {
			t.Errorf("side %d:\n%v\nwant\n%v", k, got[k], want)
		}
	}
	if _, err := (fst.Exporter{}).ExportSteps(c, steps); err != nil {
		t.Error(err)
	}
}

// TestChunks: traces in many chunks are read one chunk at a time, and
// the difference at their very end is found.
func TestChunks(t *testing.T) {
	const steps = 200_000
	read := func(last int64) *trace.Reader {
		fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
		w := trace.NewFileWriter(fsys, "/w/t.trace", trace.StreamOptions{})
		err := w.Begin(trace.Header{Testbench: "tb"}, trace.Design{
			Types: []trace.Type{{Name: "bit", Kind: trace.Enum,
				Literals: []string{"'0'", "'1'"}}},
			Signals: []trace.Signal{{Path: "tb.s", Type: "bit",
				Dir: trace.Internal}}})
		for i := range int64(steps) {
			v := i % 2
			if i == steps-1 {
				v = last
			}
			if err == nil {
				err = w.Change(trace.Change{Time: trace.Time(i),
					Value: trace.Int(v)})
			}
		}
		if err == nil {
			err = w.End(steps)
		}
		if err == nil {
			err = w.Commit()
		}
		if err != nil {
			t.Fatal(err)
		}
		r, err := trace.Open(fsys, "/w/t.trace")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Chunks()) < 4 {
			t.Fatalf("%d chunks", len(r.Chunks()))
		}
		return r
	}
	a := read(1)
	b := read(1)
	c := read(0)
	for _, o := range []Options{{Mode: Exact}, {Mode: Settled},
		{Mode: Sampled, Clock: "tb.s"}} {
		r, err := Run(a, b, o)
		if err != nil || !r.Same() {
			t.Fatalf("%s: %+v, %v", o.Mode, r, err)
		}
		r, err = Run(a, c, o)
		if err != nil || r.Same() || r.Divergences[0].Time < steps-1 {
			t.Fatalf("%s: %+v, %v", o.Mode, r, err)
		}
	}
}

// TestUnknownTypes: an unknown bit matches any value of that bit only,
// also when the other trace gives the signal a type without an X.
func TestUnknownTypes(t *testing.T) {
	one := func(decl, v string) *trace.Trace {
		return decode(t, "gohard-trace 1\ntestbench tb\nend 40\n"+decl+
			"\n0 0 tb.q "+v+" -\n")
	}
	const (
		slv = "type std_logic logic\ntype vec array std_logic\n" +
			"signal tb.q vec signal 2 downto 0"
		bits = "type bit enum '0' '1'\ntype bv array bit\n" +
			"signal tb.q bv signal 2 downto 0"
		num   = "type n integer 0 7\nsignal tb.q n signal"
		state = "type st enum idle run done bad e\nsignal tb.q st signal"
	)
	codes, err := tracemap.Parse([]byte("gohard-map 1\nname top.q tb.q " +
		"code 001 idle code 010 run code 100 done\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		x, decl, y string
		m          *tracemap.Map
		same       bool
	}{
		{"X01", bits, "[ '1' '0' '1' ]", nil, true},
		{"X01", bits, "[ '1' '0' '0' ]", nil, false},
		{"X01", num, "5", nil, true},
		{"X01", num, "6", nil, false},
		{"0X1", state, "bad", nil, true},
		{"1X0", state, "run", nil, false},
		{"0X0", state, "run", codes, true},
		{"X00", state, "run", codes, false},
		{"0Z1", bits, "[ '0' '1' '1' ]", nil, false},
	} {
		a, b := one(slv, c.x), one(c.decl, c.y)
		if c.m != nil {
			a = decode(t, strings.ReplaceAll(string(trace.Encode(a)),
				"tb.q", "top.q"))
		}
		for _, p := range []struct {
			a, b *trace.Trace
			m    Mode
			same bool
		}{{a, b, Gold, c.same}, {b, a, Gate, c.same},
			{a, b, Gate, false}, {b, a, Gold, false}} {
			r, err := Traces(p.a, p.b, Options{Mode: p.m, Map: c.m})
			if err != nil {
				t.Fatal(err)
			}
			if r.Same() != p.same {
				t.Errorf("%s and %s, %s: same is %v", c.x, c.y, p.m,
					r.Same())
			}
		}
	}
}

// TestWidths: a signal whose width differs is a difference, not a signal
// that is left out.
func TestWidths(t *testing.T) {
	a := clocked("0 0 tb.q 00 -\n10 0 tb.clk 1 p1\n")
	b := strings.Replace(strings.Replace(a, "1 downto 0", "2 downto 0",
		1), "q 00", "q 000", 1)
	x, y := decode(t, a), decode(t, b)
	for _, o := range []Options{{Mode: Exact}, {Mode: Settled},
		{Mode: Gold}, {Mode: Gate}, {Mode: Sampled, Clock: "tb.clk"}} {
		for _, p := range [][2]*trace.Trace{{x, y}, {y, x}} {
			r, err := Traces(p[0], p[1], o)
			if err != nil {
				t.Fatal(err)
			}
			if r.Same() {
				t.Errorf("%s: %+v", o.Mode, r)
			}
			if o.Mode == Exact {
				continue
			}
			if r.Divergences[0].Kind != Width || !strings.Contains(
				r.Text("x", "y"), "tb.q: the widths differ (a ") {
				t.Errorf("%s: %s", o.Mode, r.Text("x", "y"))
			}
		}
	}
}

// TestSliceRest: the elements that no slice of a map covers are listed,
// and in exact mode a change of one is a difference.
func TestSliceRest(t *testing.T) {
	m, err := tracemap.Parse([]byte("gohard-map 1\nscope top tb\n" +
		"name top.q_0 tb.q slice 0 downto 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	x := decode(t, clocked("0 0 tb.q 00 -\n10 0 tb.q 10 -\n"))
	y := decode(t, strings.NewReplacer("tb.q std_logic_vector signal 1 "+
		"downto 0", "top.q_0 std_logic signal", "tb.", "top.").Replace(
		head)+"0 0 top.q_0 0 -\n")
	for _, p := range [][2]*trace.Trace{{x, y}, {y, x}} {
		r, err := Traces(p[0], p[1], Options{Mode: Settled, Map: m})
		if err != nil {
			t.Fatal(err)
		}
		if only := fmt.Sprint(r.OnlyA, r.OnlyB); !r.Same() ||
			!strings.Contains(only, "tb.q(1 downto 1)") {
			t.Errorf("%+v", r)
		}
		r, err = Traces(p[0], p[1], Options{Mode: Exact, Map: m, Max: -1})
		if err != nil {
			t.Fatal(err)
		}
		if got := show(r); !strings.Contains(got, "value 10/0") {
			t.Errorf("the change of tb.q(1) is lost:\n%s", got)
		}
	}
}

// TestNothingCompared: traces of which no value was compared are an
// error, never the same.
func TestNothingCompared(t *testing.T) {
	const none = "gohard-trace 1\ntestbench tb\nend 40\n"
	x, clk := decode(t, none), decode(t, clocked(""))
	unset := decode(t, strings.Replace(head, "0 0 tb.clk 0 -\n", "", 1))
	for _, m := range []Mode{Exact, Settled, Gold, Gate} {
		for _, p := range [][2]*trace.Trace{{x, x}, {unset, unset},
			{unset, clk}, {x, clk}, {clk, x}} {
			if m == Exact && p[0] == x && p[1] == x {
				continue // TestNoSignals
			}
			for _, strict := range []bool{false, true} {
				r, err := Traces(p[0], p[1], Options{Mode: m,
					Strict: strict})
				if err == nil && r.Same() {
					t.Errorf("%s: same: %+v", m, r)
				}
			}
		}
		if r, err := Traces(clk, clk, Options{Mode: m}); err != nil ||
			!r.Same() {
			t.Errorf("%s of one trace: %+v, %v", m, r, err)
		}
	}
}

// TestNoSignals: Exact compares what traces without signals have, their
// end; the modes that compare values have nothing to compare.
func TestNoSignals(t *testing.T) {
	const none = "gohard-trace 1\ntestbench tb\nend 40\n"
	x := decode(t, none)
	y := decode(t, strings.Replace(none, "end 40", "end 50", 1))
	if r, err := Traces(x, x, Options{Mode: Exact}); err != nil ||
		!r.Same() || r.Signals != 0 {
		t.Errorf("exact, one trace: %+v, %v", r, err)
	}
	if r, err := Traces(x, y, Options{Mode: Exact}); err != nil ||
		r.Same() {
		t.Errorf("exact, other end: %+v, %v", r, err)
	}
	for _, m := range []Mode{Settled, Gold, Gate} {
		if r, err := Traces(x, x, Options{Mode: m}); err == nil {
			t.Errorf("%s: %+v", m, r)
		}
	}
}

// TestStrict: a signal that one trace lacks is a difference, whichever
// trace that is.
func TestStrict(t *testing.T) {
	x := decode(t, clocked(""))
	y := decode(t, strings.Replace(head, "process 1",
		"signal tb.r std_logic signal\nprocess 1", 1))
	for _, m := range []Options{{Mode: Exact}, {Mode: Settled},
		{Mode: Gate}, {Mode: Gold}} {
		if r, err := Traces(x, y, m); err != nil || !r.Same() {
			t.Fatalf("%s: %+v, %v", m.Mode, r, err)
		}
		m.Strict, m.Max = true, -1
		for want, p := range map[string][2]*trace.Trace{
			"only in b: tb.r\n": {x, y}, "only in a: tb.r\n": {y, x},
		} {
			r, err := Traces(p[0], p[1], m)
			if err != nil {
				t.Fatal(err)
			}
			if r.Same() || !strings.Contains(r.Text("x", "y"), want) {
				t.Errorf("%s: %s", m.Mode, r.Text("x", "y"))
			}
		}
		if r, err := Traces(y, y, m); err != nil || !r.Same() {
			t.Errorf("%s of one trace: %+v, %v", m.Mode, r, err)
		}
	}
}
