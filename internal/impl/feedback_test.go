package impl

import (
	"bytes"
	"encoding/json"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/impl/replay"
)

const fpga = "../../testdata/fpga/"

func golden(t testing.TB, name string) *Record {
	t.Helper()
	b, err := os.ReadFile(fpga + name + ".record.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// recorded returns a file that a tool wrote in a recorded build.
func recorded(t testing.TB, build, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(build + ".replay.gz")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := replay.Decode(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rec.Runs {
		for name, data := range r.Files {
			if strings.HasSuffix(name, "/"+file) {
				return data
			}
		}
	}
	return nil
}

func builds(t testing.TB) []string {
	t.Helper()
	all, err := filepath.Glob(fpga + "*/golden/*.replay.gz")
	if err != nil || len(all) < 10 {
		t.Fatalf("%d recorded builds, %v", len(all), err)
	}
	for i := range all {
		all[i] = strings.TrimSuffix(all[i], ".replay.gz")
	}
	return all
}

// TestCriticalPathSource is the "Done when" of #87 on the design with a
// path that is too long: the failing path starts and ends at the right
// processes, exactly with GoHard's netlist and approximately, by the
// names of the signals, with the GHDL plugin.
func TestCriticalPathSource(t *testing.T) {
	hold, shift := "mixer.vhd:30", "slow.vhd:21"
	for _, c := range []struct {
		build, start, end, signal string
		approx                    bool
	}{
		{"up5k", shift, hold, "u_mixer.state", false},
		{"ecp5", shift, hold, "u_mixer.digest", false},
		// GHDL gives the process, not the assignment.
		{"ghdl", "slow.vhd:20", "mixer.vhd:29", "digest", false},
		// The plugin gives nothing: the declarations of the signals.
		{"plugin", "slow.vhd:15", "slow.vhd:16", "digest", true},
	} {
		r := golden(t, "slow/golden/"+c.build)
		p := r.CriticalPaths[0]
		if !p.Fails() || p.Start == nil || p.End == nil {
			t.Fatalf("%s: %+v", c.build, p)
		}
		at := func(r *Register) string {
			return r.Spans[0].Path + ":" + itoa(r.Spans[0].Line)
		}
		if at(p.Start) != c.start || at(p.End) != c.end ||
			p.End.Signal != c.signal || p.End.Approximate != c.approx ||
			p.Start.Approximate != c.approx {
			t.Errorf("%s: from %+v\nto %+v", c.build, p.Start, p.End)
		}
		located, named := 0, 0
		for _, h := range p.Hops {
			if h.Type != "routing" {
				continue
			}
			named++
			if len(h.Spans) > 0 {
				located++
			}
			if len(h.Spans) == 0 && !strings.Contains(h.Net,
				"$nextpnr") {
				t.Errorf("%s: no place for net %s", c.build, h.Net)
			}
			if c.approx && h.Signal == "" {
				t.Errorf("%s: no signal for net %s", c.build, h.Net)
			}
		}
		if named-located > 2 {
			t.Errorf("%s: %d of %d nets have a place", c.build, located,
				named)
		}
		// The sum has bits that are late too, with a smaller miss.
		if n := len(r.Late); n == 0 || r.Late[0].Signal != c.signal ||
			r.Late[0].Bits != 16 || r.Late[0].SlackNS != *p.SlackNS {
			t.Errorf("%s: late %+v", c.build, r.Late)
		}
	}
	// The accumulator misses 100 MHz by a little and is no critical
	// path; a variable has no signal, but a place.
	l := golden(t, "slow/golden/up5k").Late
	if len(l) != 2 || l[1].Signal != "" || l[1].Spans[0].Path !=
		"slow.vhd" || l[1].SlackNS >= 0 {
		t.Errorf("late %+v", l)
	}
}

func itoa(n int) string { return string(mustJSON(n)) }

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func TestInstances(t *testing.T) {
	r := golden(t, "slow/golden/up5k")
	got := string(mustJSON(r.Instances))
	if want := `[{"path":"slow","entity":"work.slow","cells":[` +
		`{"type":"SB_CARRY","count":75},{"type":"SB_DFF","count":49},` +
		`{"type":"SB_LUT4","count":141}]},{"path":"slow.u_mixer",` +
		`"entity":"work.mixer","cells":[{"type":"SB_CARRY",` +
		`"count":60},{"type":"SB_DFF","count":16},{"type":"SB_LUT4",` +
		`"count":124}]}]`; got != want {
		t.Errorf("got %s", got)
	}
	// A netlist that does not name the instances has only the top, or
	// says that there may be more.
	for _, b := range []string{"ghdl", "plugin", "ecp5"} {
		r := golden(t, "slow/golden/"+b)
		for i, in := range r.Instances {
			if in.Partial != (i > 0) {
				t.Errorf("%s: %+v", b, in)
			}
		}
	}
	n := &netlist{top: module{Cells: map[string]jsonCell{
		"a": {Type: "L", Attributes: map[string]any{
			"gohard.path": "g(1).u.p"}},
		"b": {Type: "L", Attributes: map[string]any{
			"gohard.path": "g(1).u.v.p"}},
		"c": {Type: "L", Attributes: map[string]any{
			"gohard.path": "g(10).u"}},
		"d": {Type: "F"}, "$s": {Type: "$scopeinfo"},
	}}}
	in := n.instances("T", []Instance{{"t", "w.t"}, {"t.g(1).u", "w.u"},
		{"t.g(1).u.v", "w.v"}, {"t.g(2).u", "w.u"}, {"t2.u", "w.u"}})
	if got := string(mustJSON(in)); got != `[{"path":"t","entity":"w.t"`+
		`,"cells":[{"type":"F","count":1},{"type":"L","count":3}]},`+
		`{"path":"t.g(1).u","entity":"w.u","cells":[{"type":"L",`+
		`"count":2}],"partial":true},{"path":"t.g(1).u.v","entity":`+
		`"w.v","cells":[{"type":"L","count":1}],"partial":true}]` {
		t.Errorf("got %s", got)
	}
}

// TestRecordAgreesWithReport compares every recorded build with what
// nextpnr wrote: the numbers are the same, and the slack of the
// critical paths and the times of the registers do not contradict each
// other.
func TestRecordAgreesWithReport(t *testing.T) {
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.0021 }
	arrivals := 0
	for _, b := range builds(t) {
		rec := golden(t, strings.TrimPrefix(filepath.ToSlash(b), fpga))
		rep, err := parseReport(recorded(t, b, "report.json"))
		if err != nil {
			t.Fatal(b, err)
		}
		if len(rec.Clocks) != len(rep.Fmax) ||
			len(rec.Utilization) != len(rep.Utilization) {
			t.Errorf("%s: clocks or resources are missing", b)
		}
		for _, c := range rec.Clocks {
			if f := rep.Fmax[c.Net]; !near(c.AchievedMHz, f.Achieved) ||
				!near(c.ConstraintMHz, f.Constraint) {
				t.Errorf("%s: %+v, nextpnr %+v", b, c, f)
			}
		}
		for _, u := range rec.Utilization {
			if v := rep.Utilization[u.Bel]; v.Used != u.Used ||
				v.Available != u.Available {
				t.Errorf("%s: %+v, nextpnr %+v", b, u, v)
			}
		}
		if len(rec.Instances) == 0 || !bytes.Equal(mustJSON(
			rec.Instances[0].Cells), mustJSON(rec.Cells)) {
			t.Errorf("%s: the top does not have every cell", b)
		}
		worst := map[string]float64{} // slack by clock
		for _, p := range rec.CriticalPaths {
			if p.SlackNS == nil {
				continue
			}
			f := rep.Fmax[p.Clock]
			// fmax and the slack say the same.
			if met := f.Achieved >= f.Constraint; met == p.Fails() {
				t.Errorf("%s: slack %g at %+v", b, *p.SlackNS, f)
			}
			if p.From == p.To && math.Abs(1000/p.DelayNS-
				f.Achieved)/f.Achieved > 0.001 {
				t.Errorf("%s: %g ns for %g MHz", b, p.DelayNS,
					f.Achieved)
			}
			worst[p.Clock] = *p.SlackNS
		}
		for _, a := range rep.arrivals(rec.CriticalPaths) {
			arrivals++
			// No input is later than the critical path, but for the
			// skew of the clock.
			if s := 1000/rep.Fmax[a.clock].Constraint - a.ns; s <
				worst[a.clock]-0.2 {
				t.Errorf("%s: %+v has slack %g, the critical path %g",
					b, a, s, worst[a.clock])
			}
		}
	}
	if arrivals < 100 {
		t.Errorf("only %d register inputs were timed", arrivals)
	}
}

func TestRequired(t *testing.T) {
	var r report
	if err := json.Unmarshal([]byte(`{"fmax":{"a":{"constraint":100},`+
		`"b":{"constraint":50},"z":{"constraint":0}}}`), &r); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		from, to string
		ns       float64
		ok       bool
	}{
		{"posedge a", "posedge a", 10, true},
		{"negedge a", "negedge a", 10, true},
		{"posedge a", "negedge a", 5, true},
		{"negedge b", "posedge b", 10, true},
		{"posedge a", "posedge b", 0, false},
		{"<async>", "posedge a", 0, false},
		{"posedge a", "<async>", 0, false},
		{"posedge z", "posedge z", 0, false},
		{"posedge c", "posedge c", 0, false}, {"", "", 0, false},
	} {
		if ns, ok := r.required(c.from, c.to); ns != c.ns || ok != c.ok {
			t.Errorf("%s to %s: %g, %v", c.from, c.to, ns, ok)
		}
	}
}

// TestArrivalsAmbiguous: an input that two clock domains reach has two
// times, and the report does not say which is whose.
func TestArrivalsAmbiguous(t *testing.T) {
	var r report
	row := func(cell, from, ns string) string {
		return `{"net":"n","event":"` + from + `","endpoints":[{"cell":"` +
			cell + `","port":"D","event":"posedge a","delay":[1,` + ns +
			`]}]}`
	}
	if err := json.Unmarshal([]byte(`{"fmax":{"a":{"constraint":100}},`+
		`"detailed_net_timings":[`+strings.Join([]string{
		row("end", "posedge a", "12"), row("x", "posedge a", "9"),
		row("x", "posedge a", "11"), row("y", "posedge a", "13"),
		row("h", "negedge a", "7"), row("i", "<async>", "30"),
	}, ",")+`]}`), &r); err != nil {
		t.Fatal(err)
	}
	hops := func(data, setup float64, cell string) []Hop {
		return []Hop{{Type: "clk-to-q", DelayNS: data}, {Type: "setup",
			DelayNS: setup, To: Pin{Cell: cell, Port: "D"}}}
	}
	paths := []Path{{From: "posedge a", To: "posedge a", DelayNS: 12,
		Hops: hops(11, 1, "end")}}
	got := map[string]float64{}
	for _, a := range r.arrivals(paths) {
		got[a.cell] = a.ns
	}
	// One ns is the clock's own way to the launching register.
	if want := map[string]float64{"end": 11, "y": 12}; !maps.Equal(got,
		want) {
		t.Errorf("got %v", got)
	}
	paths = append(paths, Path{From: "negedge a", To: "posedge a",
		DelayNS: 7.5, Hops: hops(7, 0.5, "h")})
	got = map[string]float64{}
	for _, a := range r.arrivals(paths) {
		got[a.cell] = a.ns
	}
	// Half a period counts as used.
	if want := map[string]float64{"end": 11, "y": 12, "h": 12}; !maps.
		Equal(got, want) {
		t.Errorf("got %v", got)
	}
	// Without a critical path there is nothing to take the clock from.
	if a := r.arrivals(nil); len(a) != 0 {
		t.Errorf("got %v", a)
	}
}

func TestSignalOf(t *testing.T) {
	n := &netlist{nets: map[string]bit{"digest[3]": 5, "u.q": 5,
		"u.state[3]": 5, "$x": 6}}
	l := newLocator(n, []Input{{Path: "u.vhd"}}, []Signal{
		{Name: "digest", Path: "digest", Span: Span{Path: "t.vhd"}},
		{Name: "u.q", Path: "u.q", Port: true, Span: Span{Path: "u.vhd"}},
		{Name: "u.state", Path: "u.state", Span: Span{Path: "u.vhd"}}})
	for _, c := range []struct {
		attrs map[string]any
		b     bit
		want  string
	}{
		{map[string]any{"gohard.path": "u.hold"}, 5, "u.state"},
		{map[string]any{"src": "u.vhd:1.1"}, 5, "u.state"},
		{nil, 5, "digest"}, {nil, 6, ""}, {nil, 7, ""},
	} {
		s, net, ok := l.signalOf(c.b, jsonCell{Attributes: c.attrs})
		if s.Name != c.want || ok != (c.want != "") ||
			c.b == 6 && net != "$x" {
			t.Errorf("%v: %q, %q, %v", c.attrs, s.Name, net, ok)
		}
	}
}

// BenchmarkFinish is how long the flow takes to map what the tools
// wrote onto the VHDL (#87: 250 ms for 5000 LUTs).
func BenchmarkFinish(b *testing.B) {
	for _, build := range builds(b) {
		if !strings.HasSuffix(build, "slow/golden/up5k") {
			continue
		}
		mapped := recorded(b, build, "netlist.json")
		if mapped == nil { // GoHard wrote it, no tool
			mapped = recorded(b, strings.TrimSuffix(build, "up5k")+
				"ghdl", "netlist.json")
		}
		rep := recorded(b, build, "report.json")
		for b.Loop() {
			n, err := parseNetlist(mapped)
			if err != nil {
				b.Fatal(err)
			}
			r, err := parseReport(rep)
			if err != nil {
				b.Fatal(err)
			}
			l := newLocator(n, nil, nil)
			p := r.paths(l)
			r.registers(l, p)
			n.instances("", nil)
		}
	}
}

func TestSortedSignals(t *testing.T) {
	for _, b := range builds(t) {
		rec := golden(t, strings.TrimPrefix(filepath.ToSlash(b), fpga))
		if !slices.IsSortedFunc(rec.Signals, func(a, b SignalUse) int {
			return strings.Compare(a.Signal, b.Signal)
		}) {
			t.Errorf("%s: the signals are not in order", b)
		}
	}
}
