package trace_test

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracetest"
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

// TestSameFileTwice (#73): when chunks of a run in progress are gone, as
// an older gohard that ran the same trace file may leave it, Commit
// fails and keeps the old file; it never writes a trace without its
// chunks.
func TestSameFileTwice(t *testing.T) {
	fsys := newFS(t)
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	writeTrace(t, fsys, "a.trace", b)
	w := chunked(t, fsys, "a.trace", a)
	if err := fsys.Remove(root + "/objects/" +
		w.Chunks()[0].Hash); err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(); err == nil ||
		!strings.Contains(err.Error(), "another run") {
		t.Errorf("Commit without its chunks: %v", err)
	}
	tr, err := trace.Read(fsys, root+"/a.trace")
	if err != nil || !bytes.Equal(trace.Encode(tr), trace.Encode(b)) {
		t.Errorf("the old trace is gone: %v", err)
	}
}

// TestAbortKeepsOthers (#101): a run that is dropped never takes chunks
// from another run in progress, of the same trace file or of another,
// whichever started first; when the other ends, no mark is left.
func TestAbortKeepsOthers(t *testing.T) {
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	for _, other := range []string{"a.trace", "b.trace"} {
		for _, first := range []bool{true, false} {
			fsys := newFS(t)
			hb := writeTrace(t, fsys, "old.trace", b)
			drop := chunked(t, fsys, "a.trace", a)
			keep := chunked(t, fsys, other, a)
			if !first {
				drop, keep = keep, drop
			}
			name := root + "/" + other
			if !first {
				name = root + "/a.trace"
			}
			drop.Abort()
			if err := keep.Commit(); err != nil {
				t.Fatalf("%s, first %v: %v", other, first, err)
			}
			tr, err := trace.Read(fsys, name)
			if err != nil || !bytes.Equal(trace.Encode(tr),
				trace.Encode(a)) {
				t.Errorf("%s, first %v: %v", other, first, err)
			}
			if _, err := trace.Read(fsys, root+
				"/old.trace"); err != nil {
				t.Error(err)
			}
			if got := len(stored(t, fsys)); got != len(hb)+
				len(keep.Chunks()) {
				t.Errorf("%d chunks", got)
			}
			es, err := fsys.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range es {
				if strings.HasSuffix(e.Name(), ".part") {
					t.Errorf("%s, first %v: %s stays", other, first,
						e.Name())
				}
			}
		}
	}
}

// meanwhileFS runs do right before the first chunk is removed.
type meanwhileFS struct {
	env.FS
	do func()
}

func (m *meanwhileFS) ReadDir(name string) ([]fs.DirEntry, error) {
	es, err := m.FS.ReadDir(name)
	if do := m.do; do != nil {
		m.do = nil
		do()
	}
	return es, err
}

// TestPruneMeanwhile (#101): a run that starts, or starts and ends, while
// chunks are being removed keeps the ones it uses.
func TestPruneMeanwhile(t *testing.T) {
	a := tracetest.Sample()
	for _, ends := range []bool{false, true} {
		plain := newFS(t)
		m := &meanwhileFS{FS: plain}
		w := chunked(t, m, "a.trace", a)
		var w2 *trace.FileWriter
		m.do = func() {
			w2 = chunked(t, plain, "b.trace", a)
			if ends {
				if err := w2.Commit(); err != nil {
					t.Error(err)
				}
			}
		}
		w.Abort()
		if !ends {
			if err := w2.Commit(); err != nil {
				t.Error(err)
			}
		}
		if _, err := trace.Read(plain, root+"/b.trace"); err != nil {
			t.Errorf("ends %v: %v", ends, err)
		}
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

// TestSweep (#101): the first run that finds itself alone removes what
// killed runs left: their marks, their chunks and a chunk that was half
// written. Not while another run goes on, and not if a trace file in the
// folder is damaged.
func TestSweep(t *testing.T) {
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	c := record(t, nil, tracetest.Random(4, 8, 30))
	const half = "/objects/.0123456789abcdef0123456789abcdef" +
		"0123456789abcdef0123456789abcdef.1.tmp"
	for _, x := range []struct{ live, damaged, other bool }{
		{}, {live: true}, {damaged: true}, {other: true},
	} {
		sim := simenv.New(simenv.Options{Dir: root}).FS
		keep := writeTrace(t, sim, "keep.trace", b)
		killed := chunked(t, sim, "killed.trace", a)
		if err := sim.WriteFile(root+half, []byte("x"),
			0o644); err != nil {
			t.Fatal(err)
		}
		if !x.live {
			sim.EndLocks()
		}
		if x.damaged {
			if err := sim.WriteFile(root+"/bad.trace",
				[]byte("gohard-trace 99\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if x.other { // a file of someone else
			if err := sim.WriteFile(root+"/objects/README", nil,
				0o644); err != nil {
				t.Fatal(err)
			}
		}
		next := writeTrace(t, sim, "next.trace", c)
		got := stored(t, sim)
		_, err := sim.Stat(root + "/killed.trace.part")
		for _, h := range slices.Concat(keep, next) {
			if !slices.Contains(got, h) {
				t.Errorf("%+v: chunk %s is gone", x, h)
			}
		}
		n := len(keep) + len(next)
		if x.live || x.damaged {
			if n += len(killed.Chunks()) + 1; err != nil {
				t.Errorf("%+v: the mark: %v", x, err)
			}
		} else if err == nil {
			t.Errorf("%+v: the mark stays", x)
		}
		if x.other {
			n++
		}
		if len(got) != n {
			t.Errorf("%+v: %d files, want %d: %v", x, len(got), n, got)
		}
		if !x.live {
			continue
		}
		if err := killed.Commit(); err != nil {
			t.Error(err)
		}
		if tr, err := trace.Read(sim, root+
			"/killed.trace"); err != nil ||
			!bytes.Equal(trace.Encode(tr), trace.Encode(a)) {
			t.Errorf("the run in progress: %v", err)
		}
	}
}

// TestAbortTogether (#101): two runs of one trace file leave nothing of the
// one that is stopped, or of both, in whatever order they end.
func TestAbortTogether(t *testing.T) {
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	for _, first := range []bool{true, false} {
		fsys := newFS(t)
		x, y := chunked(t, fsys, "a.trace", a), chunked(t, fsys,
			"a.trace", b)
		if !first {
			x, y = y, x
		}
		x.Abort()
		if len(stored(t, fsys)) == 0 {
			t.Error("the chunks of a run in progress are gone")
		}
		y.Abort()
		if got := stored(t, fsys); len(got) > 0 {
			t.Errorf("first %v: %v stay", first, got)
		}
		if _, err := fsys.Stat(root + "/a.trace.part"); err == nil {
			t.Errorf("first %v: the mark stays", first)
		}

		x, y = chunked(t, fsys, "a.trace", a), chunked(t, fsys,
			"a.trace", b)
		if !first {
			x, y = y, x
		}
		x.Abort()
		if err := y.Commit(); err != nil {
			t.Fatal(err)
		}
		if got := stored(t, fsys); len(got) != len(y.Chunks()) {
			t.Errorf("first %v: %d chunks, want %d", first, len(got),
				len(y.Chunks()))
		}
	}
}
