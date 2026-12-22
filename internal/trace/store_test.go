package trace_test

import (
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracetest"
)

// chunked returns an unfinished FileWriter of tr that stores chunks.
func chunked(t *testing.T, fsys env.FS, name string, tr *trace.Trace,
) *trace.FileWriter {
	t.Helper()
	w := trace.NewFileWriter(fsys, root+"/"+name,
		trace.StreamOptions{ChunkEntries: 20, Inline: -1})
	replay(t, tr, w)
	return w
}

// brokenRead gives an I/O error in the middle of the file name.
type brokenRead struct {
	env.FS
	name string
}

type shortFile struct{ io.Reader }

func (shortFile) Close() error { return nil }

func (b brokenRead) Open(name string) (io.ReadCloser, error) {
	if name != b.name {
		return b.FS.Open(name)
	}
	return shortFile{io.MultiReader(strings.NewReader("goh"),
		errReader{})}, nil
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errors.New("input/output error")
}

// TestPruneUnsure (#73): chunks stay when it is not certain which ones a
// trace file in the folder names: a damaged manifest, one of a later
// version, or one that cannot be read.
func TestPruneUnsure(t *testing.T) {
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	replace := func(old, repl string) func(env.FS) env.FS {
		return func(fsys env.FS) env.FS {
			name := root + "/keep.trace"
			data, err := fsys.ReadFile(name)
			if err != nil || !bytes.Contains(data, []byte(old)) {
				t.Fatalf("no %q: %v", old, err)
			}
			if err := fsys.WriteFile(name, bytes.Replace(data,
				[]byte(old), []byte(repl), 1), 0o644); err != nil {
				t.Fatal(err)
			}
			return fsys
		}
	}
	for name, damage := range map[string]func(env.FS) env.FS{
		"bad line": replace("\nchunk ", "\nchunky "),
		"later":    replace("gohard-trace 2 ", "gohard-trace 3 "),
		"CRLF":     replace("chunked\n", "chunked\r\n"),
		"I/O error": func(fsys env.FS) env.FS {
			return brokenRead{fsys, root + "/keep.trace"}
		},
	} {
		fsys := newFS(t)
		ha := writeTrace(t, fsys, "keep.trace", a)
		writeTrace(t, fsys, "a.trace", a)
		writeTrace(t, damage(fsys), "a.trace", b)
		got := stored(t, fsys)
		for _, h := range ha {
			if !slices.Contains(got, h) {
				t.Errorf("%s: chunk %s is gone", name, h)
			}
		}
	}
}

// TestSameFileTwice (#73): when another run of the same trace file ends
// first and takes shared chunks with it, Commit fails and keeps the old
// file; it never writes a trace without its chunks.
func TestSameFileTwice(t *testing.T) {
	fsys := newFS(t)
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	writeTrace(t, fsys, "a.trace", b)
	w1 := chunked(t, fsys, "a.trace", a)
	w2 := chunked(t, fsys, "a.trace", a)
	w1.Abort()
	if err := w2.Commit(); err == nil ||
		!strings.Contains(err.Error(), "another run") {
		t.Errorf("Commit without its chunks: %v", err)
	}
	tr, err := trace.Read(fsys, root+"/a.trace")
	if err != nil || !bytes.Equal(trace.Encode(tr), trace.Encode(b)) {
		t.Errorf("the old trace is gone: %v", err)
	}
}

// TestDamagedChunkRepaired (#73): a run again replaces a stored chunk
// that has its size but not its bytes, as a power cut may leave it.
func TestDamagedChunkRepaired(t *testing.T) {
	fsys := newFS(t)
	a := tracetest.Sample()
	name := root + "/objects/" + writeTrace(t, fsys, "a.trace", a)[0]
	data, err := fsys.ReadFile(name)
	if err == nil {
		err = fsys.WriteFile(name, make([]byte, len(data)), 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trace.Read(fsys, root+"/a.trace"); err == nil {
		t.Fatal("damage not found")
	}
	writeTrace(t, fsys, "a.trace", a)
	if _, err := trace.Read(fsys, root+"/a.trace"); err != nil {
		t.Error(err)
	}
}
