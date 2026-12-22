package waveform_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/fst"
	"github.com/connerohnesorge/gohard/v2/internal/trace/ghw"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracetest"
	"github.com/connerohnesorge/gohard/v2/internal/trace/vcd"
)

// TestChunkedExports (#73): every exporter gives the same bytes from a
// trace read chunk by chunk as from the trace in memory: the corpus
// goldens, the source fixtures and random traces.
func TestChunkedExports(t *testing.T) {
	trs := map[string]*trace.Trace{"sample": tracetest.Sample()}
	for _, glob := range []string{"../../../testdata/corpus/*/golden/" +
		"trace.txt", "../testdata/*.trace"} {
		files, err := filepath.Glob(glob)
		if err != nil || len(files) < 3 {
			t.Fatalf("%s: %d files, %v", glob, len(files), err)
		}
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if trs[f], err = trace.Decode(data); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
		}
	}
	for _, seed := range []uint64{1, 2, 3, 4, 5} {
		r := trace.NewRecorder(nil)
		if err := tracetest.Random(seed, 8, 60).Feed(r); err != nil {
			t.Fatal(err)
		}
		tr, err := r.Trace()
		if err != nil {
			t.Fatal(err)
		}
		trs["random "+string(rune('0'+seed))] = tr
	}
	for name, tr := range trs {
		objs := map[string][]byte{}
		w := trace.NewStreamWriter(trace.StreamOptions{ChunkEntries: 50,
			Inline: -1, Put: func(c trace.Chunk, data []byte) error {
				objs[c.Hash] = data
				return nil
			}})
		if err := feed(w, tr); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data, err := w.File()
		if err != nil {
			t.Fatal(err)
		}
		r, err := trace.NewReader(data,
			func(h string) ([]byte, error) { return objs[h], nil })
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		for _, x := range []trace.Exporter{vcd.Exporter{},
			fst.Exporter{}, ghw.Exporter{}} {
			a, aerr := x.Export(tr)
			b, berr := trace.Export(x, r)
			gaps := x.Name() == "ghw" &&
				strings.HasSuffix(name, "hardware.trace")
			if gaps != (aerr != nil) || gaps != (berr != nil) {
				t.Errorf("%s: %s: errors %v and %v", name, x.Name(),
					aerr, berr)
			}
			if !bytes.Equal(a, b) {
				t.Errorf("%s: %s export differs", name, x.Name())
			}
		}
		// A chunk that cannot be read is an error of every export.
		clear(objs)
		if r, err = trace.NewReader(data, func(string) ([]byte, error) {
			return nil, errors.New("gone")
		}); err != nil {
			t.Fatal(err)
		}
		for _, x := range []trace.Exporter{vcd.Exporter{},
			fst.Exporter{}, ghw.Exporter{}} {
			if _, err := trace.Export(x, r); len(tr.Changes) > 0 &&
				err == nil {
				t.Errorf("%s: %s export without its chunks", name,
					x.Name())
			}
		}
	}
}

// feed writes the recorded trace tr to w, all changes and events of a
// cycle together.
func feed(w trace.Writer, tr *trace.Trace) error {
	err := w.Begin(tr.Header, trace.Design{Types: tr.Types,
		Scopes: tr.Scopes, Signals: tr.Signals, Processes: tr.Processes,
		Names: tr.Names})
	ei := 0
	for ci := 0; err == nil && (ci < len(tr.Changes) ||
		ei < len(tr.Events)); {
		if ei < len(tr.Events) && (ci == len(tr.Changes) ||
			tr.Events[ei].Time < tr.Changes[ci].Time ||
			tr.Events[ei].Time == tr.Changes[ci].Time &&
				tr.Events[ei].Delta <= tr.Changes[ci].Delta) {
			err = w.Event(tr.Events[ei])
			ei++
			continue
		}
		err = w.Change(tr.Changes[ci])
		ci++
	}
	if err != nil {
		return err
	}
	return w.End(tr.Header.End)
}
