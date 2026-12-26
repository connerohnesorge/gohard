package synth_test

import (
	"os"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// describer returns the describer of a corpus design.
func describer(t *testing.T, name string) *infer.Describer {
	t.Helper()
	p := corpusProject(t, name)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatal(show(ds))
	}
	text, err := os.ReadFile("../../" + corpusDir + "/" + name +
		"/top.vhd")
	if err != nil {
		t.Fatal(err)
	}
	z := infer.NewDescriber(d, d.Module(d.Top))
	z.Text = func(s rtl.Span) string { return string(text[s.Start:s.End]) }
	return z
}

// TestDescribe: what objects of the corpus designs became in hardware,
// as a hover shows it.
func TestDescribe(t *testing.T) {
	for _, x := range []struct{ design, object, want string }{
		{"registers-ok", "x",
			"register, 8 bits, rising_edge(clkb), starts at x\"5A\""},
		{"registers-ok", "c",
			"register, 4 bits, rising_edge(clk), asynchronous reset " +
				"arst to 0, enable en, starts at 3\ncounter, 4 bits, steps " +
				"+1"},
		{"registers-ok", "b", "register, 4 bits"},
		{"registers-ok", "plain", "register, 8 bits, rising_edge(clk)"},
		{"registers-ok", "clk", "input, 1 bit"},
		{"fsm-ok", "ctrl", "register, 16 bits"},
		{"fsm-ok", "ctrl.state",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rstn (active low) to idle, starts at idle\nstate machine, " +
				"4 states, binary, starts in idle"},
		{"fsm-ok", "ctrl.cnt.baud",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rstn (active low) to \"00\"\ncounter, 2 bits, steps -1"},
		{"fsm-ok", "CTRL.SREG",
			"register, 8 bits, rising_edge(clk), asynchronous reset " +
				"rstn (active low) to x\"00\"\nshift register, 8 stages of " +
				"1 bit, right"},
		{"fsm-ok", "ctrl_nxt", "combinational, 16 bits"},
		{"fsm-ok", "hs",
			"register, 2 bits, rising_edge(clk), synchronous reset " +
				"rstn (active low) to empty, enable\nstate machine, 3 " +
				"states, binary, starts in empty"},
		{"fsm-ok", "busy", "combinational, 1 bit, gates"},
		{"fsm-ok", "data",
			"register, 8 bits, rising_edge(clk), asynchronous reset " +
				"rstn (active low) to x\"00\""},
		{"fsm-ok", "code",
			"register, 2 bits, rising_edge(clk), synchronous reset " +
				"rstn (active low) to \"00\""},
		{"fsm-encoding", "hot",
			"register, 4 bits, rising_edge(clk), synchronous reset rst " +
				"to idle\nstate machine, 4 states, one-hot, starts in idle"},
		{"fsm-encoding", "gray",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rst to idle\nstate machine, 4 states, user, starts in idle"},
		{"fsm-encoding", "wrong",
			"register, 4 bits, rising_edge(clk), synchronous reset rst " +
				"to idle\nstate machine, 4 states, one-hot, starts in idle"},
		{"fsm-encoding", "busy", "10 bits: 9 combinational, 1 register"},
		{"fsm-states", "state",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rst to idle, enable\nstate machine, 4 states, binary, " +
				"starts in idle, unreachable: never, never left: failure"},
		{"fsm-states", "copy",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rst to idle"},
		{"fsm-states", "held",
			"register, 2 bits, rising_edge(clk), asynchronous reset " +
				"rst to idle, never loaded"},
		{"fsm-states", "failed", "combinational, 1 bit, comparator"},
		{"multiply-ok", "total",
			"register, 20 bits, rising_edge(clk), synchronous reset " +
				"rst to x\"00000\", enable en"},
		{"multiply-ok", "prod", "register, 12 bits, rising_edge(clk)"},
		{"multiply-ok", "ar", "register, 6 bits, rising_edge(clk)"},
		{"multiply-ok", "common", "combinational, 12 bits, multiplier 6x6"},
		{"multiply-ok", "sum",
			"combinational, 16 bits, multiply-accumulate 8x8"},
		{"multiply-ok", "scaled", "combinational, 12 bits, multiplier 6x6"},
		{"counters-ok", "cu",
			"register, 8 bits, rising_edge(clk), asynchronous reset " +
				"rst to x\"00\", enable en\ncounter, 8 bits, steps +1"},
		{"counters-ok", "cd",
			"register, 8 bits, rising_edge(clk), asynchronous reset " +
				"rst to x\"FF\"\ncounter, 8 bits, steps -3, loadable"},
		{"counters-ok", "cb",
			"register, 8 bits, rising_edge(clk), asynchronous reset " +
				"rst to x\"00\", enable\ncounter, 8 bits, steps +1, -1"},
		{"counters-ok", "sr",
			"register, 16 bits, rising_edge(clk), enable\nshift " +
				"register, 16 stages of 1 bit, right, loadable"},
		{"counters-ok", "d3",
			"register, 8 bits, rising_edge(clk)\nshift register, 3 " +
				"stages of 8 bits, from d1"},
		{"counters-ok", "sw",
			"register, 8 bits, rising_edge(clk)\nshift register, 2 " +
				"stages of 4 bits, left"},
		{"read-address-ok", "m0",
			"RAM 8x4, 1 write port, 1 read port write-first, with " +
				"contents"},
		{"read-address-ok", "m1",
			"RAM 8x4, 1 write port, 1 read port write-first, with " +
				"contents"},
		{"read-address-ok", "m3",
			"RAM 8x4, 1 write port, 1 read port combinational, with " +
				"contents"},
		{"read-address-ok", "a0",
			"register, 3 bits, rising_edge(clk), starts at \"010\""},
		{"read-address-ok", "a2",
			"register, 3 bits, rising_edge(clk), enable en, starts at " +
				"\"010\""},
		{"read-address-ok", "q0",
			"output of memory m0, 4 bits, rising_edge(clk)"},
		{"read-address-ok", "q3", "output of memory m3, 4 bits"},
		{"memories-ok", "a",
			"RAM 16x8, 1 write port, 1 read port write-first, 1 read " +
				"port combinational, with contents"},
		{"memories-ok", "r", "register, 128 bits"},
		{"memories-ok", "t",
			"RAM 16x8, 1 write port, 2 read ports read-first, with " +
				"contents"},
		{"memories-ok", "ents",
			"RAM 16x9, 1 write port, 1 read port combinational, with " +
				"contents"},
		{"latches", "lat", "latch, 4 bits, enable en"},
		{"latches", "latrst", "latch, 4 bits, enable"},
		{"latches", "part", "4 bits: 2 latch, 2 combinational"},
		{"registers-ok", "nothing", ""},
		{"registers-ok", "", ""},
	} {
		z := describer(t, x.design)
		if got := strings.Join(z.Object(x.object), "\n"); got != x.want {
			t.Errorf("{%q, %q, %q},", x.design, x.object, got)
		}
	}
}
