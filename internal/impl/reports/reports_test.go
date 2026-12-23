package reports

import (
	"bytes"
	"math"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/impl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

const dir = "../../../testdata/"

func load(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(dir + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// design are the options for testdata/fpga/slow, which the reports are
// about.
func design(t testing.TB) Options {
	t.Helper()
	d, err := impl.Select(sema.Analyze(sema.Input{
		Config: config.Defaults(), Files: []sema.Source{
			{Path: "mixer.vhd", Text: load(t, "fpga/slow/mixer.vhd")},
			{Path: "slow.vhd", Text: load(t, "fpga/slow/slow.vhd")}},
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	return Options{Gohard: "test", Top: d.Top, Signals: d.Signals,
		Instances: d.Instances}
}

func read(t *testing.T, names ...string) *impl.Record {
	t.Helper()
	var fs []File
	for _, n := range names {
		fs = append(fs, File{Path: n, Data: load(t, "reports/"+n)})
	}
	r, err := Read(fs, design(t))
	if err != nil {
		t.Fatal(err)
	}
	checkRecord(t, r)
	return r
}

// checkRecord tests what holds for every record.
func checkRecord(t *testing.T, r *impl.Record) {
	t.Helper()
	text, err := impl.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	back, err := impl.Unmarshal(text)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := impl.Marshal(back); !bytes.Equal(again, text) {
		t.Error("the record does not round-trip")
	}
	for _, p := range r.CriticalPaths {
		sum := 0.0
		for _, h := range p.Hops {
			sum += h.DelayNS
			if (len(h.Spans) > 0) != h.Approximate {
				t.Errorf("a name found by guessing is not marked: %+v",
					h)
			}
		}
		if len(p.Hops) == 0 || math.Abs(sum-p.DelayNS) >
			0.001*float64(len(p.Hops)) {
			t.Errorf("%s to %s: %g ns in steps, %g in all", p.From,
				p.To, sum, p.DelayNS)
		}
		if p.SlackNS != nil && math.Abs(*p.RequiredNS-p.DelayNS-
			*p.SlackNS) > 0.0011 {
			t.Errorf("%s to %s: slack %g", p.From, p.To, *p.SlackNS)
		}
	}
	for _, l := range r.Late {
		if l.SlackNS > 0 || l.Bits < 1 {
			t.Errorf("late register %+v", l)
		}
	}
	for _, c := range r.Clocks {
		if c.Met != (c.AchievedMHz >= c.ConstraintMHz) {
			t.Errorf("clock %+v", c)
		}
	}
}

func hops(p impl.Path) string {
	var out []string
	for _, h := range p.Hops {
		out = append(out, h.Type+" "+h.To.Cell+"/"+h.To.Port+" "+
			h.Signal)
	}
	return strings.Join(out, "\n")
}

func TestQuartus(t *testing.T) {
	r := read(t, "quartus/slow.sta.rpt", "quartus/slow.paths.rpt",
		"quartus/slow.fit.rpt")
	if r.Target != "quartus" || r.Part.Name != "EP4CE22F17C6" ||
		r.Part.Family != "Cyclone IV E" || r.Tools[0] != (impl.Tool{
		Name: "quartus", Version: "0.0.0 Build 0 Synthetic"}) {
		t.Errorf("%s %+v %+v", r.Target, r.Part, r.Tools)
	}
	// The slowest of the models, and no hold path.
	if want := []impl.Clock{{Net: "clk", Signal: "clk",
		AchievedMHz: 71.44, ConstraintMHz: 100}}; !slices.Equal(r.Clocks,
		want) {
		t.Errorf("clocks %+v", r.Clocks)
	}
	if len(r.CriticalPaths) != 1 {
		t.Fatalf("%d paths", len(r.CriticalPaths))
	}
	p := r.CriticalPaths[0]
	if !p.Fails() || *p.SlackNS != -3.998 || p.DelayNS != 13.921 ||
		p.Clock != "clk" || p.Start.Signal != "u_mixer.state" ||
		p.End.Signal != "u_mixer.state" ||
		p.End.Spans[0].Path != "mixer.vhd" {
		t.Errorf("path %+v", p)
	}
	if got, want := hops(p), strings.Join([]string{
		"clk-to-q mixer:u_mixer|state[2]/ u_mixer.state",
		"logic mixer:u_mixer|state[2]/q u_mixer.state",
		"routing mixer:u_mixer|Add0~4/datab u_mixer.state",
		"logic mixer:u_mixer|Add0~4/cout ",
		"routing mixer:u_mixer|Add1~12/dataa ",
		"logic mixer:u_mixer|Add1~12/combout ",
		"routing mixer:u_mixer|Add2~18/datab ",
		"logic mixer:u_mixer|Add2~18/combout ",
		"routing mixer:u_mixer|Add3~30/dataa ",
		"logic mixer:u_mixer|Add3~30/combout ",
		"routing mixer:u_mixer|state[15]/d ",
		"logic mixer:u_mixer|state[15]/ u_mixer.state",
	}, "\n"); got != want {
		t.Errorf("steps:\n%s", got)
	}
	// Two bits of state, and a variable that has no name in the VHDL.
	if len(r.Late) != 2 || r.Late[0].Signal != "u_mixer.state" ||
		r.Late[0].Bits != 2 || r.Late[0].SlackNS != -3.998 ||
		r.Late[1].Signal != "" || r.Late[1].SlackNS != -0.12 {
		t.Errorf("late %+v", r.Late)
	}
	lut := func(n, ff, lc int) []impl.CellCount {
		return []impl.CellCount{{Type: "FF", Count: ff},
			{Type: "LUT", Count: n}, {Type: "logic cells", Count: lc}}
	}
	if want := []impl.InstanceUse{
		{Path: "slow", Entity: "work.slow", Cells: lut(151, 49, 168)},
		{Path: "slow.u_mixer", Entity: "work.mixer",
			Cells: lut(128, 16, 128)},
	}; !reflect.DeepEqual(r.Instances, want) {
		t.Errorf("instances %+v", r.Instances)
	}
	if u := r.Utilization[0]; u != (impl.Utilization{
		Bel: "Total logic elements", Used: 168, Available: 22320}) {
		t.Errorf("%+v", u)
	}
}

// TestQuartusSummaryOnly: without report_timing's file there is a path
// of one step.
func TestQuartusSummaryOnly(t *testing.T) {
	r := read(t, "quartus/slow.sta.rpt")
	if got := hops(r.CriticalPaths[0]); got !=
		"path mixer:u_mixer|state[15]/ u_mixer.state" {
		t.Error(got)
	}
	if len(r.Instances) != 1 || len(r.Instances[0].Cells) != 0 {
		t.Errorf("%+v", r.Instances)
	}
}

func TestGowin(t *testing.T) {
	r := read(t, "gowin/slow_tr_content.html", "gowin/slow.rpt.html")
	if r.Target != "gowin" || r.Part.Name != "GW1NR-LV9QN88PC6/I5" ||
		r.Tools[0].Version != "V0.0.0 Synthetic" {
		t.Errorf("%s %+v %+v", r.Target, r.Part, r.Tools)
	}
	if want := []impl.Clock{{Net: "clk", Signal: "clk",
		AchievedMHz: 39.683, ConstraintMHz: 50}}; !slices.Equal(r.Clocks,
		want) {
		t.Errorf("clocks %+v", r.Clocks)
	}
	if len(r.CriticalPaths) != 1 {
		t.Fatalf("%d paths", len(r.CriticalPaths))
	}
	p := r.CriticalPaths[0]
	if p.From != "posedge clk" || p.Clock != "clk" ||
		*p.SlackNS != -5.2 || p.DelayNS != 24.8 || len(p.Hops) != 10 ||
		p.Hops[0].Type != "clk-to-q" ||
		p.Hops[0].Signal != "u_mixer.state" ||
		p.End.Signal != "u_mixer.state" {
		t.Errorf("path %+v", p)
	}
	if len(r.Late) != 1 || r.Late[0].Bits != 3 ||
		r.Late[0].SlackNS != -5.2 {
		t.Errorf("late %+v", r.Late)
	}
	if want := []impl.CellCount{{Type: "ALU", Count: 96},
		{Type: "FF", Count: 49}, {Type: "LUT", Count: 47}}; !slices.
		Equal(r.Cells, want) || !slices.Equal(r.Instances[0].Cells,
		want) {
		t.Errorf("cells %+v", r.Cells)
	}
	if !slices.Contains(r.Utilization, impl.Utilization{
		Bel: "Register: Logic Register as FF", Used: 48,
		Available: 6480}) {
		t.Errorf("%+v", r.Utilization)
	}
}

// TestNames: how the names of the tools lead to VHDL signals.
func TestNames(t *testing.T) {
	for _, c := range []struct {
		v          vendor
		cell, want string
	}{
		{quartus{}, "count[3]~reg0", "count[3]~reg0 count[3] count"},
		{quartus{}, "u_mixer|state[3]", "u_mixer.state[3] u_mixer.state"},
		{quartus{}, `lane:\lanes_g:1:u_lane|count[0]`,
			"lanes_g(1).u_lane.count[0] lanes_g(1).u_lane.count"},
		{quartus{}, `lane:\on_g:u_lane|s.idle`,
			"on_g.u_lane.s.idle on_g.u_lane.s"},
		{quartus{}, `\`, `\`},
		{gowin{}, "count_3_s0", "count_3_s0 count_3 count"},
		{gowin{}, "reg11_Z", "reg11_Z reg11"},
		{gowin{}, "lanes_g[1].u_lane/count_0_s0",
			"lanes_g(1).u_lane.count_0_s0 lanes_g(1).u_lane.count_0 " +
				"lanes_g(1).u_lane.count"},
		{gowin{}, "", ""},
	} {
		if got := strings.Join(c.v.path(c.cell), " "); got != c.want {
			t.Errorf("%s: %q: got %q", c.v.name(), c.cell, got)
		}
	}
}

func TestReadRefuses(t *testing.T) {
	q := File{"a.rpt", load(t, "reports/quartus/slow.sta.rpt")}
	g := File{"b.html", load(t, "reports/gowin/slow.rpt.html")}
	for _, c := range []struct {
		files []File
		want  string
	}{
		{nil, "there is no report to read"},
		{[]File{{"x.vhd", []byte("entity x is\nend;\n")}},
			"x.vhd is not a report GoHard reads"},
		{[]File{{"x.html", []byte("<table><tr><td>1</table>")}},
			"x.html is not a report GoHard reads"},
		{[]File{{"x.map.rpt", []byte("+--+\n; Other ;\n+--+\n")}},
			"x.map.rpt is not a report GoHard reads"},
		{[]File{q, g}, "b.html is of gowin, the report before it of " +
			"quartus"},
	} {
		r, err := Read(c.files, Options{})
		if r != nil || err == nil || !strings.HasPrefix(err.Error(),
			c.want) {
			t.Errorf("%q: %v", c.want, err)
		}
	}
}

// FuzzRead: no text of a report crashes the readers, and what they make
// of it is a sound record.
func FuzzRead(f *testing.F) {
	for _, n := range []string{"quartus/slow.sta.rpt",
		"quartus/slow.paths.rpt", "quartus/slow.fit.rpt",
		"gowin/slow_tr_content.html", "gowin/slow.rpt.html"} {
		f.Add(load(f, "reports/"+n))
	}
	f.Add([]byte("<table><th>Actual Fmax<tr></table><!--<table"))
	o := design(f)
	f.Fuzz(func(t *testing.T, data []byte) {
		r, err := Read([]File{{"x", data}}, o)
		if (r == nil) != (err != nil) {
			t.Fatal(r, err)
		}
		if r != nil {
			checkRecord(t, r)
		}
	})
}

// TestNumbers: what the tools write for numbers, and what they do not.
func TestNumbers(t *testing.T) {
	for _, c := range []struct {
		in   string
		want float64
		ok   bool
	}{
		{"71.44 MHz", 71.44, true}, {"100.000(MHz)", 100, true},
		{"1.5 GHz", 1500, true}, {"250 kHz", 0.25, true},
		{"1,234.5 MHz", 1234.5, true}, {"12", 12, true},
		{"71,44 MHz", 0, false}, {"1,2345", 0, false}, {"", 0, false},
		{"N/A", 0, false},
	} {
		if v, ok := frequency(c.in); ok != c.ok || ok && v != c.want {
			t.Errorf("%q: got %g, %t", c.in, v, ok)
		}
	}
}

// TestReadOtherBuild: reports for two devices, or of another top, are
// not of the build.
func TestReadOtherBuild(t *testing.T) {
	sta := string(load(t, "reports/quartus/slow.sta.rpt"))
	fit := string(load(t, "reports/quartus/slow.fit.rpt"))
	swap := func(s, from, to string) string {
		if !strings.Contains(s, from) {
			t.Fatalf("no %q", from)
		}
		return strings.ReplaceAll(s, from, to)
	}
	for _, c := range []struct{ fit, want string }{
		{fit, ""},
		{swap(fit, "EP4CE22F17C6", "5CSEBA6U23I7"), "fit is for " +
			"5CSEBA6U23I7, the report before it for EP4CE22F17C6"},
		{swap(fit, "Entity Name             ; slow ",
			"Entity Name             ; fast "),
			"fit is for the entity fast, not slow"},
	} {
		_, err := Read([]File{{"sta", []byte(sta)},
			{"fit", []byte(c.fit)}}, design(t))
		if err != nil && err.Error() != c.want ||
			err == nil && c.want != "" {
			t.Errorf("want %q, got %v", c.want, err)
		}
	}
}

// TestReadHuge: the time grows with the size of a report, also where no
// table is.
func TestReadHuge(t *testing.T) {
	line := strings.Repeat("Info (332146): no table ", 5) + "\n"
	q := append([]byte(strings.Repeat(line, 200000)),
		load(t, "reports/quartus/slow.sta.rpt")...)
	h := append([]byte(strings.Repeat("<p>"+line+"</p>", 200000)),
		load(t, "reports/gowin/slow_tr_content.html")...)
	for _, data := range [][]byte{q, h} {
		r, err := Read([]File{{"x", data}}, design(t))
		if err != nil || len(r.CriticalPaths) != 1 {
			t.Fatal(err)
		}
	}
}
