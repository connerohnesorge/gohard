package trace_test

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

func fixture(t *testing.T, name string) (*trace.Trace, string) {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name + ".trace")
	if err != nil {
		t.Fatal(err)
	}
	tr, err := trace.Decode(data)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if !bytes.Equal(trace.Encode(tr), data) {
		t.Fatalf("%s: decode/encode is not the identity", name)
	}
	return tr, string(data)
}

var sources = map[string]trace.Source{
	"formal": trace.Formal, "hardware": trace.Hardware,
	"netlist-sim": trace.NetlistSim,
}

// TestSourceFixtures: one trace of each new source kind decodes with
// its #73 records (the exports are checked in package fst).
func TestSourceFixtures(t *testing.T) {
	for name, src := range sources {
		tr, _ := fixture(t, name)
		if tr.Header.Source != src || !tr.Header.Sampled() {
			t.Errorf("%s: header %+v", name, tr.Header)
		}
	}
	f, _ := fixture(t, "formal")
	if p := f.Header.Property; p == nil || p.Verdict != trace.Refuted ||
		p.Name != "fifo.no_overflow" {
		t.Errorf("property %+v", p)
	}
	if c := f.Changes[0]; !c.DontCare || !c.Value.Observed() {
		t.Errorf("don't-care change %+v", c)
	}
	st := f.Header.Streams[0]
	if k, ok := st.Index(f.Header.End); !ok || k != 3 || st.At(3) !=
		f.Header.End {
		t.Errorf("the last step is sample %d %v", k, ok)
	}
	h, _ := fixture(t, "hardware")
	if s := h.Header.Streams; len(s) != 2 || !s[0].Triggered ||
		s[0].Trigger != 5 || s[1].Triggered {
		t.Errorf("streams %+v", s)
	}
	v, c, ok := h.ValueAt("soc.addr", 200000000)
	if !ok || v.Observed() || c.Value.Observed() {
		t.Errorf("a gap reads as %v %v", v, ok)
	}
	if s := h.FormatValue(h.SignalType(0), v); s != "~" {
		t.Errorf("a gap formats as %s", s)
	}
	n, _ := fixture(t, "netlist-sim")
	if s, err := trace.ParseSrc(n.Processes[2].Src); err != nil ||
		len(s) != 2 || s[1].Line != 60 || s[1].EndCol != 20 {
		t.Errorf("src %+v %v", s, err)
	}
	if s, ok := n.Names[1].Decode("010"); !ok || s != "run" {
		t.Errorf("code 010 is %q", s)
	}
	if _, ok := n.Names[1].Decode("011"); ok {
		t.Error("an illegal code decodes")
	}
}

// TestSourceRules: the validator rejects what #73, #96 and #100 rule
// out, one edit of a fixture at a time.
func TestSourceRules(t *testing.T) {
	for _, c := range []struct{ fixture, old, new, want string }{
		{"formal", "fifo.pop 0 -", "fifo.pop ~ -",
			"not observed in a formal trace"},
		{"netlist-sim", "tb.dut.count_1 0 p1", "tb.dut.count_1 ~ p1",
			"not observed in a netlist-sim trace"},
		{"netlist-sim", "00000000 p2 modeled",
			"00000000 p2 modeled dont-care", "don't-care"},
		{"netlist-sim", "p2 modeled", "p2", "not marked modeled"},
		{"formal", "property refuted", "property proved",
			"unknown verdict"},
		{"formal", "property refuted fifo.no_overflow " +
			"rtl/fifo.vhd:41.3-42.20\n", "", "names its property"},
		{"hardware", "source hardware\n",
			"source hardware\nproperty covered p\n",
			"names its property"},
		{"formal", "input formal-job", "input ir",
			"needs an input of kind formal-job"},
		{"hardware", "input capture", "input netlist",
			"needs an input of kind capture"},
		{"formal", "e3b0c4", "E3b0c4", "bad sha256"},
		{"formal", "stream 0 fifo.clk 10000000 0\n", "",
			"needs a sample stream"},
		{"formal", "10000000 0\n", "0 0\n", "period 0"},
		{"formal", "20000000 0 fifo.din", "20000001 0 fifo.din",
			"not at a sample"},
		{"formal", "20000000 0 fifo.din", "20000000 1 fifo.din",
			"not at a sample"},
		{"hardware", "in stream 1", "in", "not at a sample"},
		{"hardware", "in stream 1", "in stream 2", "no stream 2"},
		{"hardware", "stream 1 soc", "stream 2 soc", "out of sequence"},
		{"hardware", "soc.uart.clk", "soc.clk", "duplicate stream"},
		{"hardware", "source hardware", "source fpga",
			"unknown source"},
		{"netlist-sim", "20.5-26.17", "20.5", "source reference"},
		{"netlist-sim", "name tb.dut.count_1", "name tb.dut.count_2",
			"no such signal"},
		{"netlist-sim", "slice 1 to 1", "slice 1 to 2",
			"slice of 2 elements"},
		{"netlist-sim", "code 001", "code 01", "code \"01\""},
		{"netlist-sim", "code 001", "code 011", "not sorted"},
		{"netlist-sim", "gohard-trace 2", "gohard-trace 1",
			"not in canonical form"},
		{"netlist-sim", "gohard-trace 2", "gohard-trace 3",
			"trace format 3"},
	} {
		_, text := fixture(t, c.fixture)
		in := strings.Replace(text, c.old, c.new, 1)
		if in == text {
			t.Fatalf("%s: no %q", c.fixture, c.old)
		}
		_, err := trace.Decode([]byte(in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %q for %q: error %v, want %q", c.fixture,
				c.new, c.old, err, c.want)
		}
	}
}

func TestParseSrc(t *testing.T) {
	for _, s := range []string{"a.vhd:1.1-1.2", "a b:c.vhd:1.1-20.3",
		"a|b.vhd:1.1-1.2|c.vhd:3.4-5.6"} {
		xs, err := trace.ParseSrc(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		var back []string
		for _, x := range xs {
			back = append(back, x.String())
		}
		if got := strings.Join(back, "|"); got != s {
			t.Errorf("%s: back %s", s, got)
		}
	}
	for _, s := range []string{"", "a.vhd", "a.vhd:1", "a.vhd:1.1-1",
		"a.vhd:0.1-1.1", "a.vhd:01.1-1.1", ":1.1-1.2", "a:1.1-1.2|",
		"a:1.1-1.2|b"} {
		if _, err := trace.ParseSrc(s); err == nil {
			t.Errorf("%q accepted", s)
		}
	}
}
