package trace

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"iter"
	"math"
	"slices"
	"strings"
)

// MagicChunked is the first line of a manifest: a trace file that names
// its chunks instead of holding their entries.
const MagicChunked = "gohard-trace 2 chunked"

func appendManifest(root string, chunks []Chunk, head []byte) []byte {
	b := appendIndex(nil, chunks)
	index := hexSum(b)
	b = append(line(line(nil, MagicChunked), "root", root, index), b...)
	return append(b, head...)
}

// appendIndex appends the chunk lines of a manifest. The root covers the
// hashes in them, and their own hash the positions a lookup goes by.
func appendIndex(b []byte, chunks []Chunk) []byte {
	for i := range chunks {
		c := &chunks[i]
		b = line(b, "chunk", c.Hash, itoa(int64(c.Changes)),
			itoa(int64(c.Events)), utoa(uint64(c.First)),
			utoa(uint64(c.FirstDelta)), utoa(uint64(c.Last)),
			utoa(uint64(c.LastDelta)))
	}
	return b
}

// IsManifest reports whether the trace file data is a manifest.
func IsManifest(data []byte) bool {
	return bytes.HasPrefix(data, []byte(MagicChunked+"\n"))
}

// parseManifest is the inverse of appendManifest: the root, the chunks
// and the text of the declarations.
func parseManifest(data []byte) (string, []Chunk, []byte, error) {
	root, index := "", ""
	var chunks []Chunk
	rest := data[len(MagicChunked)+1:]
	for n := 2; ; n++ {
		if bytes.HasPrefix(rest, []byte("gohard-trace ")) {
			break
		}
		l, after, ok := bytes.Cut(rest, []byte("\n"))
		if !ok {
			return "", nil, nil, fmt.Errorf("line %d: unexpected end "+
				"of the manifest", n)
		}
		rest = after
		var p parser
		if err := p.split(n, string(l)); err != nil {
			return "", nil, nil, err
		}
		if n == 2 {
			if len(p.f) != 3 || p.f[0] != "root" {
				return "", nil, nil, p.errf("want root HASH INDEX")
			}
			root, index = p.f[1], p.f[2]
			continue
		}
		c, err := p.chunk()
		if err != nil {
			return "", nil, nil, err
		}
		if k := len(chunks); k > 0 && cmp.Or(
			cmp.Compare(chunks[k-1].Last, c.First),
			cmp.Compare(chunks[k-1].LastDelta, c.FirstDelta)) >= 0 {
			return "", nil, nil, p.errf("chunks not in time order")
		}
		chunks = append(chunks, c)
	}
	if hexSum(appendIndex(nil, chunks)) != index {
		return "", nil, nil, errors.New("the list of chunks does not " +
			"have its hash")
	}
	return root, chunks, rest, nil
}

func (p *parser) chunk() (Chunk, error) {
	var c Chunk
	if len(p.f) != 8 || p.f[0] != "chunk" || !isHash(p.f[1]) {
		return c, p.errf("want chunk HASH CHANGES EVENTS FIRST LAST")
	}
	c.Hash, p.k = p.f[1], 2
	var n [6]uint64
	for i, bits := range [...]int{31, 31, 64, 32, 64, 32} {
		var err error
		if n[i], err = p.uint(bits); err != nil {
			return c, err
		}
	}
	c.Changes, c.Events = int(n[0]), int(n[1])
	c.First, c.FirstDelta = Time(n[2]), uint32(n[3])
	c.Last, c.LastDelta = Time(n[4]), uint32(n[5])
	return c, nil
}

// isHash reports whether s is a lower-case hex sha256; an object is
// never looked up by any other name.
func isHash(s string) bool {
	return len(s) == 64 && strings.Trim(s, "0123456789abcdef") == ""
}

// Reader reads a trace of any length chunk by chunk (#73). It holds the
// declarations, the list of chunks and one packed chunk. It is not safe
// for concurrent use.
type Reader struct {
	t      *Trace // without entries
	chunks []Chunk
	root   string
	text   int // the version of its canonical text
	get    func(hash string) ([]byte, error)
	shapes []shape
	layout string
	elems  []Value
	line   []byte
	// The loaded chunk, -1 for none.
	at       int
	key, buf []byte
}

// NewReader returns a Reader of the trace file data, in any form: the
// canonical text of either version, or a manifest, whose chunks get
// returns by their hash.
func NewReader(data []byte, get func(hash string) ([]byte, error),
) (*Reader, error) {
	if !IsManifest(data) {
		t, err := Decode(data)
		if err != nil {
			return nil, err
		}
		return TraceReader(t)
	}
	root, chunks, head, err := parseManifest(data)
	if err != nil {
		return nil, err
	}
	t, version, err := decode(head)
	if err != nil {
		return nil, fmt.Errorf("declarations: %w", err)
	}
	if len(t.Changes)+len(t.Events) > 0 {
		return nil, errors.New("entries in a manifest")
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if version < t.declVersion() ||
		!bytes.Equal(t.appendDecls(nil, version), head) {
		return nil, errors.New("declarations not in canonical form")
	}
	if merkle(head, chunks) != root {
		return nil, errors.New("the root hash does not match the " +
			"manifest")
	}
	return newReader(t, chunks, root, version, get), nil
}

func newReader(t *Trace, chunks []Chunk, root string, text int,
	get func(string) ([]byte, error),
) *Reader {
	return &Reader{t: t, chunks: chunks, root: root, text: text,
		get:    get,
		shapes: shapes(t), layout: t.layout(), at: -1}
}

// TraceReader returns a Reader of t, which must be valid.
func TraceReader(t *Trace) (*Reader, error) {
	objs := map[string][]byte{}
	w := NewStreamWriter(StreamOptions{Inline: -1,
		Put: func(c Chunk, data []byte) error {
			objs[c.Hash] = data
			return nil
		}})
	if err := w.write(t); err != nil {
		return nil, err
	}
	return newReader(w.t, w.chunks, w.root, w.version(),
		func(h string) ([]byte, error) { return objs[h], nil }), nil
}

// Decls returns the trace without its changes and events. Its lookups
// by path and its FormatValue work; its ValueAt finds nothing.
func (r *Reader) Decls() *Trace { return r.t }

// Header returns the header.
func (r *Reader) Header() Header { return r.t.Header }

// Root returns the hash of the trace (see the function Root).
func (r *Reader) Root() string { return r.root }

// Chunks returns the chunks in time order.
func (r *Reader) Chunks() []Chunk { return slices.Clip(r.chunks) }

// load makes chunk i the loaded one. It reads all of it once, checking
// every entry and the hash.
func (r *Reader) load(i int) error {
	if r.at == i {
		return nil
	}
	c := &r.chunks[i]
	data, err := r.get(c.Hash)
	if err != nil {
		return fmt.Errorf("chunk %d of %d: %w", i+1, len(r.chunks), err)
	}
	r.at = -1
	if err := r.parse(data, c); err != nil {
		return fmt.Errorf("chunk %s: %w", c.Hash, err)
	}
	r.at = i
	return nil
}

func (r *Reader) parse(data []byte, c *Chunk) error {
	rest, ok := bytes.CutPrefix(data, []byte(chunkMagic))
	codec, body, ok2 := bytes.Cut(rest, []byte("\n"))
	if !ok || !ok2 {
		return errors.New("not a trace chunk")
	}
	switch string(codec) {
	case codecNames[Text]:
		if hexSum(body) != c.Hash {
			return errPacked
		}
		return r.parseText(body, c)
	case codecNames[Packed]:
	default:
		return fmt.Errorf("unknown codec %q", codec)
	}
	n, k := binary.Uvarint(body)
	if k <= 0 || n > uint64(len(body)-k) {
		return errPacked
	}
	r.key, r.buf = body[k:k+int(n)], body[k+int(n):]
	return r.verify(c)
}

// parseText packs a chunk stored as text.
func (r *Reader) parseText(text []byte, c *Chunk) error {
	head, ok := bytes.CutPrefix(text, chunkHead(r.layout))
	if !ok {
		return errors.New("a chunk of another design")
	}
	r.key, r.buf = nil, nil
	enc, prev, inKey := newPacker(), -1, true
	p := parser{t: &Trace{Header: r.t.Header, Types: r.t.Types,
		Signals: r.t.Signals, types: r.t.types, signals: r.t.signals}}
	for n := 1; len(head) > 0; n++ {
		l, after, _ := bytes.Cut(head, []byte("\n"))
		head = after
		if inKey && string(l)+"\n" == entriesLine {
			inKey = false
			continue
		}
		if err := p.split(n, string(l)); err != nil {
			return err
		}
		p.k = 0
		p.t.Changes, p.t.Events = p.t.Changes[:0], p.t.Events[:0]
		if err := p.entry(); err != nil {
			return err
		}
		var x raw
		if len(p.t.Events) > 0 {
			e := p.t.Events[0]
			x = raw{event: true, at: e.Time, delta: e.Delta,
				proc: e.Process, ev: e}
		} else {
			ch := p.t.Changes[0]
			if err := r.t.checkChange(&ch); err != nil {
				return err
			}
			x = raw{at: ch.Time, delta: ch.Delta, sig: ch.Signal,
				proc: ch.Process, modeled: ch.Modeled,
				dontCare:   ch.DontCare,
				unobserved: !ch.Value.Observed()}
			if !x.unobserved {
				x.val = r.shapes[x.sig].packValue(nil, ch.Value)
			}
		}
		if !inKey {
			r.buf = enc.entry(r.buf, &x)
			continue
		}
		if x.event || x.sig <= prev {
			return errPacked
		}
		r.key = packKey(r.key, x.sig-prev-1, &x)
		prev = x.sig
	}
	return r.verify(c)
}

func (r *Reader) unpack(b []byte) unpack {
	return unpack{u: unpacker{b: b}, p: newPacker(), s: r.shapes,
		procs: len(r.t.Processes)}
}

// verify checks every entry of the unverified r.key and r.buf, their
// order, and that their canonical text has the hash of c.
func (r *Reader) verify(c *Chunk) error {
	sum := lineHash{h: sha256.New(), line: r.line}
	sum.h.Write(chunkHead(r.layout))
	check := func(x *raw) error {
		if x.event {
			return r.t.checkEvent(&x.ev)
		}
		s := &r.shapes[x.sig]
		if !x.unobserved && s.n > cap(r.elems) {
			r.elems = make([]Value, s.n)
		}
		ch := x.change(s, r.elems)
		return r.t.checkChange(&ch)
	}
	first := func(x *raw) int {
		return cmp.Or(cmp.Compare(x.at, c.First),
			cmp.Compare(x.delta, c.FirstDelta))
	}
	var x raw
	u := r.unpack(r.key)
	for u.nextKey(&x) {
		if err := check(&x); err != nil {
			return err
		}
		if first(&x) >= 0 {
			return errPacked
		}
		sum.add(&x, r.shapes, r.elems)
	}
	if u.u.bad {
		return errPacked
	}
	sum.h.Write([]byte(entriesLine))
	u = r.unpack(r.buf)
	var prev raw
	changes, events := 0, 0
	for u.next(&x) {
		if err := check(&x); err != nil {
			return err
		}
		n := changes + events
		if n == 0 && first(&x) != 0 || n > 0 && !follows(&prev, &x) ||
			x.at > r.t.Header.End {
			return errors.New("entries out of order")
		}
		if x.event {
			events++
		} else {
			changes++
		}
		prev = x
		sum.add(&x, r.shapes, r.elems)
	}
	if u.u.bad || changes != c.Changes || events != c.Events ||
		prev.at != c.Last || prev.delta != c.LastDelta {
		return errPacked
	}
	if hex.EncodeToString(sum.h.Sum(nil)) != c.Hash {
		return errors.New("the chunk does not have its hash")
	}
	return nil
}

// follows reports whether b may come right after a.
func follows(a, b *raw) bool {
	if n := cmp.Or(cmp.Compare(a.at, b.at),
		cmp.Compare(a.delta, b.delta)); n != 0 {
		return n < 0
	}
	if a.event || b.event {
		return b.event && (!a.event || a.proc <= b.proc)
	}
	return a.sig < b.sig
}

// Entries yields every change and event in canonical order. It ends
// after the first error.
func (r *Reader) Entries() iter.Seq2[Entry, error] {
	return r.from(0, func(_ *raw) bool { return true })
}

// from yields the entries keep selects, from chunk i on.
func (r *Reader) from(i int, keep func(*raw) bool,
) iter.Seq2[Entry, error] {
	return func(yield func(Entry, error) bool) {
		for i := i; i < len(r.chunks); i++ { // may run again
			if err := r.load(i); err != nil {
				yield(Entry{}, err)
				return
			}
			// A nested read may load another chunk: u keeps this one.
			u := r.unpack(r.buf)
			var x raw
			for u.next(&x) {
				if keep(&x) && !yield(r.entry(&x), nil) {
					return
				}
			}
		}
	}
}

func (r *Reader) entry(x *raw) Entry {
	if x.event {
		return Entry{IsEvent: true, Event: x.ev}
	}
	return Entry{Change: x.change(&r.shapes[x.sig], nil)}
}

// changesOnly drops the events of an Entries sequence.
func changesOnly(es iter.Seq2[Entry, error]) iter.Seq2[Change, error] {
	return func(yield func(Change, error) bool) {
		for e, err := range es {
			if (err != nil || !e.IsEvent) && !yield(e.Change, err) {
				return
			}
		}
	}
}

// EntriesFrom is Entries from the first entry at or after (at, delta).
func (r *Reader) EntriesFrom(at Time, delta uint32,
) iter.Seq2[Entry, error] {
	i, _ := slices.BinarySearchFunc(r.chunks, 0, func(c Chunk, _ int) int {
		return cmp.Or(cmp.Compare(c.Last, at),
			cmp.Compare(c.LastDelta, delta))
	})
	return r.from(i, func(x *raw) bool {
		return cmp.Or(cmp.Compare(x.at, at),
			cmp.Compare(x.delta, delta)) >= 0
	})
}

// Changes yields the changes of signal sig in time order. It ends
// after the first error.
func (r *Reader) Changes(sig int) iter.Seq2[Change, error] {
	return changesOnly(r.from(0, func(x *raw) bool {
		return !x.event && x.sig == sig
	}))
}

// ChangesOf returns the changes of signal i in time order.
func (r *Reader) ChangesOf(i int) ([]Change, error) {
	out := []Change{}
	for c, err := range r.Changes(i) {
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// ValueAt is Trace.ValueAt. It reads one chunk at most.
func (r *Reader) ValueAt(path string, at Time) (Value, Change, bool,
	error,
) {
	return r.ValueAtDelta(path, at, math.MaxUint32)
}

// ValueAtDelta is Trace.ValueAtDelta. It reads one chunk at most: the
// last one that starts at or before (at, delta), whose keyframe answers
// for a signal that did not change in it.
func (r *Reader) ValueAtDelta(path string, at Time, delta uint32) (
	Value, Change, bool, error,
) {
	sig, ok := r.t.Lookup(path)
	if !ok {
		return Value{}, Change{}, false, nil
	}
	after := func(t Time, d uint32) bool {
		return t > at || t == at && d > delta
	}
	i, _ := slices.BinarySearchFunc(r.chunks, 0, func(c Chunk, _ int) int {
		if after(c.First, c.FirstDelta) {
			return 1
		}
		return -1
	})
	if i == 0 {
		return Value{}, Change{}, false, nil
	}
	if err := r.load(i - 1); err != nil {
		return Value{}, Change{}, false, err
	}
	var x, last raw
	found := false
	u := r.unpack(r.buf)
	for u.next(&x) && !after(x.at, x.delta) {
		if !x.event && x.sig == sig {
			last, found = x, true
		}
	}
	if !found {
		u = r.unpack(r.key)
		for u.nextKey(&x) && x.sig <= sig {
			last, found = x, x.sig == sig
		}
	}
	if !found {
		return Value{}, Change{}, false, nil
	}
	c := last.change(&r.shapes[sig], nil)
	return c.Value, c, true, nil
}

// Steps is Settle, chunk by chunk.
func (r *Reader) Steps() Steps {
	return settle(len(r.t.Signals), changesOnly(r.Entries()))
}

// Trace reads the whole trace into memory.
func (r *Reader) Trace() (*Trace, error) {
	t := *r.t
	for e, err := range r.Entries() {
		if err != nil {
			return nil, err
		}
		if e.IsEvent {
			t.Events = append(t.Events, e.Event)
		} else {
			t.Changes = append(t.Changes, e.Change)
		}
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return &t, nil
}

// Lines yields the lines of the canonical text, without their "\n".
func (r *Reader) Lines() iter.Seq2[string, error] {
	return func(yield func(string, error) bool) {
		head := r.t.appendDecls(nil, r.text)
		for l := range strings.Lines(string(head)) {
			if !yield(strings.TrimSuffix(l, "\n"), nil) {
				return
			}
		}
		for e, err := range r.Entries() {
			if err != nil {
				yield("", err)
				return
			}
			b := r.line[:0]
			if e.IsEvent {
				b = appendEvent(b, &e.Event)
			} else {
				b = r.t.appendChange(b, &e.Change)
			}
			r.line = b
			if !yield(string(b[:len(b)-1]), nil) {
				return
			}
		}
	}
}

// WithoutSrc returns a Reader of the same trace whose processes have no
// source references, as in every trace of before #73: what a new run is
// compared with a recorded one as. Its Root stays that of r.
func (r *Reader) WithoutSrc() *Reader {
	t := *r.t
	t.Processes = slices.Clone(t.Processes)
	for i := range t.Processes {
		t.Processes[i].Src = ""
	}
	x := newReader(&t, r.chunks, r.root, r.text, r.get)
	if t.Header.Source == Sim { // its entries have no v2 marks
		x.text = t.declVersion()
	}
	return x
}
