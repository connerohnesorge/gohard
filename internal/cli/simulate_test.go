package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestFindCandidate: matching is case-insensitive, a library prefix
// selects the bare entity, and only listed candidates ever match.
func TestFindCandidate(t *testing.T) {
	cands := []string{"top_tb", "sev_tb"}
	for _, n := range []string{"top_tb", "TOP_TB", "work.Top_Tb",
		"lib.top_tb"} {
		if got, ok := findCandidate(cands, n); !ok || got != "top_tb" {
			t.Errorf("findCandidate(%q) = %q, %v", n, got, ok)
		}
	}
	for _, n := range []string{"", "nope", "top", "top_tb.x"} {
		if got, ok := findCandidate(cands, n); ok {
			t.Errorf("findCandidate(%q) matched %q", n, got)
		}
	}
}

// TestDiffTraces: equal traces say so, also when the recorded one is of
// before #73 (no process source references); a difference names the
// first differing line with both sides; and the chunks of a recorded
// long trace are still there to compare with. A damaged recorded trace is
// no error: the new one must still replace it.
func TestDiffTraces(t *testing.T) {
	const name = "/w/t.trace"
	record := func(fsys env.FS, src string, edges, inline int,
	) *trace.FileWriter {
		t.Helper()
		w := trace.NewFileWriter(fsys, name, trace.StreamOptions{
			ChunkEntries: 8, Inline: inline})
		err := w.Begin(trace.Header{Testbench: "tb"}, trace.Design{
			Types: []trace.Type{{Name: "bit_t", Kind: trace.Logic}},
			Signals: []trace.Signal{{Path: "tb.clk", Type: "bit_t",
				Dir: trace.Internal}},
			Processes: []trace.Process{{Path: "tb.p", Src: src}}})
		for i := range edges {
			err = errors.Join(err, w.Change(trace.Change{
				Time: trace.Time(i), Process: 1,
				Value: trace.Int(int64(2 + i%2))}))
		}
		if err = errors.Join(err, w.End(100)); err != nil {
			t.Fatal(err)
		}
		return w
	}
	const src = "a.vhd:1.1-2.3"
	run := func(oldSrc string, oldEdges, edges, inline int) string {
		t.Helper()
		fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
		if oldEdges >= 0 {
			if err := record(fsys, oldSrc, oldEdges,
				inline).Commit(); err != nil {
				t.Fatal(err)
			}
		}
		var buf bytes.Buffer
		inv := &Invocation{stderr: &buf, Env: env.Env{FS: fsys}}
		if err := diffTraces(inv, "t.trace", name,
			record(fsys, src, edges, inline)); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	damaged := func() string {
		t.Helper()
		fsys := simenv.New(simenv.Options{Dir: "/w"}).FS
		old := record(fsys, src, 50, -1)
		err := errors.Join(old.Commit(), fsys.WriteFile("/w/objects/"+
			old.Chunks()[6].Hash, nil, 0o644))
		var buf bytes.Buffer
		inv := &Invocation{stderr: &buf, Env: env.Env{FS: fsys}}
		cur := record(fsys, src, 60, -1)
		err = errors.Join(err, diffTraces(inv, "t.trace", name, cur),
			cur.Commit())
		if err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if got := damaged(); !strings.Contains(got, "is damaged") {
		t.Errorf("a damaged recorded trace: %q", got)
	}
	for _, c := range []struct {
		src                string
		old, edges, inline int
		want               []string
	}{
		{src, 5, 5, 0, []string{"matches"}},
		{"", 5, 5, 0, []string{"matches"}},
		{"", 50, 50, -1, []string{"matches"}},
		{src, -1, 5, 0, []string{"no recorded"}},
		{src, 3, 5, 0, []string{"line 10", "-end of trace",
			`+"3 0 tb.clk 1 p1"`}},
		{"", 40, 30, -1, []string{"line 37",
			`-"30 0 tb.clk 0 p1"`, "+end of trace"}},
	} {
		got := run(c.src, c.old, c.edges, c.inline)
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: %q lacks %q", c, got, w)
			}
		}
	}
}
