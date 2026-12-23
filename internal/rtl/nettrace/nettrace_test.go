package nettrace_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/nettrace"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/diff"
)

const hash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// divider is a register on each edge of two clocks, an enumeration and
// a net that synthesis made.
const divider = `gohard-rtl 1
type std_ulogic logic 1
type work.rtl.state_t enum 2 idle=2'01 run=2'10
top work.top(rtl)
module work.top(rtl) logic work top rtl
net $not$_p0_y 2
net a 1 type=std_ulogic
net b 1 type=std_ulogic
net clk 1 type=std_ulogic
net d 1 type=std_ulogic
net q 1 type=std_ulogic
net state 2 type=work.rtl.state_t
port in clk
port in a
port in d
port out q
port out b
assign b d
cell dff $dff$q clk=clk d=d y=q
cell dff $dff$state clk=a d=$not$_p0_y init=2'01 from=declaration y=state
cell not $not$_p0 a=state y=$not$_p0_y
end
`

func design(t *testing.T, text string) *rtl.Design {
	t.Helper()
	d, err := rtl.Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// wave is a stimulus with the inputs clk, a and d, from one string of
// 0 and 1 each, a step of 5 ns for each character.
func wave(t *testing.T, waves map[string]string) *trace.Trace {
	t.Helper()
	r := trace.NewRecorder(nil)
	var d trace.Design
	d.Types = []trace.Type{{Name: "std_ulogic", Kind: trace.Logic}}
	d.Scopes = []trace.Scope{{Path: "tb.u", Kind: trace.Instance,
		Unit: "top(rtl)"}, {Path: "tb.v", Kind: trace.Instance}}
	names := []string{"a", "clk", "d"}
	n := 0
	for _, x := range names {
		if w := waves[x]; w != "" {
			d.Signals = append(d.Signals, trace.Signal{Path: "tb.u." + x,
				Type: "std_ulogic", Dir: trace.In})
			n = len(w)
		}
	}
	if err := r.Begin(trace.Header{Testbench: "tb"}, d); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		for k, s := range d.Signals {
			w := waves[strings.TrimPrefix(s.Path, "tb.u.")]
			if err := r.Change(trace.Change{Time: trace.Time(i) * 5000000,
				Signal: k, Value: trace.LogicValue(w[i])}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := r.End(trace.Time(n) * 5000000); err != nil {
		t.Fatal(err)
	}
	out, err := r.Trace()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func record(t *testing.T, w map[string]string) (*trace.Trace,
	*nettrace.Report,
) {
	t.Helper()
	out, rep, err := nettrace.Record(wave(t, w), design(t, divider),
		nettrace.Options{DUT: "tb.u", Inputs: []trace.Input{
			{Kind: trace.InputIR, Name: "x", SHA256: hash},
		}})
	if err != nil {
		t.Fatal(err)
	}
	return out, rep
}

func has(t *testing.T, text string, lines ...string) {
	t.Helper()
	all := strings.Split(text, "\n")
	for _, l := range lines {
		if !slices.Contains(all, l) {
			t.Errorf("no line %q in\n%s", l, text)
		}
	}
}

// TestSampled: each signal is on the clock of its register and has the
// value from before the edge.
func TestSampled(t *testing.T) {
	out, rep := record(t, map[string]string{
		"clk": "0101010101", "a": "0011001100", "d": "1100110011",
	})
	if rep.Event != "" {
		t.Fatal(rep.Event)
	}
	text := string(trace.Encode(out))
	has(t, text, "source netlist-sim", "input ir x "+hash,
		"stream 0 tb.u.a 20000000 10000000",
		"stream 1 tb.u.clk 10000000 5000000",
		"signal tb.u.q std_logic out stream 1",
		"signal tb.u.state std_logic_vector signal 1 downto 0",
		"name tb.u.state tb.u.state code 01 idle code 10 run",
		"process 3 tb.u.clk modeled",
		"scope tb.u instance top(rtl)",
		"5000000 0 tb.u.q X p5", "15000000 0 tb.u.q 1 p5",
		"25000000 0 tb.u.q 0 p5",
		"10000000 0 tb.u.state 01 p6", "30000000 0 tb.u.state 10 p6")
	if strings.Contains(text, "$") || strings.Contains(text, "tb.v") {
		t.Errorf("a signal of synthesis or a scope of another instance:"+
			"\n%s", text)
	}
	back, err := trace.Decode([]byte(text))
	if err != nil || string(trace.Encode(back)) != text {
		t.Errorf("the trace does not read back: %v", err)
	}
}

// TestEvent: without regular clocks the trace has every settled value.
func TestEvent(t *testing.T) {
	out, rep := record(t, map[string]string{
		"clk": "0100010101", "a": "0011001100", "d": "1100110011",
	})
	if rep.Event != "the edges of tb.u.clk are not at equal distances" {
		t.Errorf("the reason is %q", rep.Event)
	}
	text := string(trace.Encode(out))
	has(t, text, "0 0 tb.u.b 1 p2", "5000000 0 tb.u.q 1 p5",
		"20000000 0 tb.u.b 1 p2", "10000000 0 tb.u.state 10 p6")
	if strings.Contains(text, "\nstream ") {
		t.Error("the trace has a stream")
	}
	_, rep = record(t, map[string]string{
		"clk": "0000", "a": "1111", "d": "0101",
	})
	if rep.Event != "no clock has an edge" {
		t.Errorf("the reason is %q", rep.Event)
	}
}

// TestFalling: a clock with only falling edges in use.
func TestFalling(t *testing.T) {
	d := design(t, strings.NewReplacer("clk=clk", "clkn=clk", "clk=a",
		"clkn=clk").Replace(divider))
	out, rep, err := nettrace.Record(wave(t, map[string]string{
		"clk": "101010", "a": "000000", "d": "110011",
	}), d, nettrace.Options{DUT: "tb.u", Inputs: []trace.Input{
		{Kind: trace.InputIR, Name: "x", SHA256: hash},
	}})
	if err != nil || rep.Event != "" {
		t.Fatal(rep, err)
	}
	has(t, string(trace.Encode(out)), "stream 0 tb.u.clk 10000000 5000000",
		"15000000 0 tb.u.q 1 p5")
}

// TestDiff: the gate mode takes an unknown bit of the netlist, and a
// wrong one is found with the place of its driver.
func TestDiff(t *testing.T) {
	w := map[string]string{
		"clk": "0101010101", "a": "0011001100", "d": "1100110011",
	}
	run := func(text string) *trace.Trace {
		out, _, err := nettrace.Record(wave(t, w), design(t, text),
			nettrace.Options{DUT: "tb.u", Inputs: []trace.Input{
				{Kind: trace.InputIR, Name: "x", SHA256: hash},
			}})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	known := strings.Replace(divider, "d=d y=q",
		"d=d init=1'0 from=declaration y=q", 1)
	wrong := strings.Replace(known, "d=d init", "d=a init", 1)
	for _, x := range []struct {
		a, b string
		mode diff.Mode
		same bool
	}{
		{known, divider, diff.Gate, true},
		{divider, known, diff.Gate, false},
		{divider, known, diff.Gold, true},
		{known, wrong, diff.Gate, false},
	} {
		rep, err := diff.Traces(run(x.a), run(x.b), diff.Options{Mode: x.mode,
			Clock: "tb.u.clk"})
		if err != nil {
			t.Fatal(err)
		}
		if got := rep.Same(); got != x.same {
			t.Errorf("%v: same is %v, want %v", x.mode, got, x.same)
		}
	}
}

func TestErrors(t *testing.T) {
	good := map[string]string{"clk": "01", "a": "01", "d": "01"}
	in := []trace.Input{{Kind: trace.InputIR, Name: "x", SHA256: hash}}
	for _, x := range []struct {
		waves map[string]string
		dut   string
		want  string
	}{
		{map[string]string{"clk": "01", "a": "01"}, "tb.u",
			"no signal tb.u.d"},
		{good, "tb.v", "no signal tb.v.clk"},
	} {
		_, _, err := nettrace.Record(wave(t, x.waves), design(t, divider),
			nettrace.Options{DUT: x.dut, Inputs: in})
		if err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%v, want %s", err, x.want)
		}
	}
	sampled, _ := record(t, good)
	if _, _, err := nettrace.Record(sampled, design(t, divider),
		nettrace.Options{DUT: "tb.u", Inputs: in}); err == nil ||
		!strings.Contains(err.Error(), "sampled") {
		t.Errorf("a sampled stimulus: %v", err)
	}
	if _, _, err := nettrace.Record(wave(t, good), design(t, divider),
		nettrace.Options{DUT: "tb.u"}); err == nil {
		t.Error("a netlist trace without the hash of its netlist")
	}
}

// TestQuiet: a stimulus that goes quiet for longer than ever before its
// end is reported, as one that was cut off between two lines.
func TestQuiet(t *testing.T) {
	w := map[string]string{"clk": "010101", "a": "000000", "d": "001100"}
	if _, rep := record(t, w); rep.Quiet != 0 {
		t.Errorf("a whole stimulus is quiet from %d on", rep.Quiet)
	}
	text := string(trace.Encode(wave(t, w)))
	cut := text[:strings.Index(text, "\n15000000 ")+1]
	tr, err := trace.Decode([]byte(cut))
	if err != nil {
		t.Fatal(err)
	}
	_, rep, err := nettrace.Record(tr, design(t, divider),
		nettrace.Options{DUT: "tb.u", Inputs: []trace.Input{
			{Kind: trace.InputIR, Name: "x", SHA256: hash},
		}})
	if err != nil || rep.Quiet != 10000000 {
		t.Errorf("a cut stimulus: quiet from %d on, %v", rep.Quiet, err)
	}
}

// TestTogether: an input that changes with the active edge of a clock is
// reported, one that changes with the other edge or after it is not.
func TestTogether(t *testing.T) {
	for _, x := range []struct {
		clk, d string
		want   []string
	}{
		{"0101010101", "0001000000", []string{"tb.u.d"}},
		{"0101010101", "0011001100", nil},
	} {
		_, rep := record(t, map[string]string{"clk": x.clk,
			"a": "0000000000", "d": x.d})
		if !slices.Equal(rep.Together, x.want) {
			t.Errorf("%+v: %q", x, rep.Together)
		}
	}
	// A delta cycle after the edge: how a clocked testbench does it.
	r := trace.NewRecorder(nil)
	d := trace.Design{Types: []trace.Type{{Name: "std_ulogic",
		Kind: trace.Logic}}}
	for _, n := range []string{"a", "clk", "d"} {
		d.Signals = append(d.Signals, trace.Signal{Path: "tb.u." + n,
			Type: "std_ulogic", Dir: trace.In})
	}
	if err := r.Begin(trace.Header{Testbench: "tb"}, d); err != nil {
		t.Fatal(err)
	}
	for _, c := range []trace.Change{
		{Signal: 0, Value: trace.LogicValue('0')},
		{Signal: 1, Value: trace.LogicValue('0')},
		{Signal: 2, Value: trace.LogicValue('0')},
		{Time: 5, Signal: 1, Value: trace.LogicValue('1')},
		{Time: 5, Delta: 1, Signal: 2, Value: trace.LogicValue('1')},
	} {
		if err := r.Change(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.End(6); err != nil {
		t.Fatal(err)
	}
	tr, err := r.Trace()
	if err != nil {
		t.Fatal(err)
	}
	_, rep, err := nettrace.Record(tr, design(t, divider),
		nettrace.Options{DUT: "tb.u", Inputs: []trace.Input{
			{Kind: trace.InputIR, Name: "x", SHA256: hash},
		}})
	if err != nil || len(rep.Together) > 0 {
		t.Errorf("after the edge: %v, %v", rep, err)
	}
}
