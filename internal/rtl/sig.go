package rtl

import "slices"

// NetID indexes Module.Nets. 0 is no net.
type NetID int32

// A Chunk is a run of bits of one net, or a constant (Net is 0 and
// Const holds Width bits).
type Chunk struct {
	Net   NetID
	Lo    int // least significant bit in the net
	Width int
	Const Const
}

// Sig is what a cell input is connected to: a concatenation of chunks,
// LEAST significant chunk first. A Sig is a value: functions here never
// modify their operands.
type Sig []Chunk

// SigBit is one bit of a Sig.
type SigBit struct {
	Net   NetID // 0: the constant Const
	Bit   int
	Const Bit
}

// C returns a constant Sig.
func C(c Const) Sig {
	if c == "" {
		return nil
	}
	return Sig{{Width: len(c), Const: c}}
}

// Cat concatenates, most significant part first, like VHDL's &.
func Cat(parts ...Sig) Sig {
	var out Sig
	for _, part := range slices.Backward(parts) {
		for _, c := range part {
			out = out.push(c)
		}
	}
	return out
}

// Repeat returns n copies of s.
func Repeat(s Sig, n int) Sig {
	var out Sig
	for range n {
		for _, c := range s {
			out = out.push(c)
		}
	}
	return out
}

// push appends c above s, merging it with the last chunk when it
// continues it.
func (s Sig) push(c Chunk) Sig {
	if c.Width == 0 {
		return s
	}
	if n := len(s); n > 0 {
		p := s[n-1]
		if p.Net == c.Net && (c.Net == 0 || p.Lo+p.Width == c.Lo) {
			p.Width += c.Width
			if c.Net == 0 {
				p.Const = c.Const + p.Const
			}
			// The new array keeps earlier holders of s unaffected.
			return append(s[:n-1:n-1], p)
		}
	}
	return append(s, c)
}

// Norm returns s with adjacent chunks merged: two Sigs denote the same
// bits if and only if their Norms are equal.
func (s Sig) Norm() Sig {
	var out Sig
	for i := 0; i < len(s); i++ {
		if s[i].Net == 0 {
			// Join a run of constants at once: push is quadratic.
			w, j := 0, i
			for ; j < len(s) && s[j].Net == 0; j++ {
				w += len(s[j].Const)
			}
			b := make([]byte, w)
			for k := i; k < j; k++ {
				w -= len(s[k].Const)
				copy(b[w:], s[k].Const)
			}
			out = out.push(Chunk{Width: len(b), Const: Const(b)})
			i = j - 1
			continue
		}
		out = out.push(Chunk{Net: s[i].Net, Lo: s[i].Lo, Width: s[i].Width})
	}
	return out
}

// Width returns the number of bits.
func (s Sig) Width() int {
	w := 0
	for _, c := range s {
		w += c.Width
	}
	return w
}

// Slice returns bits lo to lo+width-1; bits outside s are left out.
func (s Sig) Slice(lo, width int) Sig {
	var out Sig
	for _, c := range s {
		a, b := max(lo, 0), min(lo+width, c.Width)
		if a < b {
			p := Chunk{Net: c.Net, Width: b - a}
			if c.Net == 0 {
				p.Const = c.Const.Slice(a, b-a)
			} else {
				p.Lo = c.Lo + a
			}
			out = out.push(p)
		}
		lo -= c.Width
	}
	return out
}

// Extend returns s in width bits: truncated, or extended with zeros or,
// if signed, with copies of its most significant bit.
func (s Sig) Extend(width int, signed bool) Sig {
	w := s.Width()
	if width <= w {
		return s.Slice(0, width)
	}
	ext := C(Fill(width-w, Zero))
	if signed && w > 0 {
		ext = Repeat(s.Slice(w-1, 1), width-w)
	}
	return Cat(ext, s)
}

// Bits returns the bits, least significant first.
func (s Sig) Bits() []SigBit {
	out := make([]SigBit, 0, s.Width())
	for _, c := range s {
		for i := range c.Width {
			if c.Net == 0 {
				out = append(out, SigBit{Const: c.Const.Bit(i)})
			} else {
				out = append(out, SigBit{Net: c.Net, Bit: c.Lo + i})
			}
		}
	}
	return out
}

// FromBits is the inverse of Sig.Bits.
func FromBits(bits []SigBit) Sig {
	var out Sig
	for i := 0; i < len(bits); i++ {
		b := bits[i]
		if b.Net != 0 {
			out = out.push(Chunk{Net: b.Net, Lo: b.Bit, Width: 1})
			continue
		}
		j := i
		for j < len(bits) && bits[j].Net == 0 {
			j++
		}
		c := make([]byte, j-i)
		for k := range c {
			c[len(c)-1-k] = bits[i+k].Const.String()[0]
		}
		out = out.push(Chunk{Width: len(c), Const: Const(c)})
		i = j - 1
	}
	return out
}

// Const returns the value of s if every bit is constant.
func (s Sig) Const() (Const, bool) {
	for _, c := range s {
		if c.Net != 0 {
			return "", false
		}
	}
	n := s.Norm()
	if len(n) == 0 {
		return "", true
	}
	return n[0].Const, true
}

// Same reports whether s and t denote the same bits.
func (s Sig) Same(t Sig) bool {
	s, t = s.Norm(), t.Norm()
	if len(s) != len(t) {
		return false
	}
	for i := range s {
		if s[i] != t[i] {
			return false
		}
	}
	return true
}

// Whole returns the net if s is exactly one whole net of m.
func (m *Module) Whole(s Sig) (NetID, bool) {
	s = s.Norm()
	if len(s) != 1 || s[0].Net == 0 || s[0].Lo != 0 ||
		s[0].Width != m.Net(s[0].Net).Width {
		return 0, false
	}
	return s[0].Net, true
}
