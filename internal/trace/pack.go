package trace

import (
	"encoding/binary"
	"errors"
	"math"
	"slices"
)

// The packed form of a chunk's entries (see the package documentation).
// It is written here, not with compress/flate, whose bytes may change
// between Go releases: the same trace packs to the same bytes with
// every toolchain (P1).

// shape is what the packed form needs to know of a signal.
type shape struct {
	ty, et *Type // et is nil for a scalar
	n      int   // elements of an array
	path   string
}

func shapes(t *Trace) []shape {
	out := make([]shape, len(t.Signals))
	for i := range t.Signals {
		s := &t.Signals[i]
		ty := t.SignalType(i)
		out[i] = shape{ty: ty, et: t.ElemType(ty), path: tok(s.Path)}
		if ty.Kind == Array {
			out[i].n = s.Len()
		}
	}
	return out
}

// text appends v's canonical text.
func (s *shape) text(b []byte, v Value) []byte {
	return appendValue(b, s.ty, s.et, v)
}

// How an array of std_ulogic is packed.
const (
	packBits    = 0 // one bit per element: all are 0 or 1
	packNibbles = 1 // four bits per element
)

const (
	logic0 = 2 // positions in LogicChars
	logic1 = 3
)

// packValue appends v, a valid observed value of s. Equal values pack
// to equal bytes and different ones to different bytes.
func (s *shape) packValue(b []byte, v Value) []byte {
	if s.et == nil {
		return packScalar(b, s.ty.Kind, v)
	}
	if s.et.Kind != Logic {
		for _, e := range v.Elems {
			b = packScalar(b, s.et.Kind, e)
		}
		return b
	}
	per, mode := 8, byte(packBits)
	for i := range v.Elems {
		if x := v.Elems[i].Int; x != logic0 && x != logic1 {
			per, mode = 2, packNibbles
			break
		}
	}
	b = append(b, mode)
	for i := 0; i < len(v.Elems); i += per {
		var c byte
		for k, e := range v.Elems[i:min(i+per, len(v.Elems))] {
			if per == 8 {
				c |= byte(e.Int-logic0) << k
			} else {
				c |= byte(e.Int) << (4 * k)
			}
		}
		b = append(b, c)
	}
	return b
}

func packScalar(b []byte, k Kind, v Value) []byte {
	switch k {
	case Logic, Enum:
		return binary.AppendUvarint(b, uint64(v.Int))
	case Real:
		return binary.LittleEndian.AppendUint64(b,
			math.Float64bits(v.Real))
	}
	return binary.AppendVarint(b, v.Int)
}

var errPacked = errors.New("damaged chunk")

// unpacker reads packed bytes; bad is sticky.
type unpacker struct {
	b   []byte
	bad bool
}

func (u *unpacker) uint() uint64 {
	n, k := binary.Uvarint(u.b)
	if k <= 0 {
		u.bad, u.b = true, nil
		return 0
	}
	u.b = u.b[k:]
	return n
}

func (u *unpacker) int() int64 {
	n, k := binary.Varint(u.b)
	if k <= 0 {
		u.bad, u.b = true, nil
		return 0
	}
	u.b = u.b[k:]
	return n
}

func (u *unpacker) take(n uint64) []byte {
	if n > uint64(len(u.b)) {
		u.bad, u.b = true, nil
		return nil
	}
	out := u.b[:n]
	u.b = u.b[n:]
	return out
}

func (u *unpacker) byte() byte {
	if b := u.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (u *unpacker) string() string { return string(u.take(u.uint())) }

// index reads a number up to limit.
func (u *unpacker) index(limit int) int {
	n := u.uint()
	if n > uint64(limit) {
		u.bad = true
		return 0
	}
	return int(n)
}

func (u *unpacker) delta() uint32 {
	n := u.uint()
	if n > math.MaxUint32 {
		u.bad = true
	}
	return uint32(n)
}

// skipValue moves over a value of s and returns its bytes.
func (u *unpacker) skipValue(s *shape) []byte {
	from := u.b
	skip := func(k Kind) {
		if k == Real {
			u.take(8)
		} else {
			u.uint() // a varint has a uvarint's length
		}
	}
	switch {
	case s.et == nil:
		skip(s.ty.Kind)
	case s.et.Kind == Logic:
		per := 8
		switch u.byte() {
		case packBits:
		case packNibbles:
			per = 2
		default:
			u.bad = true
		}
		u.take(uint64(s.n+per-1) / uint64(per))
	default:
		for i := 0; i < s.n && !u.bad; i++ {
			skip(s.et.Kind)
		}
	}
	return from[:len(from)-len(u.b)]
}

// unpackValue decodes the bytes skipValue returned. It fills elems if
// that is large enough; the value is valid only if checkValue says so.
func (s *shape) unpackValue(b []byte, elems []Value) Value {
	u := unpacker{b: b}
	scalar := func(k Kind) Value {
		switch k {
		case Logic, Enum:
			return Value{Int: int64(u.uint())}
		case Real:
			if r := u.take(8); r != nil {
				return Value{Real: math.Float64frombits(
					binary.LittleEndian.Uint64(r))}
			}
			return Value{}
		}
		return Value{Int: u.int()}
	}
	if s.et == nil {
		return scalar(s.ty.Kind)
	}
	elems = slices.Grow(elems[:0], s.n)[:s.n]
	if elems == nil {
		elems = []Value{}
	}
	v := Value{Elems: elems}
	if s.et.Kind != Logic {
		for i := range elems {
			elems[i] = scalar(s.et.Kind)
		}
		return v
	}
	if u.byte() == packBits {
		for i := range elems {
			elems[i] = Value{Int: logic0 + int64(u.b[i/8]>>(i%8)&1)}
		}
		return v
	}
	for i := range elems {
		elems[i] = Value{Int: int64(u.b[i/2] >> (4 * (i % 2)) & 15)}
	}
	return v
}

// The first byte of a packed entry.
const (
	tagEvent    = 1 << iota
	tagTime     // a later time follows, as a difference
	tagDelta    // the delta follows
	tagModeled  // changes only, as the next two
	tagDontCare //
	tagUnobserved
	tagProc // the process follows; without, it is the last entry's
)

// tagBits is the number of tags.
const tagBits = 7

// raw is an entry with its value still packed.
type raw struct {
	event             bool
	at                Time
	delta             uint32
	sig, proc         int
	modeled, dontCare bool
	unobserved        bool
	val               []byte
	ev                Event // events only
}

func (r *raw) tag() byte {
	var t byte
	if r.modeled {
		t |= tagModeled
	}
	if r.dontCare {
		t |= tagDontCare
	}
	if r.unobserved {
		t |= tagUnobserved
	}
	return t
}

// value decodes the value of a change.
func (r *raw) value(s *shape, elems []Value) Value {
	if r.unobserved {
		return NotObserved
	}
	return s.unpackValue(r.val, elems)
}

func (r *raw) change(s *shape, elems []Value) Change {
	return Change{Time: r.at, Delta: r.delta, Signal: r.sig,
		Value: r.value(s, elems), Process: r.proc,
		Modeled: r.modeled, DontCare: r.dontCare}
}

// text appends the entry's canonical line. elems is scratch space for
// the value.
func (r *raw) text(b []byte, s []shape, elems []Value) []byte {
	if r.event {
		return appendEvent(b, &r.ev)
	}
	b = appendPos(b, r.at, r.delta)
	b = append(append(b, s[r.sig].path...), ' ')
	b = s[r.sig].text(b, r.value(&s[r.sig], elems))
	return appendMarks(b, r.proc, r.modeled, r.dontCare)
}

// packer appends the entries of one chunk; the zero value starts one.
type packer struct {
	at        Time
	delta     uint32
	sig, proc int
}

func (p *packer) entry(b []byte, r *raw) []byte {
	t := r.tag()
	if r.event {
		t |= tagEvent
	}
	if r.at != p.at {
		t |= tagTime
	}
	if r.at != p.at || r.delta != p.delta {
		t |= tagDelta
		p.sig = -1
	}
	if r.proc != p.proc {
		t |= tagProc
	}
	b = append(b, t)
	if t&tagTime != 0 {
		b = binary.AppendUvarint(b, uint64(r.at-p.at))
	}
	if t&tagDelta != 0 {
		b = binary.AppendUvarint(b, uint64(r.delta))
	}
	if t&tagProc != 0 {
		b = binary.AppendUvarint(b, uint64(r.proc))
	}
	p.at, p.delta, p.proc = r.at, r.delta, r.proc
	if !r.event {
		// Signals ascend within a cycle.
		b = binary.AppendUvarint(b, uint64(r.sig-p.sig-1))
		p.sig = r.sig
		return append(b, r.val...)
	}
	e := &r.ev
	b = append(b, byte(e.Kind), byte(e.Severity))
	b = packString(b, e.File)
	b = binary.AppendUvarint(b, uint64(e.Line))
	return packString(b, e.Message)
}

func packString(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func newPacker() packer { return packer{sig: -1} }

// unpack is the inverse of packer.entry.
type unpack struct {
	u     unpacker
	p     packer
	s     []shape
	procs int
}

// next reads the next entry into r; false at the end and on damage
// (u.u.bad).
func (u *unpack) next(r *raw) bool {
	if len(u.u.b) == 0 {
		return false
	}
	t := u.u.byte()
	if t>>tagBits != 0 {
		u.u.bad = true
	}
	p := &u.p
	if t&tagTime != 0 {
		p.at += Time(u.u.uint())
	}
	if t&tagDelta != 0 {
		p.delta = u.u.delta()
		p.sig = -1
	}
	if t&tagProc != 0 {
		p.proc = u.u.index(u.procs)
	}
	*r = raw{event: t&tagEvent != 0, at: p.at, delta: p.delta,
		proc: p.proc, modeled: t&tagModeled != 0,
		dontCare:   t&tagDontCare != 0,
		unobserved: t&tagUnobserved != 0}
	if r.event {
		r.ev = Event{Time: r.at, Delta: r.delta, Process: r.proc,
			Kind: EventKind(u.u.byte()), Severity: Severity(u.u.byte()),
			File: u.u.string(), Line: u.u.index(math.MaxInt32),
			Message: u.u.string()}
		return !u.u.bad
	}
	sig := u.u.index(len(u.s)) + p.sig + 1
	if u.u.bad || sig >= len(u.s) {
		u.u.bad = true
		return false
	}
	p.sig, r.sig = sig, sig
	if !r.unobserved {
		r.val = u.u.skipValue(&u.s[sig])
	}
	return !u.u.bad
}

// packKey appends one signal of a keyframe: the last change before the
// chunk of a signal gap signals after the previous one.
func packKey(b []byte, gap int, r *raw) []byte {
	b = binary.AppendUvarint(b, uint64(gap))
	b = append(b, r.tag())
	b = binary.AppendUvarint(b, uint64(r.at))
	b = binary.AppendUvarint(b, uint64(r.delta))
	b = binary.AppendUvarint(b, uint64(r.proc))
	return append(b, r.val...)
}

// nextKey reads one signal of a keyframe, as next does.
func (u *unpack) nextKey(r *raw) bool {
	if len(u.u.b) == 0 {
		return false
	}
	sig := u.p.sig + 1 + u.u.index(len(u.s))
	t := u.u.byte()
	*r = raw{sig: sig, modeled: t&tagModeled != 0,
		dontCare:   t&tagDontCare != 0,
		unobserved: t&tagUnobserved != 0, at: Time(u.u.uint()),
		delta: u.u.delta(),
		proc:  u.u.index(u.procs)}
	if u.u.bad || sig >= len(u.s) ||
		t&^(tagModeled|tagDontCare|tagUnobserved) != 0 {
		u.u.bad = true
		return false
	}
	u.p.sig = sig
	if !r.unobserved {
		r.val = u.u.skipValue(&u.s[sig])
	}
	return !u.u.bad
}
