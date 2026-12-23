package repro

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
)

// TestReplay (#100): a header with a replay round-trips, names a file of
// its own, and a changed trace or map is a changed source.
func TestReplay(t *testing.T) {
	h := Header{Standard: "2008", Testbench: "cnt", Seed: 3, Version: "v",
		Budgets: Budgets{Time: "1 ms", Delta: 1, Step: 1},
		Replay: &Replay{Trace: File{"a.trace", Hash([]byte("a"))},
			Map:  &File{"m.map", Hash([]byte("m"))},
			Gaps: "hold", Setup: "2 ns", Generics: []string{"N=1"}}}
	data, err := Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	back, err := Unmarshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := Marshal(back); !bytes.Equal(again, data) {
		t.Errorf("not the same:\n%s\n%s", data, again)
	}
	if n := h.FileName(); n != TraceDir+"/cnt-3.replay.repro.json" {
		t.Error(n)
	}
	plain := h
	plain.Replay = nil
	if n := plain.FileName(); n != FileName("cnt", 3) ||
		RunDir(plain) == RunDir(h) {
		t.Errorf("%s: a run and its replay share a folder", n)
	}
	if b, err := Marshal(plain); err != nil ||
		strings.Contains(string(b), "replay") {
		t.Errorf("a run of a test bench has the key: %v", err)
	}
	for _, c := range []struct {
		files map[string][]byte
		want  []string
	}{
		{map[string][]byte{"a.trace": []byte("a"),
			"m.map": []byte("m")}, nil},
		{map[string][]byte{"a.trace": []byte("b"),
			"m.map": []byte("m")}, []string{"a.trace"}},
		{map[string][]byte{"a.trace": []byte("a")}, []string{"m.map"}},
	} {
		fsys := simenv.New(simenv.Options{Dir: "/w", Files: c.files}).FS
		got, err := Verify(fsys, "/w", h, "v")
		if err != nil || !slices.Equal(got.Changed, c.want) {
			t.Errorf("changed %v (%v), want %v", got.Changed, err, c.want)
		}
	}
	for _, r := range []Replay{
		{Trace: File{"../a", Hash(nil)}},
		{Trace: File{"a", "00"}},
		{Trace: File{"a", Hash(nil)}, Map: &File{"/m", Hash(nil)}},
	} {
		h.Replay = &r
		if _, err := Marshal(h); err == nil {
			t.Errorf("%+v is valid", r)
		}
	}
}
