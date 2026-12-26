package server

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/jsonrpc2"
)

// fakeSynth is a Synthesizer that takes a fixed number of slices, logs
// them and says which text it saw.
type fakeSynth struct {
	slices int
	log    *[]string
}

func (f fakeSynth) Synthesis(snap *Snapshot) Task[*Synthesis] {
	r := &Synthesis{}
	for _, d := range snap.Documents() {
		r.Diagnostics = append(r.Diagnostics, FileDiagnostics{URI: d.URI,
			Diagnostics: []diag.Diagnostic{{Line: 1, Col: 1,
				Code: diag.SynthLatch, Severity: diag.Warning,
				Message: string(d.Text())}}})
	}
	if len(r.Diagnostics) == 0 {
		r = nil
	}
	var step func(n int) Task[*Synthesis]
	step = func(n int) Task[*Synthesis] {
		return TaskFunc[*Synthesis](func(int) Slice[*Synthesis] {
			*f.log = append(*f.log, "synth")
			if n >= f.slices {
				return Slice[*Synthesis]{Done: true, Value: r}
			}
			return Slice[*Synthesis]{Next: step(n + 1),
				Report: &Report{Message: "synthesizing"}}
		})
	}
	return step(1)
}

func (f fakeSynth) HardwareHover(_ Query, hw *Snapshot) Task[[]string] {
	return Done([]string{fmt.Sprintf("hardware of %d", hw.ID)})
}

func (f fakeSynth) HardwareLenses(_, hw *Snapshot, _ string,
) Task[[]Lens] {
	return Done([]Lens{{Title: fmt.Sprintf("lens of %d", hw.ID)}})
}

func (f fakeSynth) Estimate(*Snapshot) Task[bool] {
	*f.log = append(*f.log, "estimate")
	return Done(true)
}

func (f fakeSynth) StateMachines(q Query) Task[[]StateMachine] {
	return Done([]StateMachine{{Name: fmt.Sprintf("s@%d", q.Offset),
		Reset: -1}})
}

func newSynthHarness(t *testing.T, steps int) *simHarness {
	t.Helper()

	h := newSimHarness(t, 1)
	h.s = New(Options{Analyzer: logged{slow{hover: 1, diags: 1}, &h.log},
		Synthesizer: fakeSynth{steps, &h.log}, Version: "t"})
	return h
}

func (h *simHarness) save() {
	h.clientf(`{"jsonrpc":"2.0","method":"textDocument/didSave",`+
		`"params":{"textDocument":{"uri":%q}}}`, uri)
}

func (h *simHarness) replace(version int, text string) {
	h.clientf(`{"jsonrpc":"2.0","method":"textDocument/didChange",`+
		`"params":{"textDocument":{"uri":%q,"version":%d},`+
		`"contentChanges":[{"text":%q}]}}`, uri, version, text)
}

// synthesized returns the texts of the synth/ diagnostics published
// since the message at from, and fails if one was not that of the
// document then.
func (h *simHarness) synthesized(from int) []string {
	h.t.Helper()
	var out []string
	for _, s := range h.sent[from:] {
		n, ok := s.msg.(*jsonrpc2.Notification)
		if !ok || n.Method != publishMethod {
			continue
		}
		var p struct {
			Diagnostics []struct{ Code, Message string }
		}
		if err := json.Unmarshal(n.Params, &p); err != nil {
			h.t.Fatal(err)
		}
		for _, d := range p.Diagnostics {
			if strings.HasPrefix(d.Code, "synth/") {
				out = append(out, d.Message)
			}
		}
	}
	return out
}

// TestSynthesisOnSave: the first load and each save synthesize once,
// after the diagnostics; an edit alone does not.
func TestSynthesisOnSave(t *testing.T) {
	h := newSynthHarness(t, 3)
	h.start(`{}`)
	if count(h.log, "synth") != 3 {
		t.Fatalf("after the first load: %v", h.log)
	}
	h.open(uri, "one")
	h.drain()
	n := len(h.sent)
	h.replace(2, "two")
	h.drain()
	if got := h.synthesized(n); len(got) != 0 {
		t.Fatalf("an edit published %q", got)
	}
	n = len(h.sent)
	h.save()
	h.drain()
	if got := h.synthesized(n); !slices.Equal(got, []string{"two"}) {
		t.Fatalf("a save published %q", got)
	}
	h.cfg.Synth.CheckOnSave = false
	h.clientf(`{"jsonrpc":"2.0","method":"textDocument/didSave",` +
		`"params":{"textDocument":{"uri":"file:///work/gohard.yaml"}}}`)
	h.drain()
	n = len(h.sent)
	h.save()
	h.drain()
	if got := h.synthesized(n); len(got) != 0 {
		t.Fatalf("synth.check_on_save false published %q", got)
	}
}

// TestSynthesisCut: an edit at any slice of a synthesis drops it, so
// that no finding of an older text is published (P6).
func TestSynthesisCut(t *testing.T) {
	cut := 0
	for at := 1; at <= 8; at++ {
		h := newSynthHarness(t, 6)
		h.start(`{}`)
		h.open(uri, "old")
		h.drain()
		h.log = nil
		h.save()
		for count(h.log, "synth") < min(at, 6) && h.step() {
		}
		n := len(h.sent)
		h.replace(2, "new")
		h.drain()
		if got := h.synthesized(n); len(got) != 0 {
			t.Fatalf("slice %d: published %q", at, got)
		}
		if count(h.log, "synth") < 6 {
			cut++
		}
	}
	if cut < 5 {
		t.Fatalf("only %d syntheses cut short", cut)
	}
}

// TestEstimateAfterSynthesis: the estimates come after the diagnostics
// of the save are published, and the lenses are asked for again.
func TestEstimateAfterSynthesis(t *testing.T) {
	h := newSynthHarness(t, 3)
	h.start(`{"workspace":{"codeLens":{"refreshSupport":true}}}`)
	h.open(uri, "one")
	h.drain()
	h.log = nil
	n := len(h.sent)
	h.save()
	for count(h.log, "estimate") == 0 && h.step() {
	}
	if got := h.synthesized(n); !slices.Equal(got, []string{"one"}) {
		t.Fatalf("published before the estimate: %q", got)
	}
	refreshes := func() (k int) {
		for _, s := range h.sent[n:] {
			if r, ok := s.msg.(*jsonrpc2.Request); ok &&
				r.Method == "workspace/codeLens/refresh" {
				k++
			}
		}
		return k
	}
	before := refreshes()
	h.drain()
	if count(h.log, "estimate") != 1 || refreshes() != before+1 {
		t.Fatalf("%v, %d and %d refreshes", h.log, before, refreshes())
	}
}

// TestSynthesisYields: a request during a synthesis runs first.
func TestSynthesisYields(t *testing.T) {
	h := newSynthHarness(t, 9)
	h.start(`{}`)
	h.open(uri, "text")
	h.drain()
	h.log = nil
	h.save()
	for count(h.log, "synth") < 2 && h.step() {
	}
	h.clientf(`{"jsonrpc":"2.0","id":7,"method":"textDocument/hover",`+
		`"params":{"textDocument":{"uri":%q},`+
		`"position":{"line":0,"character":0}}}`, uri)
	h.drain()
	i := slices.Index(h.log, "hover")
	if i < 0 || count(h.log[i:i+3], "hover") != 3 {
		t.Fatalf("the hover was interrupted: %v", h.log)
	}
	if count(h.log, "synth") != 9 {
		t.Fatalf("the synthesis did not go on: %v", h.log)
	}
	if r := string(h.response(7).Result); !strings.Contains(r,
		"hardware of") {
		t.Fatalf("hover %s", r)
	}
}

// TestMachineRequest: gohard/fsm with and without a position.
func TestMachineRequest(t *testing.T) {
	h := newSynthHarness(t, 1)
	h.start(`{}`)
	h.open(uri, "text")
	h.clientf(`{"jsonrpc":"2.0","id":1,"method":"gohard/fsm",`+
		`"params":{"textDocument":{"uri":%q}}}`, uri)
	h.clientf(`{"jsonrpc":"2.0","id":2,"method":"gohard/fsm",`+
		`"params":{"textDocument":{"uri":%q},`+
		`"position":{"line":0,"character":2}}}`, uri)
	h.drain()
	for id, want := range map[int]string{1: `"s@-1"`, 2: `"s@2"`} {
		if r := string(h.response(id).Result); !strings.Contains(r, want) {
			t.Errorf("request %d: %s, want %s", id, r, want)
		}
	}
	h = newSimHarness(t, 1)
	h.start(`{}`)
	h.open(uri, "text")
	h.clientf(`{"jsonrpc":"2.0","id":1,"method":"gohard/fsm",`+
		`"params":{"textDocument":{"uri":%q}}}`, uri)
	h.drain()
	if h.response(1).Error == nil {
		t.Error("gohard/fsm without a synthesizer answered")
	}
}

// TestDiagrams: names and conditions with the characters that Mermaid
// and Graphviz give a meaning.
func TestDiagrams(t *testing.T) {
	m := StateMachine{Name: "s", Reset: 1, States: []MachineState{
		{Name: "a", DeadEnd: true}, {Name: `\b"c\`, Unreachable: true},
	}, Transitions: []Transition{
		{From: 1, To: 0, When: [][]string{{"x = '1'", "y"}, {"z; w: v"}}},
		{From: 0, To: 0, When: [][]string{{}}},
	}}
	const mermaid = `stateDiagram-v2
  state "a" as s0
  state "\b#quot;c\" as s1
  [*] --> s1
  s1 --> s0 : x = '1' and y or z#59; w#58; v
  s0 --> s0
`
	const dot = `digraph "s" {
  s0 [label="a", peripheries=2];
  s1 [label="\\b\"c\\", style=dashed];
  reset [shape=point];
  reset -> s1;
  s1 -> s0 [label="x = '1' and y or z; w: v"];
  s0 -> s0;
}
`
	if got := m.Mermaid(); got != mermaid {
		t.Errorf("Mermaid\n%s", got)
	}
	if got := m.Graphviz(); got != dot {
		t.Errorf("Graphviz\n%s", got)
	}
}
