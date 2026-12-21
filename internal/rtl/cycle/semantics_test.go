package cycle_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestAgreement simulates the VHDL examples of docs/rtl-ir.md and
// docs/semantics.md, replays every run on the hand-written IR of the
// design, and pins what the agreement law says about it.
func TestAgreement(t *testing.T) {
	for _, c := range []struct {
		ir    string
		files []string
		// want counts Equal, Refined, Unknown and Mismatch verdicts.
		want  [4]int
		first string // the first point that breaks the law
	}{
		{ir: "counter", files: []string{"counter.vhd", "counter_tb.vhd"},
			want: [4]int{134, 0, 0, 0}},
		{ir: "fsm", files: []string{"fsm.vhd", "fsm_tb.vhd"},
			want: [4]int{80, 0, 0, 0}},
		{ir: "ram", files: []string{"ram.vhd", "ram_tb.vhd"},
			want: [4]int{64, 33, 0, 0}},
		{ir: "semantics/q1_free_x", want: [4]int{12, 3, 3, 0},
			first: "tb.dut.known at sample 0: " +
				"reference 0, got x (unknown)"},
		{ir: "semantics/q1_const_x", want: [4]int{7, 2, 0, 0}},
		{ir: "semantics/q2_bus", want: [4]int{13, 5, 8, 0},
			first: "tb.dut.y at sample 5: " +
				"reference z, got x (unknown)"},
		{ir: "semantics/q3_init", want: [4]int{14, 14, 0, 0}},
		{ir: "semantics/q4_delta", want: [4]int{32, 0, 0, 4},
			first: "tb.dut.q at sample 1: " +
				"reference 1, got 0 (mismatch)"},
		{ir: "semantics/q5_assume", want: [4]int{18, 0, 0, 0}},
		{ir: "semantics/q6_optimism", want: [4]int{14, 2, 2, 0},
			first: "tb.dut.q at sample 1: " +
				"reference 0, got x (unknown)"},
	} {
		t.Run(filepath.Base(c.ir), func(t *testing.T) {
			if c.files == nil {
				c.files = []string{c.ir + ".vhd"}
			}
			d, err := rtl.Decode(testdata(t, c.ir+".rtl"))
			if err != nil {
				t.Fatal(err)
			}
			if err := rtl.Validate(d); err != nil {
				t.Fatal(err)
			}
			p := compile(t, d, cycle.Options{})
			tr := simulate(t, c.files...)
			var a rtl.Agreement
			if err := rtltest.Replay(tr, "tb.dut", p, &a); err != nil {
				t.Fatal(err)
			}
			first := ""
			if len(a.First) > 0 {
				first = a.First[0].String()
			}
			if a.Counts != c.want || first != c.first {
				t.Errorf("counts %v, first %q; want %v, %q",
					a.Counts, first, c.want, c.first)
			}
		})
	}
}

// TestReplayFindsBugs breaks the counter and expects Replay to see it.
func TestReplayFindsBugs(t *testing.T) {
	src := testdata(t, "counter.rtl")
	for old, wrong := range map[string]string{
		" en=en": "", "arstn=": "arst=", "clk=clk d": "clkn=clk d",
		"b=4'0001": "b=4'0010",
	} {
		d, err := rtl.Decode([]byte(strings.Replace(string(src),
			old, wrong, 1)))
		if err != nil {
			t.Fatal(err)
		}
		var a rtl.Agreement
		err = rtltest.Replay(simulate(t, "counter.vhd", "counter_tb.vhd"),
			"tb.dut", compile(t, d, cycle.Options{}), &a)
		if err != nil || a.Counts[rtl.Mismatch] == 0 || a.Err() == nil {
			t.Errorf("%q for %q: %v, %v", wrong, old, err, a.Counts)
		}
	}
}

// simulate runs the testbench tb of the files.
func simulate(t *testing.T, files ...string) *trace.Trace {
	t.Helper()
	cfg := config.Defaults()
	cfg.Standard = "2008"
	cfg.Simulation.StopLevel = "failure" // run past assertions
	in := sema.Input{Config: cfg, Jobs: env.Sequential{}}
	for _, f := range files {
		in.Files = append(in.Files,
			sema.Source{Path: f, Text: testdata(t, f)})
	}
	r := simrun.Run(simrun.Options{Result: sema.Analyze(in),
		Sim: cfg.Simulation, Testbench: "tb"})
	if r.Status != sim.Quiet {
		t.Fatalf("%v: %v", r.Status, r.Diagnostics)
	}
	return r.Trace
}

func testdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}
