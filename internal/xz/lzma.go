package xz

// The LZMA decoder, after the LZMA specification (public domain): a
// range decoder over adaptive bit models.

const (
	probInit  = 1 << 10
	posStates = 16
	states    = 12
	matchMin  = 2
)

type prob = uint16

type lenCoder struct {
	choice, choice2 prob
	low, mid        [posStates][8]prob
	high            [256]prob
}

func (l *lenCoder) reset() {
	l.choice, l.choice2 = probInit, probInit
	for i := range l.low {
		fill(l.low[i][:])
		fill(l.mid[i][:])
	}
	fill(l.high[:])
}

type lzma struct {
	lc, lp, pb int

	literal []prob
	isMatch [states][posStates]prob
	isRep   [states]prob
	isRepG0 [states]prob
	isRepG1 [states]prob
	isRepG2 [states]prob
	rep0L   [states][posStates]prob
	slot    [4][64]prob
	special [128]prob
	align   [16]prob
	match   lenCoder
	repLen  lenCoder

	state int
	reps  [4]uint32

	// The range decoder of the current chunk.
	in   []byte
	pos  int
	rng  uint32
	code uint32
	bad  bool
}

func fill(p []prob) {
	for i := range p {
		p[i] = probInit
	}
}

// props sets lc, lp and pb from a properties byte.
func (l *lzma) props(b byte) bool {
	if b >= 9*5*5 {
		return false
	}
	l.lc, l.lp, l.pb = int(b)%9, int(b)/9%5, int(b)/45
	if l.lc+l.lp > 4 {
		return false
	}
	l.literal = make([]prob, 0x300<<(l.lc+l.lp))
	return true
}

func (l *lzma) reset() {
	fill(l.literal)
	for i := range l.isMatch {
		fill(l.isMatch[i][:])
		fill(l.rep0L[i][:])
	}
	fill(l.isRep[:])
	fill(l.isRepG0[:])
	fill(l.isRepG1[:])
	fill(l.isRepG2[:])
	for i := range l.slot {
		fill(l.slot[i][:])
	}
	fill(l.special[:])
	fill(l.align[:])
	l.match.reset()
	l.repLen.reset()
	l.state, l.reps = 0, [4]uint32{}
}

func (l *lzma) normalize() {
	if l.rng < 1<<24 {
		l.rng <<= 8
		l.code <<= 8
		if l.pos < len(l.in) {
			l.code |= uint32(l.in[l.pos])
		} else {
			l.bad = true
		}
		l.pos++
	}
}

func (l *lzma) bit(p *prob) uint32 {
	l.normalize()
	bound := (l.rng >> 11) * uint32(*p)
	if l.code < bound {
		l.rng = bound
		*p += (1<<11 - *p) >> 5
		return 0
	}
	l.rng -= bound
	l.code -= bound
	*p -= *p >> 5
	return 1
}

func (l *lzma) tree(p []prob, bits int) uint32 {
	m := uint32(1)
	for range bits {
		m = m<<1 | l.bit(&p[m])
	}
	return m - 1<<bits
}

func (l *lzma) reverse(p []prob, bits int) uint32 {
	m, v := uint32(1), uint32(0)
	for i := range bits {
		b := l.bit(&p[m])
		m = m<<1 | b
		v |= b << i
	}
	return v
}

func (l *lzma) direct(bits int) uint32 {
	v := uint32(0)
	for range bits {
		l.normalize()
		l.rng >>= 1
		b := uint32(0)
		if l.code >= l.rng {
			l.code -= l.rng
			b = 1
		}
		v = v<<1 | b
	}
	return v
}

func (l *lzma) length(c *lenCoder, ps int) int {
	if l.bit(&c.choice) == 0 {
		return int(l.tree(c.low[ps][:], 3))
	}
	if l.bit(&c.choice2) == 0 {
		return 8 + int(l.tree(c.mid[ps][:], 3))
	}
	return 16 + int(l.tree(c.high[:], 8))
}

func (l *lzma) distance(n int) uint32 {
	slot := l.tree(l.slot[min(n, 3)][:], 6)
	if slot < 4 {
		return slot
	}
	bits := int(slot>>1) - 1
	d := (2 | slot&1) << bits
	if slot < 14 {
		// The models of slots 4 to 13 share one array.
		return d + l.reverse(l.special[d-slot:], bits)
	}
	return d + l.direct(bits-4)<<4 + l.reverse(l.align[:], 4)
}

// chunk decodes size bytes from in, appending them to out; matches may
// reach back to out[dict].
func (l *lzma) chunk(in, out []byte, dict, size int) ([]byte, bool) {
	if len(in) < 5 || in[0] != 0 {
		return out, false
	}
	l.in, l.pos, l.rng, l.bad = in, 5, ^uint32(0), false
	l.code = uint32(in[1])<<24 | uint32(in[2])<<16 |
		uint32(in[3])<<8 | uint32(in[4])
	end := len(out) + size
	for len(out) < end && !l.bad {
		at := len(out) - dict
		ps := at & (1<<l.pb - 1)
		if l.bit(&l.isMatch[l.state][ps]) == 0 {
			b, ok := l.lit(out, at)
			if !ok {
				return out, false
			}
			out = append(out, b)
			switch {
			case l.state < 4:
				l.state = 0
			case l.state < 10:
				l.state -= 3
			default:
				l.state -= 6
			}
			continue
		}
		var n int
		if l.bit(&l.isRep[l.state]) == 0 {
			l.reps[3], l.reps[2], l.reps[1] = l.reps[2], l.reps[1],
				l.reps[0]
			n = l.length(&l.match, ps)
			l.reps[0] = l.distance(n)
			l.next(7, 10)
		} else {
			if l.bit(&l.isRepG0[l.state]) == 0 {
				if l.bit(&l.rep0L[l.state][ps]) == 0 {
					l.next(9, 11)
					if int64(l.reps[0]) >= int64(at) {
						return out, false
					}
					out = append(out, out[len(out)-1-int(l.reps[0])])
					continue
				}
			} else {
				i := 1
				if l.bit(&l.isRepG1[l.state]) != 0 {
					i = 2 + int(l.bit(&l.isRepG2[l.state]))
				}
				d := l.reps[i]
				copy(l.reps[1:i+1], l.reps[:i])
				l.reps[0] = d
			}
			n = l.length(&l.repLen, ps)
			l.next(8, 11)
		}
		n += matchMin
		// LZMA2 has no end marker, so a chunk ends on a whole match.
		if int64(l.reps[0]) >= int64(at) || len(out)+n > end {
			return out, false
		}
		from := len(out) - 1 - int(l.reps[0])
		for i := range n {
			out = append(out, out[from+i])
		}
	}
	l.normalize()
	return out, !l.bad && l.pos == len(in) && l.code == 0
}

// next moves the state after a match: lit after a literal, else other.
func (l *lzma) next(lit, other int) {
	if l.state < 7 {
		l.state = lit
	} else {
		l.state = other
	}
}

func (l *lzma) lit(out []byte, at int) (byte, bool) {
	prev := byte(0)
	if at > 0 {
		prev = out[len(out)-1]
	}
	ctx := (at&(1<<l.lp-1))<<l.lc | int(prev)>>(8-l.lc)
	p := l.literal[0x300*ctx : 0x300*(ctx+1)]
	sym := uint32(1)
	if l.state >= 7 {
		if int64(l.reps[0]) >= int64(at) {
			return 0, false
		}
		m := uint32(out[len(out)-1-int(l.reps[0])])
		for sym < 0x100 {
			mb := m >> 7 & 1
			m <<= 1
			b := l.bit(&p[(1+mb)<<8+sym])
			sym = sym<<1 | b
			if mb != b {
				break
			}
		}
	}
	for sym < 0x100 {
		sym = sym<<1 | l.bit(&p[sym])
	}
	return byte(sym), true
}
