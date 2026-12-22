package trace

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"slices"
)

// DefaultChunkEntries is the chunk policy: a chunk is closed after the
// first delta cycle that brings it to this many entries. It matches the
// block of the FST export (fst.DefaultBlockChanges). The Root of a
// trace depends on it, so it is part of the format.
const DefaultChunkEntries = 1 << 16

// InlineEntries is the size up to which a trace file is the canonical
// text itself. A longer trace is stored as chunks.
const InlineEntries = 4096

// Codec is how the entries of a chunk are stored. It changes neither
// the hash of a chunk nor the Root.
type Codec uint8

// Codecs.
const (
	Packed Codec = iota // a compact binary form
	Text                // the canonical text the hash is over
)

var codecNames = [...]string{Packed: "packed", Text: "text"}

const chunkMagic = "gohard-chunk 2 "

// Chunk describes one chunk of a trace.
type Chunk struct {
	// Hash is the lower-case hex sha256 of the chunk's canonical text,
	// and its name in the object store.
	Hash            string
	Changes, Events int
	// The positions of its first and last entry.
	First, Last           Time
	FirstDelta, LastDelta uint32
}

// StreamOptions configure a StreamWriter; the zero value is the
// defaults.
type StreamOptions struct {
	// DumpScope is as for NewRecorder.
	DumpScope []string
	// ChunkEntries overrides DefaultChunkEntries when > 0 (tests).
	ChunkEntries int
	// Inline overrides InlineEntries when > 0; when < 0 every trace is
	// stored as chunks.
	Inline int
	Codec  Codec
	// Put stores the object of a closed chunk; nil drops it, which
	// still gives the Root. data is Put's to keep.
	Put func(c Chunk, data []byte) error
}

// StreamWriter is the Writer of runs of any length (#73). It records
// what a Recorder does, but keeps only the entries of the delta cycle
// in progress, the packed entries of the open chunk and the last change
// of each signal, and hands every closed chunk to Put. Errors are
// sticky.
type StreamWriter struct {
	intake
	o       StreamOptions
	shapes  []shape
	layout  string
	pending []raw // of the open delta cycle
	// arena holds the packed values of pending; reset every cycle.
	arena []byte
	last  []lastChange // by signal

	key, buf []byte // the open chunk
	enc      packer
	open     Chunk
	sum      lineHash
	elems    []Value

	chunks  []Chunk
	maxOpen int
	marks   bool // an entry needs the v2 text
	inline  []byte
	root    string
}

// lastChange is the last recorded change of a signal; its value bytes
// are its own.
type lastChange struct {
	set bool
	raw
}

// NewStreamWriter returns a StreamWriter.
func NewStreamWriter(o StreamOptions) *StreamWriter {
	if o.ChunkEntries <= 0 {
		o.ChunkEntries = DefaultChunkEntries
	}
	if o.Inline == 0 {
		o.Inline = InlineEntries
	}
	return &StreamWriter{intake: intake{dumpScope: slices.Clone(
		o.DumpScope)}, o: o}
}

// Begin implements Writer.
func (w *StreamWriter) Begin(h Header, d Design) error {
	if err := w.begin(h, d); err != nil {
		return err
	}
	w.setup()
	return nil
}

func (w *StreamWriter) setup() {
	w.shapes = shapes(w.t)
	w.layout = w.t.layout()
	w.last = make([]lastChange, len(w.t.Signals))
	w.sum.h = sha256.New()
	w.enc = newPacker()
}

// layout hashes the types and signals of t: what the entries of a chunk
// mean depends on them.
func (t *Trace) layout() string {
	return hexSum(t.appendSignals(t.appendTypes(nil)))
}

func hexSum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// Change implements Writer.
func (w *StreamWriter) Change(c Change) error {
	if err := w.move(c.Time, c.Delta); err != nil {
		return err
	}
	ok, err := w.change(&c)
	if err != nil || !ok {
		return err
	}
	r := raw{at: c.Time, delta: c.Delta, sig: c.Signal, proc: c.Process,
		modeled: c.Modeled, dontCare: c.DontCare,
		unobserved: !c.Value.Observed()}
	if !r.unobserved {
		n := len(w.arena)
		w.arena = w.shapes[c.Signal].packValue(w.arena, c.Value)
		r.val = w.arena[n:len(w.arena):len(w.arena)]
	}
	w.pending = append(w.pending, r)
	w.count()
	return nil
}

// Event implements Writer.
func (w *StreamWriter) Event(e Event) error {
	if err := w.move(e.Time, e.Delta); err != nil {
		return err
	}
	if err := w.event(&e); err != nil {
		return err
	}
	w.pending = append(w.pending, raw{event: true, at: e.Time,
		delta: e.Delta, proc: e.Process, ev: e})
	w.count()
	return nil
}

func (w *StreamWriter) count() {
	w.maxOpen = max(w.maxOpen,
		len(w.pending)+w.open.Changes+w.open.Events)
}

// MaxOpen is the largest number of entries w ever held at once: under
// the chunk policy plus the entries of one delta cycle.
func (w *StreamWriter) MaxOpen() int { return w.maxOpen }

// move flushes the pending cycle when (at, delta) is a later one.
func (w *StreamWriter) move(at Time, delta uint32) error {
	if w.err == nil && (at != w.at || delta != w.delta) {
		if err := w.cycle(); err != nil {
			return w.fail(err)
		}
	}
	return w.ready(at, delta)
}

// cycle moves the pending entries, in canonical order, to the open
// chunk, and closes that if it is full.
func (w *StreamWriter) cycle() error {
	slices.SortStableFunc(w.pending, func(a, b raw) int {
		if a.event != b.event {
			if a.event {
				return 1
			}
			return -1
		}
		if a.event {
			return cmp.Compare(a.proc, b.proc)
		}
		return cmp.Compare(a.sig, b.sig)
	})
	for i := range w.pending {
		r := &w.pending[i]
		if !r.event {
			l := &w.last[r.sig]
			if i > 0 && w.pending[i-1].sig == r.sig {
				return twice(w.t, r.sig, r.at, r.delta)
			}
			if l.set && l.unobserved == r.unobserved &&
				bytes.Equal(l.val, r.val) {
				continue
			}
		}
		w.add(r)
		if !r.event {
			l := &w.last[r.sig]
			own := append(l.val[:0], r.val...) //nolint:gocritic // l owns it
			l.set, l.raw = true, *r
			l.val = own
		}
	}
	w.pending = w.pending[:0]
	w.arena = w.arena[:0]
	if w.open.Changes+w.open.Events >= w.o.ChunkEntries {
		return w.closeChunk()
	}
	return nil
}

func twice(t *Trace, sig int, at Time, delta uint32) error {
	return fmt.Errorf("trace: %s changes twice at %d+%d",
		t.Signals[sig].Path, at, delta)
}

// add appends r to the open chunk.
func (w *StreamWriter) add(r *raw) {
	if w.open.Changes+w.open.Events == 0 {
		w.keyframe()
		w.open.First, w.open.FirstDelta = r.at, r.delta
	}
	w.open.Last, w.open.LastDelta = r.at, r.delta
	if r.event {
		w.open.Events++
	} else {
		w.open.Changes++
	}
	w.marks = w.marks || r.dontCare || r.unobserved
	w.buf = w.enc.entry(w.buf, r)
	w.hash(r)
}

// hash feeds the canonical line of r to the chunk hash.
func (w *StreamWriter) hash(r *raw) {
	// Only a signal with a value takes memory: a trace file may declare
	// one of any length.
	if !r.event && !r.unobserved &&
		w.shapes[r.sig].n > cap(w.elems) {
		w.elems = make([]Value, w.shapes[r.sig].n)
	}
	w.sum.add(r, w.shapes, w.elems)
}

// lineHash hashes canonical lines.
type lineHash struct {
	h    hash.Hash
	line []byte // scratch
}

func (l *lineHash) add(r *raw, s []shape, elems []Value) {
	l.line = r.text(l.line[:0], s, elems)
	l.h.Write(l.line)
}

// keyframe starts a chunk with the last change of every signal.
func (w *StreamWriter) keyframe() {
	w.sum.h.Reset()
	w.sum.h.Write(chunkHead(w.layout))
	prev := -1
	for i := range w.last {
		l := &w.last[i]
		if !l.set {
			continue
		}
		w.key = packKey(w.key, i-prev-1, &l.raw)
		prev = i
		w.hash(&l.raw)
	}
	w.sum.h.Write([]byte(entriesLine))
}

// The canonical text of a chunk is these around its keyframe lines,
// then its entries.
const entriesLine = "entries\n"

func chunkHead(layout string) []byte {
	return []byte("layout " + layout + "\nkeyframe\n")
}

// closeChunk ends the open chunk and hands it to Put.
func (w *StreamWriter) closeChunk() error {
	w.open.Hash = hex.EncodeToString(w.sum.h.Sum(nil))
	w.chunks = append(w.chunks, w.open)
	if w.o.Put != nil {
		if err := w.o.Put(w.open, w.object()); err != nil {
			return err
		}
	}
	w.open = Chunk{}
	w.key, w.buf, w.enc = w.key[:0], w.buf[:0], newPacker()
	return nil
}

// object is the stored form of the open chunk.
func (w *StreamWriter) object() []byte {
	b := []byte(chunkMagic + codecNames[w.o.Codec] + "\n")
	if w.o.Codec == Text {
		return w.appendText(b)
	}
	b = binary.AppendUvarint(b, uint64(len(w.key)))
	return append(append(b, w.key...), w.buf...)
}

// appendText appends the canonical text of the open chunk.
func (w *StreamWriter) appendText(b []byte) []byte {
	b = append(b, chunkHead(w.layout)...)
	u := w.unpack(w.key)
	var r raw
	for u.nextKey(&r) {
		b = r.text(b, w.shapes, w.elems)
	}
	return w.appendEntries(append(b, entriesLine...))
}

func (w *StreamWriter) appendEntries(b []byte) []byte {
	u := w.unpack(w.buf)
	var r raw
	for u.next(&r) {
		b = r.text(b, w.shapes, w.elems)
	}
	return b
}

func (w *StreamWriter) unpack(b []byte) unpack {
	return unpack{u: unpacker{b: b}, p: newPacker(), s: w.shapes,
		procs: len(w.t.Processes)}
}

// End implements Writer.
func (w *StreamWriter) End(at Time) error {
	if w.err == nil && w.started && !w.ended {
		if err := w.cycle(); err != nil {
			return w.fail(err)
		}
	}
	if err := w.end(at); err != nil {
		return err
	}
	if n := w.open.Changes + w.open.Events; n > 0 {
		if len(w.chunks) == 0 && n <= w.o.Inline {
			w.inline = w.appendEntries(w.head())
			w.o.Put = nil // the file holds the entries
		}
		if err := w.closeChunk(); err != nil {
			return w.fail(err)
		}
	} else if len(w.chunks) == 0 && w.o.Inline >= 0 {
		w.inline = w.head()
	}
	w.root = merkle(w.head(), w.chunks)
	return nil
}

// head is the canonical text of the trace up to its entries.
func (w *StreamWriter) head() []byte {
	return w.t.appendDecls(nil, w.version())
}

func (w *StreamWriter) version() int {
	if w.marks {
		return 2
	}
	return w.t.declVersion()
}

// merkle is the Root of a trace with these declarations and chunks.
func merkle(head []byte, chunks []Chunk) string {
	b := line(nil, "gohard-trace-root", "2")
	b = line(b, "header", hexSum(head))
	for i := range chunks {
		b = line(b, "chunk", chunks[i].Hash)
	}
	return hexSum(b)
}

// Root returns the hash of the trace after End (see the function Root).
func (w *StreamWriter) Root() (string, error) {
	if w.err != nil {
		return "", w.err
	}
	if !w.ended {
		return "", errors.New("trace: Root before End")
	}
	return w.root, nil
}

// Err returns the error that ended the recording: of Put, or of an entry
// the trace cannot hold; nil while there is none.
func (w *StreamWriter) Err() error { return w.err }

// Header returns the header recorded so far; End is set by End.
func (w *StreamWriter) Header() Header {
	if w.t == nil {
		return Header{}
	}
	return w.t.Header
}

// Chunks returns the closed chunks.
func (w *StreamWriter) Chunks() []Chunk { return slices.Clip(w.chunks) }

// File returns the bytes of the trace file after End: the canonical
// text of a short trace, else the manifest that lists its chunks.
func (w *StreamWriter) File() ([]byte, error) {
	if _, err := w.Root(); err != nil {
		return nil, err
	}
	if w.inline != nil {
		return w.inline, nil
	}
	return appendManifest(w.root, w.chunks, w.head()), nil
}

// write feeds the valid trace t, declarations included, to w.
func (w *StreamWriter) write(t *Trace) error {
	d := *t
	d.Changes, d.Events, d.bySig = nil, nil, nil
	if d.types == nil {
		d.index()
	}
	w.started, w.t = true, &d
	w.sigMap = make([]int, len(t.Signals))
	for i := range w.sigMap {
		w.sigMap[i] = i
	}
	w.procMap = make([]int, len(t.Processes)+1)
	for i := range w.procMap {
		w.procMap[i] = i
	}
	w.setup()
	for e := range t.entries() {
		var err error
		if e.IsEvent {
			err = w.Event(e.Event)
		} else {
			err = w.Change(e.Change)
		}
		if err != nil {
			return err
		}
	}
	return w.End(t.Header.End)
}

// Root returns the hash of the meaning of t: the root of a Merkle tree
// over the hash of its header and declarations and the hashes of its
// chunks under the default policy. It is the same for every way of
// storing t. t must be valid.
func Root(t *Trace) (string, error) {
	w := NewStreamWriter(StreamOptions{})
	if err := w.write(t); err != nil {
		return "", err
	}
	return w.Root()
}
