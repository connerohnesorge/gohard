package repro_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/repro"
)

func TestForkName(t *testing.T) {
	for _, c := range []struct {
		name string
		n    int
		want string
	}{
		{"a/tb-0.trace", 0, "a/tb-0.trace"},
		{"a/tb-0.trace", 2, "a/tb-0.fork-2.trace"},
		{"a/tb-0.repro.json", 1, "a/tb-0.fork-1.repro.json"},
		{"a/tb-0.info", 1, "a/tb-0.fork-1.info"},
		{"x", 3, "x.fork-3"},
	} {
		if got := repro.ForkName(c.name, c.n); got != c.want {
			t.Errorf("fork %d of %s: %s, want %s", c.n, c.name, got,
				c.want)
		}
	}
}

// TestForcesHeader: a fork's number and forces round-trip, a run that
// is no fork has neither key, and a broken fork is refused.
func TestForcesHeader(t *testing.T) {
	h := repro.Header{Schema: repro.Schema, Standard: "2008",
		Testbench: "tb", Fork: 2, Forces: []repro.Force{
			{Time: "30 ns", Delta: 1, Signal: "tb.q(3)", Value: "X"},
			{Time: "31 ns", Signal: "tb.n", Value: "7"}}}
	h.Budgets.Time, h.Budgets.Delta, h.Budgets.Step = "1 ms", 1, 1
	b, err := repro.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repro.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fork != 2 || len(got.Forces) != 2 ||
		got.Forces[0] != h.Forces[0] || got.Forces[1] != h.Forces[1] {
		t.Fatalf("read back %+v", got)
	}
	plain := h
	plain.Fork, plain.Forces = 0, nil
	if b, err = repro.Marshal(plain); err != nil ||
		strings.Contains(string(b), "for") {
		t.Fatalf("a run that is no fork: %v\n%s", err, b)
	}
	for name, f := range map[string]func(*repro.Header){
		"no forces": func(h *repro.Header) { h.Forces = nil },
		"no number": func(h *repro.Header) { h.Fork = 0 },
		"negative":  func(h *repro.Header) { h.Fork = -1 },
		"large":     func(h *repro.Header) { h.Fork = repro.MaxFork + 1 },
		"bad time":  func(h *repro.Header) { h.Forces[0].Time = "x" },
		"unordered": func(h *repro.Header) { h.Forces[1].Time = "1 ns" },
		"no signal": func(h *repro.Header) { h.Forces[0].Signal = "" },
		"no value":  func(h *repro.Header) { h.Forces[0].Value = "" },
	} {
		x := h
		x.Forces = append([]repro.Force(nil), h.Forces...)
		f(&x)
		if _, err := repro.Marshal(x); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// TestForkOfReplay: the header of a fork of a replayed run has both, and
// its files are named after both.
func TestForkOfReplay(t *testing.T) {
	h := repro.Header{Schema: repro.Schema, Standard: "2008",
		Testbench: "tb", Seed: 3, Fork: 2, Forces: []repro.Force{
			{Time: "30 ns", Signal: "tb.n", Value: "7"}},
		Replay: &repro.Replay{Trace: repro.File{Path: "a.trace",
			SHA256: strings.Repeat("0", 64)}, Generics: []string{}}}
	h.Budgets.Time, h.Budgets.Delta, h.Budgets.Step = "1 ms", 1, 1
	if got := h.FileName(); got !=
		".gohard/traces/tb-3.replay.fork-2.repro.json" {
		t.Errorf("the file is %s", got)
	}
	b, err := repro.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	got, err := repro.Unmarshal(b)
	if err != nil {
		t.Fatal(err)
	}
	if got.Fork != 2 || len(got.Forces) != 1 || got.Replay == nil ||
		got.Replay.Trace != h.Replay.Trace {
		t.Errorf("read back %+v", got)
	}
}
