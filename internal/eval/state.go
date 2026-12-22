package eval

import (
	bin "encoding/binary"
	"math"
)

// AppendState appends v in a canonical form that tells apart any two
// values of one design: its type's name, class and scalar range, and
// all of its value (a handle as its number). It is the encoding the
// debugger compares states with (sim.Kernel.AppendState, #74).
func (v Value) AppendState(b []byte) []byte {
	if v.T == nil {
		return append(b, 0)
	}
	b = append(b, 1, byte(v.T.Kind))
	b = bin.AppendUvarint(b, uint64(len(v.T.Name)))
	b = append(b, v.T.Name...)
	b = appendRange(b, v.T.Range)
	b = bin.AppendVarint(b, v.I)
	b = bin.LittleEndian.AppendUint64(b, math.Float64bits(v.F))
	b = bin.AppendUvarint(b, uint64(len(v.B)))
	for _, r := range v.B {
		b = appendRange(b, r)
	}
	b = bin.AppendUvarint(b, uint64(len(v.E)))
	for _, e := range v.E {
		b = e.AppendState(b)
	}
	return b
}

func appendRange(b []byte, r Range) []byte {
	b = bin.AppendVarint(b, r.Left)
	b = bin.AppendVarint(b, r.Right)
	return append(b, byte(r.Dir))
}

// Count returns the number of values v is made of: itself and,
// recursively, its elements.
func (v Value) Count() int64 {
	n := int64(1)
	for _, e := range v.E {
		if len(e.E) == 0 {
			n++
			continue
		}
		n += e.Count()
	}
	return n
}
