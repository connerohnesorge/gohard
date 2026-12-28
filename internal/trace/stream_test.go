package trace_test

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracetest"
)

// objects is an object store in memory.
type objects map[string][]byte

func (o objects) options(chunk int, c trace.Codec) trace.StreamOptions {
	return trace.StreamOptions{ChunkEntries: chunk, Inline: -1, Codec: c,
		Put: func(c trace.Chunk, data []byte) error {
			o[c.Hash] = data
			return nil
		}}
}

func (o objects) get(h string) ([]byte, error) {
	b, ok := o[h]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return b, nil
}

// replay feeds the recorded trace t to w.
func replay(t testing.TB, tr *trace.Trace, w trace.Writer) {
	t.Helper()
	err := w.Begin(tr.Header, trace.Design{Types: tr.Types,
		Scopes: tr.Scopes, Signals: tr.Signals, Processes: tr.Processes,
		Names: tr.Names})
	ei := 0
	event := func() {
		if err == nil {
			err = w.Event(tr.Events[ei])
		}
		ei++
	}
	for _, c := range tr.Changes {
		for ei < len(tr.Events) && (tr.Events[ei].Time < c.Time ||
			tr.Events[ei].Time == c.Time &&
				tr.Events[ei].Delta < c.Delta) {
			event()
		}
		if err == nil {
			err = w.Change(c)
		}
	}
	for ei < len(tr.Events) {
		event()
	}
	if err == nil {
		err = w.End(tr.Header.End)
	}
	if err != nil {
		t.Fatal(err)
	}
}

// open reads what w wrote to o.
func (o objects) open(t testing.TB, w *trace.StreamWriter) *trace.Reader {
	t.Helper()
	data, err := w.File()
	if err != nil {
		t.Fatal(err)
	}
	if !trace.IsManifest(data) {
		t.Fatal("not a manifest")
	}
	r, err := trace.NewReader(data, o.get)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// agrees checks that r answers as the in-memory trace want does.
func agrees(t *testing.T, name string, r *trace.Reader,
	want *trace.Trace, queries int,
) {
	t.Helper()
	back, err := r.Trace()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if n, a, b, ok := trace.FirstDiff(trace.Encode(want),
		trace.Encode(back)); ok {
		t.Fatalf("%s: line %d: %q, want %q", name, n, b, a)
	}
	var steps []trace.Step
	for st, err := range r.Steps() {
		if err != nil {
			t.Fatal(err)
		}
		steps = append(steps, st)
	}
	if !reflect.DeepEqual(steps, trace.Settle(want)) {
		t.Fatalf("%s: other settled steps", name)
	}
	if len(want.Signals) == 0 {
		return
	}
	rng := &env.SplitMix64{State: 73}
	for range queries {
		sig := env.Intn(rng, len(want.Signals))
		path := want.Signals[sig].Path
		at := trace.Time(env.Intn(rng, int(want.Header.End)+3))
		if n := len(want.Changes); n > 0 && env.Intn(rng, 2) == 0 {
			at = want.Changes[env.Intn(rng, n)].Time
		}
		d := []uint32{0, 1, 2, math.MaxUint32}[env.Intn(rng, 4)]
		v, c, ok := want.ValueAtDelta(path, at, d)
		gv, gc, gok, err := r.ValueAtDelta(path, at, d)
		if err != nil || gok != ok || !gv.Equal(v) ||
			!reflect.DeepEqual(gc, c) {
			t.Fatalf("%s: %s at %d+%d: %v %v %v %v, want %v %v %v", name,
				path, at, d, gv, gc, gok, err, v, c, ok)
		}
	}
	sig := env.Intn(rng, len(want.Signals))
	cs, err := r.ChangesOf(sig)
	if err != nil || !reflect.DeepEqual(cs, want.ChangesOf(sig)) {
		t.Fatalf("%s: other changes of signal %d (%v)", name, sig, err)
	}
}

// TestStreamMatchesRecorder (#73): on random streams, whose entries
// come in any order within a delta, a StreamWriter of any chunk size
// and codec stores the trace a Recorder builds; its Reader answers
// every lookup as that trace does; the open entries stay within the
// chunk size plus one delta; and the root is that of the trace,
// whatever the codec.
func TestStreamMatchesRecorder(t *testing.T) {
	for seed := range uint64(300) {
		s := tracetest.Random(seed, 8, 12)
		want := record(t, nil, s)
		delta := len(s.Design.Signals) + 1 // at most one event each
		for _, chunk := range []int{1, 3, 20} {
			roots := map[string]bool{}
			for _, codec := range []trace.Codec{trace.Packed,
				trace.Text} {
				name := fmt.Sprintf("seed %d chunk %d codec %d", seed,
					chunk, codec)
				o := objects{}
				w := trace.NewStreamWriter(o.options(chunk, codec))
				if err := s.Feed(w); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				if n := w.MaxOpen(); n >= chunk+delta {
					t.Fatalf("%s: %d open entries", name, n)
				}
				r := o.open(t, w)
				agrees(t, name, r, want, 20)
				roots[r.Root()] = true
			}
			if len(roots) != 1 {
				t.Fatalf("seed %d chunk %d: roots %v", seed, chunk,
					roots)
			}
		}
		w := trace.NewStreamWriter(trace.StreamOptions{})
		if err := s.Feed(w); err != nil {
			t.Fatal(err)
		}
		got, _ := w.Root()
		if root, err := trace.Root(want); err != nil || root != got {
			t.Fatalf("seed %d: Root %s %v, written %s", seed, root, err,
				got)
		}
		if data, _ := w.File(); !bytes.Equal(data, trace.Encode(want)) {
			t.Fatalf("seed %d: a short trace is not its text", seed)
		}
	}
}

// TestStreamCorpus: every corpus golden, in v1 and v2 text, and every
// source fixture
// survives text, chunks and text again byte for byte, in both codecs
// and with the same root.
func TestStreamCorpus(t *testing.T) {
	all := corpusGoldens(t)
	for name, tr := range corpusGoldens(t) {
		// As recorded before #73, which is gohard-trace 1 text.
		for i := range tr.Processes {
			tr.Processes[i].Src = ""
		}
		if !bytes.HasPrefix(trace.Encode(tr),
			[]byte(trace.Magic+"\n")) {
			t.Errorf("%s: not v1 text without src", name)
		}
		all[name+" v1"] = tr
	}
	for name := range sources {
		all[name], _ = fixture(t, name)
	}
	for _, name := range slices.Sorted(maps.Keys(all)) {
		tr := all[name]
		root := ""
		for _, codec := range []trace.Codec{trace.Packed, trace.Text} {
			o := objects{}
			w := trace.NewStreamWriter(o.options(64, codec))
			replay(t, tr, w)
			r := o.open(t, w)
			agrees(t, name, r, tr, 200)
			if root != "" && r.Root() != root {
				t.Errorf("%s: the codec changes the root", name)
			}
			root = r.Root()
			var lines []string
			for l, err := range r.Lines() {
				if err != nil {
					t.Fatal(err)
				}
				lines = append(lines, l)
			}
			if strings.Join(lines, "\n")+"\n" !=
				string(trace.Encode(tr)) {
				t.Errorf("%s: Lines is not the text", name)
			}
		}
	}
}

// TestRootPinned: the root is part of the format; a change of it
// rewrites every trace_sha256.
func TestRootPinned(t *testing.T) {
	const want = "0547e964c8320c0d8573473f5f60d81f8f06929b0418eb96bdceab744d450dc0"
	got, err := trace.Root(tracetest.Sample())
	if err != nil || got != want {
		t.Errorf("root %s %v, want %s", got, err, want)
	}
}

// TestHugeSignal: a signal declared longer than memory that never gets a
// value costs nothing (P6).
func TestHugeSignal(t *testing.T) {
	for _, r := range []string{"0 to 4611686018427387902",
		"-9223372036854775808 to 9223372036854775807"} {
		text := "gohard-trace 1\ntestbench tb\nend 5\n" +
			"type l logic\ntype v array l\n" +
			"signal tb.a l signal\nsignal tb.b v signal " + r + "\n" +
			"0 0 tb.a 0 -\n"
		rd, err := trace.NewReader([]byte(text), nil)
		if err != nil {
			continue // not a trace
		}
		if _, err := rd.Trace(); err != nil {
			t.Error(err)
		}
		if _, _, ok, err := rd.ValueAt("tb.b", 5); ok || err != nil {
			t.Errorf("a value: %v %v", ok, err)
		}
	}
}

func TestEntriesFrom(t *testing.T) {
	tr := tracetest.Sample()
	o := objects{}
	w := trace.NewStreamWriter(o.options(5, trace.Packed))
	replay(t, tr, w)
	r := o.open(t, w)
	for _, at := range []trace.Time{0, 1, 20 * tracetest.NS,
		20*tracetest.NS + 1, 40 * tracetest.NS, 41 * tracetest.NS} {
		for d := range uint32(3) {
			want, got := 0, 0
			for e := range r.Entries() {
				if t, x := e.Pos(); t > at || t == at && x >= d {
					want++
				}
			}
			for _, err := range r.EntriesFrom(at, d) {
				if err != nil {
					t.Fatal(err)
				}
				got++
			}
			if got != want {
				t.Errorf("from %d+%d: %d entries, want %d", at, d, got,
					want)
			}
		}
	}
}

// TestStreamErrors: a StreamWriter refuses what a Recorder refuses.
func TestStreamErrors(t *testing.T) {
	ch := func(at trace.Time, sig int, v trace.Value) trace.Change {
		return trace.Change{Time: at, Signal: sig, Value: v}
	}
	l := trace.LogicValue
	for name, f := range map[string]func(w trace.Writer) error{
		"twice": func(w trace.Writer) error {
			_ = w.Change(ch(1, tracetest.SigClk, l('0')))
			_ = w.Change(ch(1, tracetest.SigClk, l('1')))
			return w.End(2)
		},
		"back in time": func(w trace.Writer) error {
			_ = w.Change(ch(1, tracetest.SigClk, l('0')))
			return w.Change(ch(0, tracetest.SigClk, l('1')))
		},
		"value": func(w trace.Writer) error {
			return w.Change(ch(1, tracetest.SigClk, trace.Int(9)))
		},
		"signal": func(w trace.Writer) error {
			return w.Change(ch(1, 99, l('0')))
		},
		"not observed": func(w trace.Writer) error {
			return w.Change(ch(1, tracetest.SigClk, trace.NotObserved))
		},
		"event": func(w trace.Writer) error {
			return w.Event(trace.Event{Kind: trace.Report, Line: 1,
				File: "a"})
		},
		"end": func(w trace.Writer) error {
			_ = w.Change(ch(5, tracetest.SigClk, l('0')))
			return w.End(4)
		},
	} {
		w := trace.NewStreamWriter(trace.StreamOptions{})
		r := trace.NewRecorder(nil)
		h := trace.Header{Testbench: "tb"}
		if err := errors.Join(w.Begin(h, tracetest.Design()),
			r.Begin(h, tracetest.Design())); err != nil {
			t.Fatal(err)
		}
		if f(w) == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := w.Root(); err == nil {
			t.Errorf("%s: a root after an error", name)
		}
		err := f(r)
		if _, terr := r.Trace(); err == nil && terr == nil {
			t.Errorf("%s: the Recorder accepts", name)
		}
	}
	w := trace.NewStreamWriter(trace.StreamOptions{ChunkEntries: 2,
		Put: func(trace.Chunk, []byte) error { return fs.ErrPermission }})
	if err := tracetest.Feed(w); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("a failed Put gives %v", err)
	}
}

// TestDamage: a changed, cut or grown manifest or chunk is an error or
// reads as the same trace; it never panics (P6).
func TestDamage(t *testing.T) {
	want := trace.Encode(tracetest.Sample())
	rng := &env.SplitMix64{State: 6}
	for _, codec := range []trace.Codec{trace.Packed, trace.Text} {
		o := objects{}
		w := trace.NewStreamWriter(o.options(20, codec))
		if err := tracetest.Feed(w); err != nil {
			t.Fatal(err)
		}
		file, _ := w.File()
		hashes := slices.Sorted(maps.Keys(o))
		for range 4000 {
			bad := maps.Clone(o)
			data := slices.Clone(file)
			h := hashes[env.Intn(rng, len(hashes))]
			inFile := env.Intn(rng, 4) == 0
			b := data
			if !inFile {
				b = slices.Clone(o[h])
			}
			i := env.Intn(rng, len(b))
			switch env.Intn(rng, 3) {
			case 0:
				b[i] ^= byte(1 << env.Intn(rng, 8))
			case 1:
				b = b[:i]
			case 2:
				b = slices.Insert(b, i, byte(rng.Uint64()))
			}
			if inFile {
				data = b
			} else {
				bad[h] = b
			}
			r, err := trace.NewReader(data, bad.get)
			if err != nil {
				continue
			}
			tr, err := r.Trace()
			if err == nil && !bytes.Equal(trace.Encode(tr), want) {
				t.Fatalf("codec %d: damage not found", codec)
			}
		}
	}
}

// FuzzReader: NewReader and Reader.Trace on any manifest and chunk end
// in an error or a valid trace.
func FuzzReader(f *testing.F) {
	for _, codec := range []trace.Codec{trace.Packed, trace.Text} {
		o := objects{}
		w := trace.NewStreamWriter(o.options(1<<16, codec))
		if err := tracetest.Feed(w); err != nil {
			f.Fatal(err)
		}
		file, _ := w.File()
		for _, b := range o {
			f.Add(file, b)
		}
	}
	f.Fuzz(func(t *testing.T, file, chunk []byte) {
		r, err := trace.NewReader(file,
			func(string) ([]byte, error) { return chunk, nil })
		if err != nil {
			return
		}
		for _, s := range r.Decls().Signals {
			if s.Len() > 1<<10 {
				t.Skip("memory")
			}
		}
		if tr, err := r.Trace(); err == nil {
			if _, err := trace.Decode(trace.Encode(tr)); err != nil {
				t.Fatal(err)
			}
		}
	})
}

const root = "/work"

func newFS(t *testing.T) env.FS {
	t.Helper()
	return simenv.New(simenv.Options{Dir: root}).FS
}

func stored(t *testing.T, fsys env.FS) []string {
	t.Helper()
	es, err := fsys.ReadDir(root + "/objects")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	var out []string
	for _, e := range es {
		out = append(out, e.Name())
	}
	return out
}

func writeTrace(t *testing.T, fsys env.FS, name string, tr *trace.Trace,
) []string {
	t.Helper()
	w := trace.NewFileWriter(fsys, filepath.Join(root, name),
		trace.StreamOptions{ChunkEntries: 20, Inline: -1})
	replay(t, tr, w)
	if err := w.Commit(); err != nil {
		t.Fatal(err)
	}
	var hs []string
	for _, c := range w.Chunks() {
		hs = append(hs, c.Hash)
	}
	slices.Sort(hs)
	return hs
}

// TestStore: the chunks of equal traces are stored once; replacing a
// trace removes the chunks nothing names any more, but not while
// another run is in progress; a missing chunk says what to do; Abort
// leaves nothing behind and keeps the old trace.
func TestStore(t *testing.T) {
	fsys := newFS(t)
	a := tracetest.Sample()
	b := record(t, nil, tracetest.Random(3, 8, 30))
	ha := writeTrace(t, fsys, "a.trace", a)
	if h := writeTrace(t, fsys, "a2.trace", a); !slices.Equal(h, ha) ||
		len(h) < 2 {
		t.Fatalf("chunks %v and %v", ha, h)
	}
	if got := stored(t, fsys); !slices.Equal(got, ha) {
		t.Fatalf("stored %v, want %v", got, ha)
	}
	hb := writeTrace(t, fsys, "a.trace", b)
	if got := len(stored(t, fsys)); got != len(ha)+len(hb) {
		t.Fatalf("%d chunks; a2.trace still names %d", got, len(ha))
	}
	other, err := fsys.(env.Locker).Lock(root+"/objects/.lock", true)
	if err == nil {
		err = fsys.WriteFile(root+"/other.trace.part", nil, 0o644)
	}
	if err != nil {
		t.Fatal(err)
	}
	writeTrace(t, fsys, "a2.trace", b)
	if got := len(stored(t, fsys)); got != len(ha)+len(hb) {
		t.Fatalf("%d chunks while another run is in progress", got)
	}
	writeTrace(t, fsys, "a2.trace", a)
	if err := errors.Join(fsys.Remove(root+"/other.trace.part"),
		other.Close()); err != nil {
		t.Fatal(err)
	}
	writeTrace(t, fsys, "a2.trace", b)
	if got := stored(t, fsys); !slices.Equal(got, hb) {
		t.Fatalf("stored %v, want %v", got, hb)
	}

	w := trace.NewFileWriter(fsys, root+"/a.trace",
		trace.StreamOptions{ChunkEntries: 20, Inline: -1})
	replay(t, a, w)
	w.Abort()
	if got := stored(t, fsys); !slices.Equal(got, hb) {
		t.Fatalf("stored %v after Abort, want %v", got, hb)
	}
	tr, err := trace.Read(fsys, root+"/a.trace")
	if err != nil || !bytes.Equal(trace.Encode(tr), trace.Encode(b)) {
		t.Fatalf("the old trace is gone: %v", err)
	}
	if _, err := fsys.Stat(root + "/a.trace.part"); err == nil {
		t.Error("the mark of a finished run stays")
	}

	if err := fsys.Remove(root + "/objects/" + hb[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := trace.Read(fsys, root+"/a.trace"); err == nil ||
		!strings.Contains(err.Error(), "is missing") {
		t.Errorf("missing chunk: %v", err)
	}
	// Writing the run again repairs it.
	writeTrace(t, fsys, "a.trace", b)
	if _, err := trace.Read(fsys, root+"/a.trace"); err != nil {
		t.Error(err)
	}
}

// TestPackWrites: WriteFiles of Pack leaves the files a FileWriter
// does, for a short trace and a long one, and Decode of a manifest says
// what it is.
func TestPackWrites(t *testing.T) {
	long := longTrace(t, 40000)
	for _, tr := range []*trace.Trace{tracetest.Sample(), long} {
		f, err := trace.Pack(tr)
		if err != nil {
			t.Fatal(err)
		}
		x, y := newFS(t), newFS(t)
		if err := trace.WriteFiles(x, root+"/a.trace", f); err != nil {
			t.Fatal(err)
		}
		w := trace.NewFileWriter(y, root+"/a.trace",
			trace.StreamOptions{})
		replay(t, tr, w)
		if err := w.Commit(); err != nil {
			t.Fatal(err)
		}
		a, _ := x.ReadFile(root + "/a.trace")
		b, _ := y.ReadFile(root + "/a.trace")
		if !bytes.Equal(a, b) || !slices.Equal(stored(t, x),
			stored(t, y)) {
			t.Error("Pack and FileWriter differ")
		}
		if trace.IsManifest(a) != (tr == long) {
			t.Errorf("manifest: %v", trace.IsManifest(a))
		}
		back, err := trace.Read(x, root+"/a.trace")
		if err != nil || !bytes.Equal(trace.Encode(back),
			trace.Encode(tr)) {
			t.Errorf("read back: %v", err)
		}
		if tr == long {
			if _, err := trace.Decode(a); err == nil ||
				!strings.Contains(err.Error(), "chunked") {
				t.Errorf("Decode of a manifest: %v", err)
			}
		}
	}
}

// longTrace is a clock of n edges and a 32-bit counter.
func longTrace(t testing.TB, n int) *trace.Trace {
	t.Helper()
	r := trace.NewRecorder(nil)
	feedLong(t, r, n)
	tr, err := r.Trace()
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func feedLong(t testing.TB, w trace.Writer, n int) {
	t.Helper()
	err := w.Begin(trace.Header{Testbench: "tb"}, trace.Design{
		Types: tracetest.Types(), Signals: []trace.Signal{
			{Path: "tb.clk", Type: "std_logic", Dir: trace.Internal},
			{Path: "tb.q", Type: "std_logic_vector", Left: 31,
				Downto: true, Dir: trace.Internal},
		}})
	for i := range n {
		if err == nil {
			err = w.Change(trace.Change{Time: trace.Time(i) * 5000,
				Value: trace.Int(int64(2 + i%2))})
		}
		if err == nil && i%2 == 1 {
			err = w.Change(trace.Change{Time: trace.Time(i) * 5000,
				Delta: 1, Signal: 1,
				Value: trace.Vector(fmt.Sprintf("%032b", i))})
		}
	}
	if err == nil {
		err = w.End(trace.Time(n) * 5000)
	}
	if err != nil {
		t.Fatal(err)
	}
}
