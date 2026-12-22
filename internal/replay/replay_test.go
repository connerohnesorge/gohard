package replay_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/replay"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

// cnt counts up while en is set and must never reach limit.
const cnt = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity cnt is
  generic (limit : natural := 3);
  port (clk, rst, en : in std_logic;
        d : in std_logic_vector(1 downto 0);
        q : out unsigned(3 downto 0));
end entity;
architecture rtl of cnt is
  signal r : unsigned(3 downto 0);
  signal seen : std_logic_vector(1 downto 0);
begin
  process (clk, rst) begin
    if rst = '1' then
      r <= "0000";
    elsif rising_edge(clk) then
      assert r /= limit report "limit reached" severity error;
      if en = '1' then
        r <= r + 1;
      end if;
      seen <= d;
    end if;
  end process;
  q <= r;
end architecture;
`

func run(t testing.TB, vhdl, top string, s *replay.Source,
	gs ...hier.Override,
) simrun.Outcome {
	t.Helper()
	cfg := config.Defaults()
	cfg.Simulation.StepBudget = 200_000
	r := sema.Analyze(sema.Input{Config: cfg, Files: []sema.Source{
		{Path: top + ".vhd", Text: []byte(vhdl)}}})
	for _, d := range r.Diagnostics {
		if d.Severity == diag.Error {
			t.Fatal(d)
		}
	}
	return simrun.Run(simrun.Options{Result: r, Sim: cfg.Simulation,
		Testbench: top, Code: simrun.DefaultCode, Replay: s,
		Generics: gs})
}

func source(t testing.TB, text, mp string) *replay.Source {
	t.Helper()
	r, err := trace.NewReader([]byte(text), nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &replay.Source{Trace: r, Name: "in.trace"}
	if mp != "" {
		s.MapName, s.MapSHA256 = "in.map", strings.Repeat("0", 64)
		if s.Map, err = tracemap.Parse([]byte(
			"gohard-map 1\n" + mp)); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

// history is the values of a signal as "time/delta value".
func history(t testing.TB, x *trace.Trace, path string) string {
	t.Helper()
	i, ok := x.Lookup(path)
	if !ok {
		t.Fatalf("no %s", path)
	}
	var out []string
	for _, c := range x.Changes {
		if c.Signal == i {
			out = append(out, fmt.Sprintf("%d/%d %s", c.Time, c.Delta,
				x.FormatValue(x.SignalType(i), c.Value)))
		}
	}
	return strings.Join(out, ", ")
}

const types = `type std_logic logic
type std_logic_vector array std_logic
`

const job = "input formal-job cnt.limit " +
	"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad\n"

// formal is a counterexample as an engine writes it: the free inputs and
// the power-up values, one sample per edge of clk; the assertion fails
// at step 2.
const formal = `gohard-trace 2
testbench cnt
end 20
source formal
property refuted cnt.limit cnt.vhd:18.7-18.65
` + job + `stream 0 cnt.clk 10 0
` + types + `signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.r std_logic_vector signal 3 downto 0
signal cnt.rst std_logic in
0 0 cnt.d 01 - dont-care
0 0 cnt.en 1 -
0 0 cnt.r 0001 -
0 0 cnt.rst 0 -
10 0 cnt.d 10 -
20 0 ! assert error cnt.vhd:18 - "limit reached"
`

// TestFormal (#100, #96): a formal trace reaches the failing assertion
// at the step it records, from the power-up values it chose.
func TestFormal(t *testing.T) {
	s := source(t, formal, "")
	out := run(t, cnt, "cnt", s)
	if out.Trace == nil {
		t.Fatal(out.Diagnostics)
	}
	want := s.Trace.Header()
	var got []string
	for _, e := range out.Trace.Events {
		k, ok := out.Replay.Step(0, e.Time)
		if e.Kind == trace.Assert && ok {
			got = append(got, fmt.Sprintf("%d %s %s:%d", k, e.Message,
				e.File, e.Line))
		}
	}
	step := uint64((want.End - want.Streams[0].Offset) /
		want.Streams[0].Period)
	if len(got) != 1 || got[0] != fmt.Sprintf(
		"%d limit reached cnt.vhd:18", step) {
		t.Errorf("asserts %q, want one at step %d", got, step)
	}
	if h := history(t, out.Trace, "cnt.r"); h !=
		"0/0 0001, 5/1 0010, 15/1 0011" {
		t.Errorf("r: %s", h)
	}
	if h := history(t, out.Trace, "cnt.clk"); h != "0/0 0, 5/0 1, "+
		"10/0 0, 15/0 1, 20/0 0, 25/0 1" {
		t.Errorf("clk: %s", h)
	}
	h := out.Trace.Header
	if h.Source != trace.Replay || h.End != 25 || len(h.Inputs) != 1 ||
		h.Inputs[0].Kind != trace.InputTrace ||
		h.Inputs[0].SHA256 != s.Trace.Root() || out.Replay.Steps() != 3 {
		t.Errorf("header %+v, %d steps", h, out.Replay.Steps())
	}
	for _, c := range out.Trace.Changes {
		p := out.Trace.Signals[c.Signal].Path
		in := slices.Contains([]string{"cnt.clk", "cnt.rst", "cnt.en",
			"cnt.d"}, p) || p == "cnt.r" && c.Time == 0
		if c.Modeled != in {
			t.Errorf("%s at %d: modeled %v", p, c.Time, c.Modeled)
		}
	}
}

// TestTick: the samples of a stream that is no clock are instants; an
// input that changes together with the clock is not what the register
// loads (docs/semantics.md, Q4).
func TestTick(t *testing.T) {
	tick := `gohard-trace 2
testbench cnt
end 40
source formal
property refuted cnt.limit cnt.vhd:18.7-18.65
` + job + `stream 0 tick 10 0
` + types + `signal cnt.clk std_logic in
signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.rst std_logic in
0 0 cnt.clk 0 -
0 0 cnt.d 01 -
0 0 cnt.en 0 -
0 0 cnt.rst 0 -
10 0 cnt.clk 1 -
10 0 cnt.d 10 -
20 0 cnt.clk 0 -
30 0 cnt.clk 1 -
`
	out := run(t, cnt, "cnt", source(t, tick, "edge cnt.clk\n"))
	if out.Trace == nil {
		t.Fatal(out.Diagnostics)
	}
	if h := history(t, out.Trace, "cnt.seen"); h !=
		"0/0 UU, 10/1 01, 30/1 10" {
		t.Errorf("seen: %s", h)
	}
	if h := history(t, out.Trace, "cnt.d"); h != "0/0 01, 15/0 10" {
		t.Errorf("d: %s", h)
	}
}

const event = `gohard-trace 1
testbench cnt
end 40
` + types + `signal cnt.clk std_logic in
signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.rst std_logic in
0 0 cnt.clk 0 -
0 0 cnt.d 01 -
0 0 cnt.en 1 -
0 0 cnt.rst 1 -
5 0 cnt.rst 0 -
10 0 cnt.clk 1 -
10 1 cnt.clk 0 -
10 3 cnt.clk 1 -
20 0 cnt.clk 0 -
20 0 cnt.d 1X -
30 0 cnt.clk 1 -
40 2 cnt.en 0 -
`

// TestEvent: an event-time trace plays at its times and delta cycles.
func TestEvent(t *testing.T) {
	s := source(t, event, "")
	s.Gaps = replay.Keep
	out := run(t, cnt, "cnt", s)
	if out.Trace == nil {
		t.Fatal(out.Diagnostics)
	}
	for path, want := range map[string]string{
		"cnt.clk": "0/0 0, 10/0 1, 10/1 0, 10/3 1, 20/0 0, 30/0 1",
		"cnt.d":   "0/0 01, 20/0 1X",
		"cnt.en":  "0/0 1, 40/2 0",
		"cnt.r":   "0/0 UUUU, 0/1 0000, 10/1 0001, 10/4 0010, 30/1 0011",
	} {
		if h := history(t, out.Trace, path); h != want {
			t.Errorf("%s: %s\nwant %s", path, h, want)
		}
	}
	if out.Trace.Header.End != 40 || out.Replay.Steps() != 0 {
		t.Errorf("%+v", out.Trace.Header)
	}
	if _, ok := out.Replay.Step(0, 10); ok {
		t.Error("an event-time trace has no steps")
	}
}

// TestGaps: each policy on an unknown bit, an unobserved value and a
// port that is not there.
func TestGaps(t *testing.T) {
	capt := func(lines string) string {
		return `gohard-trace 2
testbench cnt
end 30
source hardware
input capture a.cap ` + strings.Repeat("0", 64) + `
stream 0 cnt.clk 10 0
` + types + `signal cnt.d std_logic_vector in 1 downto 0
signal cnt.en std_logic in
signal cnt.rst std_logic in
` + lines
	}
	full := capt("0 0 cnt.d 01 -\n0 0 cnt.en 0 -\n0 0 cnt.rst 0 -\n" +
		"10 0 cnt.d ~ -\n20 0 cnt.d 11 -\n")
	unknown := strings.Replace(event, "20 0 cnt.d 1X", "20 0 cnt.d X0", 1)
	noPort := strings.NewReplacer("signal cnt.en std_logic in\n", "",
		"0 0 cnt.en 1 -\n", "", "40 2 cnt.en 0 -\n", "",
		"1X", "10").Replace(event)
	late := capt("0 0 cnt.d ~ -\n0 0 cnt.en 0 -\n0 0 cnt.rst 0 -\n")
	for _, c := range []struct {
		name, text string
		gap        replay.Gap
		sig, want  string // or the message
	}{
		{"unseen", full, replay.Fail, "", "no observed value for " +
			"cnt.d at 10 fs"},
		{"unseen", full, replay.Hold, "cnt.d", "0/0 01, 20/0 11"},
		{"unseen", full, replay.DriveX, "cnt.d", "0/0 01, 10/0 XX, " +
			"20/0 11"},
		{"unseen", full, replay.Keep, "", "no observed value for " +
			"cnt.d at 10 fs"},
		{"unknown", unknown, replay.Fail, "", "an unknown value for " +
			"cnt.d at 20 fs"},
		{"unknown", unknown, replay.Hold, "cnt.d", "0/0 01, 20/0 00"},
		{"unknown", unknown, replay.DriveX, "cnt.d", "0/0 01, 20/0 X0"},
		{"unknown", unknown, replay.Keep, "cnt.d", "0/0 01, 20/0 X0"},
		{"port", noPort, replay.Fail, "", "no signal for the input " +
			"port cnt.en at 0 fs"},
		{"port", noPort, replay.Hold, "cnt.en", "0/0 U"},
		{"port", noPort, replay.DriveX, "cnt.en", "0/0 X"},
		{"port", noPort, replay.Keep, "cnt.en", "0/0 U"},
		{"late", late, replay.Hold, "", "no observed value for cnt.d " +
			"at 0 fs"},
	} {
		s := source(t, c.text, "")
		s.Gaps = c.gap
		out := run(t, cnt, "cnt", s)
		if c.sig == "" {
			if out.Trace != nil || len(out.Diagnostics) != 1 ||
				out.Diagnostics[0].Code != diag.SimReplayGap ||
				!strings.Contains(out.Diagnostics[0].Message, c.want) {
				t.Errorf("%s, %s: %v, want %q", c.name, c.gap,
					out.Diagnostics, c.want)
			}
			continue
		}
		if out.Trace == nil {
			t.Errorf("%s, %s: %v", c.name, c.gap, out.Diagnostics)
			continue
		}
		if h := history(t, out.Trace, c.sig); h != c.want {
			t.Errorf("%s, %s: %s, want %s", c.name, c.gap, h, c.want)
		}
	}
}

// TestMaps: names, clocks and generics other than those of the design.
func TestMaps(t *testing.T) {
	probe := `gohard-trace 2
testbench soc
end 20
source hardware
input capture a.cap ` + strings.Repeat("0", 64) + `
stream 0 la_clk 10 0
` + types + `signal probe.d0 std_logic signal
signal probe.d1 std_logic signal
signal probe.go std_logic signal
signal probe.res std_logic signal
0 0 probe.d0 1 -
0 0 probe.d1 0 -
0 0 probe.go 1 -
0 0 probe.res 1 -
10 0 probe.d1 1 -
10 0 probe.res 0 -
`
	names := `clock la_clk cnt.clk
name probe.d0 cnt.d slice 0 downto 0
name probe.d1 cnt.d slice 1 downto 1
name probe.go cnt.en
name probe.res cnt.rst
`
	s := source(t, probe, names)
	s.Setup = 2
	out := run(t, cnt, "cnt", s, hier.Override{Name: "limit", Value: "1"})
	if out.Trace == nil {
		t.Fatal(out.Diagnostics)
	}
	if h := history(t, out.Trace, "cnt.d"); h != "0/0 01, 10/0 11" {
		t.Errorf("d: %s", h)
	}
	if h := history(t, out.Trace, "cnt.r"); h != "0/0 UUUU, 0/1 0000, "+
		"12/1 0001" {
		t.Errorf("r: %s", h)
	}
	if len(out.Trace.Events) != 1 {
		t.Errorf("limit 1 is seen once: %v", out.Trace.Events)
	}
	if n := len(out.Trace.Header.Inputs); n != 2 {
		t.Errorf("%d inputs", n)
	}
	for _, c := range []struct{ mp, want string }{
		{"", "input port cnt.clk"},
		{"clock nope cnt.clk\n", "names the stream nope"},
		{"clock la_clk cnt.no\n", "cnt.no, which the design"},
		{"clock la_clk cnt.d\n", "is no clock"},
		{names + "name probe.no cnt.d\n", "probe.no, which the trace"},
		{names + "name probe.d0 cnt.no\n", "cnt.no, which the design"},
		{names + "name probe.go cnt.rst\n", "drive cnt.rst"},
		{names + "name probe.go cnt.clk\n", "drive cnt.clk"},
		{"clock la_clk cnt.clk\nname probe.go cnt.d\n", "cannot drive"},
		{names + "edge probe.go\n", "an edge record for probe.go"},
		{"clock la_clk cnt.clk\nedge probe.go\n", ""},
	} {
		out := run(t, cnt, "cnt", source(t, probe, c.mp))
		if out.Trace != nil || len(out.Diagnostics) != 1 ||
			!strings.Contains(out.Diagnostics[0].Message, c.want) {
			t.Errorf("%q: %v, want %q", c.mp, out.Diagnostics, c.want)
		}
	}
}

// TestCut: a mapped internal net is cut from its driver, an init record
// sets it until the design drives it.
func TestCut(t *testing.T) {
	two := strings.Replace(strings.Replace(event,
		"signal cnt.rst", "signal cnt.r std_logic_vector signal "+
			"3 downto 0\nsignal cnt.rst", 1),
		"0 0 cnt.rst 1 -\n", "0 0 cnt.r 0101 -\n0 0 cnt.rst 0 -\n", 1)
	two = strings.Replace(two, "5 0 cnt.rst 0 -\n", "", 1)
	for mp, want := range map[string]string{
		"":                     "0/0 UUUU",
		"name cnt.r cnt.r\n":   "0/0 0101",
		"init cnt.r cnt.r\n":   "0/0 0101, 10/1 0110, 10/4 0111, 30/1 1000",
		"name cnt.en cnt.en\n": "0/0 UUUU, 10/1 XXXX",
		"only\ninit cnt.r cnt.r\nname cnt.en cnt.en\n": "0/0 0101",
	} {
		s := source(t, two, mp)
		s.Gaps = replay.Keep
		out := run(t, cnt, "cnt", s)
		if out.Trace == nil {
			t.Errorf("%q: %v", mp, out.Diagnostics)
			continue
		}
		if h := history(t, out.Trace, "cnt.r"); !strings.HasPrefix(h,
			want) || mp != "" && h != want {
			t.Errorf("%q: %s, want %s", mp, h, want)
		}
	}
}

// TestRepeat: the same replay gives the same bytes, another input
// another trace, and a second run may share the source.
func TestRepeat(t *testing.T) {
	s := source(t, formal, "")
	a, b := run(t, cnt, "cnt", s), run(t, cnt, "cnt", s)
	if string(trace.Encode(a.Trace)) != string(trace.Encode(b.Trace)) {
		t.Error("two runs differ")
	}
	c := run(t, cnt, "cnt", source(t, strings.Replace(formal,
		"10 0 cnt.d 10", "10 0 cnt.d 11", 1), ""))
	if a.Trace.Header.Inputs[0] == c.Trace.Header.Inputs[0] {
		t.Error("another trace has the same hash")
	}
}

// FuzzReplay: no trace that parses makes a replay panic or hang.
func FuzzReplay(f *testing.F) {
	for i, s := range []string{formal, event} {
		f.Add(s, "", uint8(i))
	}
	f.Add(formal, "clock cnt.clk cnt.clk falling\nedge cnt.d\n", uint8(1))
	f.Fuzz(func(t *testing.T, text, mp string, gap uint8) {
		r, err := trace.NewReader([]byte(text), nil)
		if err != nil {
			return
		}
		m, err := tracemap.Parse([]byte("gohard-map 1\n" + mp))
		if err != nil {
			return
		}
		out := run(t, cnt, "cnt", &replay.Source{Trace: r, Name: "x",
			Map: m, Gaps: replay.Gap(gap % 4)})
		if !out.Status.Done() && len(out.Diagnostics) == 0 {
			t.Fatal("neither a run nor a reason")
		}
	})
}
